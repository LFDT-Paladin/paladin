/*
 * Copyright © 2025 Kaleido, Inc.
 *
 * Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package coordinator

import (
	"context"
	"sync"
	"time"

	"github.com/LFDT-Paladin/paladin/config/pkg/confutil"
	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	"github.com/LFDT-Paladin/paladin/core/internal/components"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/common"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/coordinator/dependencytracker"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/coordinator/grapher"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/coordinator/stateview"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/coordinator/statevisibilitytracker"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/coordinator/transaction"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/metrics"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/statemachine"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/syncpoints"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/transport"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/google/uuid"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/retry"
)

// signingIdentityState groups the coordinator's current signing key with a flag that tracks
// whether any transaction has consumed it since the last key rotation. Its own mutex guards all
// access because the dispatch path reads and writes it while holding a transaction lock (not the
// coordinator lock).
type signingIdentityState struct {
	mu    sync.Mutex
	value string
	used  bool // set when anything is first dispatched under the signing identity; cleared on key rotation
}

// Coordinator is the interface that consumers should use to interact with the coordinator.
type Coordinator interface {
	// Start initializes the coordinator from the contract config and begins the event loop and
	// dispatch goroutines. It must be called once after construction before any events are processed.
	Start(ctx context.Context)

	// Asynchronously update the state machine by queueing an event to be processed
	// These are the only interfaces by which consumers should update the state of the coordinator
	QueueEvent(ctx context.Context, event common.Event)
	TryQueueEvent(ctx context.Context, event common.Event) bool

	// Query the state of the coordinator
	GetCurrentState() State

	// StateViewProvider returns the provider that state view requests from assembling originators
	// are routed to, directly from the transport handler (off the event loop).
	// It is safe to call from any goroutine — the provider is immutable after construction and internally thread-safe.
	StateViewProvider() stateview.Provider

	// WaitForDone blocks until the coordinator has stopped after context cancellation.
	WaitForDone(ctx context.Context)
}

type coordinator struct {
	// Mutex for thread-safe event processing (implements statemachine.Lockable)
	// Any functions passed to the state machine do not need to take the lock themselves
	// since the state machine takes the lock for the duration of the event processing.
	// Any functions that expose non atomic state outside of the coordinator must
	// take the read lock when called.
	sync.RWMutex

	started bool
	ctx     context.Context

	/* State machine - using generic statemachine.StateMachineEventLoop */
	stateMachineEventLoop              *statemachine.StateMachineEventLoop[State, *coordinator]
	currentActiveCoordinator           string
	heartbeatIntervalsSinceStateChange int
	heartbeatIntervalsSinceLastReceive int
	transactionsByID                   map[uuid.UUID]transaction.CoordinatorTransaction
	pooledTransactions                 []transaction.CoordinatorTransaction
	assemblyInFlight                   bool      // true while a transaction occupies the single assembly slot
	assemblingTxID                     uuid.UUID // ID of the transaction currently in the assembly slot
	currentBlockHeight                 int64
	effectiveBlockHeight               uint64
	dependencyTracker                  dependencytracker.DependencyTracker
	grapher                            grapher.Grapher
	stateVisibilityTracker             statevisibilitytracker.StateVisibilityStore
	stateViewProvider                  stateview.Provider
	endorserCandidates                 []string       // ENDORSER mode only: candidate nodes for coordinator priority list and heartbeat fan-out
	originatorActivity                 map[string]int // STATIC/SENDER only: heartbeat-intervals since last delegation activity per originator node
	coordinatorPriorityList            []string       // priority-ordered list; index 0 is current active coordinator
	signingIdentity                    signingIdentityState

	// Handover request tracking
	pendingHandoverRequest *common.IdempotentRequest // idempotent request in flight while in State_Elect

	// Endorsement request tracking: the idempotency keys of the endorsement requests currently being
	// processed by a background goroutine on this node as an endorser. Guarded by its own mutex rather
	// than the coordinator's RWMutex above: that lock is held by the event loop for the duration of
	// event processing, so taking it from an endorsement goroutine would invert the lock ordering.
	inFlightEndorsements      map[string]struct{}
	inFlightEndorsementsMutex sync.Mutex

	// Request/state timeout timers
	cancelRequestTimeout func() // cancels the pending request-nudge timer; armed once on Elect entry
	cancelStateTimeout   func() // cancels the pending give-up timer

	/* Config */
	contractAddress                *pldtypes.EthAddress
	blockHeightTolerance           uint64
	closingGracePeriod             int // expressed as a multiple of heartbeat intervals
	inactiveGracePeriod            int // expressed as a multiple of heartbeat intervals
	baseLedgerRevertRetryThreshold int
	assembleErrorRetryThreshhold   int
	signErrorRetryThreshhold       int
	requestTimeout                 time.Duration
	prepareErrorRetry              *retry.Retry
	stateTimeout                   time.Duration
	endorseErrorRetry              *retry.Retry
	nodeName                       string
	coordinatorSelectionBlockRange uint64
	maxInflightTransactions        int
	maxDispatchAhead               int
	dispatchMaxBatchSize           int
	coordinatorSelection           prototk.ContractConfig_CoordinatorSelection

	/* Dependencies */
	domainAPI             components.DomainSmartContract
	components            components.AllComponents
	transportWriter       transport.TransportWriter
	clock                 common.Clock
	engineIntegration     common.EngineIntegration
	newPrivateTransaction func(context.Context, []*components.ValidatedTransaction) error
	syncPoints            syncpoints.SyncPoints
	metrics               metrics.DistributedSequencerMetrics
	notifyOriginator      func(ctx context.Context, event common.Event) // optional callback to push events to the co-located originator

	/* Dispatch loop */
	dispatchQueue            chan queuedDispatch
	dispatchLoopCancel       context.CancelFunc // non-nil iff this coordinator owns a running loop
	dispatchLoopDone         chan struct{}      // per-run done channel; nil = never started / already stopped+waited
	dispatchCommitErrorRetry *retry.Retry       // indefinite retry of the per-batch commit in the dispatch loop
	inFlightTxns             map[uuid.UUID]struct{}
	inFlightMutex            *sync.Cond
}

func NewCoordinator(
	contractAddress *pldtypes.EthAddress,
	domainAPI components.DomainSmartContract,
	allComponents components.AllComponents,
	newPrivateTransaction func(context.Context, []*components.ValidatedTransaction) error,
	transportWriter transport.TransportWriter,
	clock common.Clock,
	engineIntegration common.EngineIntegration,
	syncPoints syncpoints.SyncPoints,
	configuration *pldconf.SequencerConfig,
	nodeName string,
	metrics metrics.DistributedSequencerMetrics,
	notifyOriginator func(ctx context.Context, event common.Event),
	selectionConfig *common.CoordinatorSelectionConfig,
) *coordinator {
	dependencyTracker := dependencytracker.NewDependencyTracker()
	stateVisibilityTracker := statevisibilitytracker.NewStore()
	grapher := grapher.NewGrapher(dependencyTracker, stateVisibilityTracker, confutil.Uint64Min(configuration.BlockHeightTolerance, pldconf.SequencerMinimum.BlockHeightTolerance, *pldconf.SequencerDefaults.BlockHeightTolerance))
	stateViewProvider := stateview.NewProvider(domainAPI.Domain().Name(), contractAddress.HexString(), transportWriter, grapher, allComponents.StateManager())
	c := &coordinator{
		heartbeatIntervalsSinceStateChange: 0,
		transactionsByID:                   make(map[uuid.UUID]transaction.CoordinatorTransaction),
		domainAPI:                          domainAPI,
		components:                         allComponents,
		newPrivateTransaction:              newPrivateTransaction,
		transportWriter:                    transportWriter,
		contractAddress:                    contractAddress,
		dependencyTracker:                  dependencyTracker,
		stateVisibilityTracker:             stateVisibilityTracker,
		stateViewProvider:                  stateViewProvider,
		grapher:                            grapher,
		clock:                              clock,
		engineIntegration:                  engineIntegration,
		syncPoints:                         syncPoints,
		nodeName:                           nodeName,
		metrics:                            metrics,
		notifyOriginator:                   notifyOriginator,
	}

	// Configuration
	coordinatorEventQueueSize := confutil.IntMin(configuration.CoordinatorEventQueueSize, pldconf.SequencerMinimum.CoordinatorEventQueueSize, *pldconf.SequencerDefaults.CoordinatorEventQueueSize)
	coordinatorPriorityEventQueueSize := confutil.IntMin(configuration.CoordinatorPriorityEventQueueSize, pldconf.SequencerMinimum.CoordinatorPriorityEventQueueSize, *pldconf.SequencerDefaults.CoordinatorPriorityEventQueueSize)
	c.maxInflightTransactions = confutil.IntMin(configuration.MaxInflightTransactions, pldconf.SequencerMinimum.MaxInflightTransactions, *pldconf.SequencerDefaults.MaxInflightTransactions)
	c.maxDispatchAhead = confutil.IntMinIfPositive(configuration.MaxDispatchAhead, pldconf.SequencerMinimum.MaxDispatchAhead, *pldconf.SequencerDefaults.MaxDispatchAhead)
	c.dispatchMaxBatchSize = confutil.IntMin(configuration.DispatchMaxBatchSize, pldconf.SequencerMinimum.DispatchMaxBatchSize, *pldconf.SequencerDefaults.DispatchMaxBatchSize)
	c.requestTimeout = confutil.DurationMin(configuration.RequestTimeout, pldconf.SequencerMinimum.RequestTimeout, *pldconf.SequencerDefaults.RequestTimeout)
	c.stateTimeout = confutil.DurationMin(configuration.StateTimeout, pldconf.SequencerMinimum.StateTimeout, *pldconf.SequencerDefaults.StateTimeout)
	c.endorseErrorRetry = retry.NewRetryLimited(&configuration.EndorseErrorRetry, &pldconf.SequencerDefaults.EndorseErrorRetry)
	c.blockHeightTolerance = confutil.Uint64Min(configuration.BlockHeightTolerance, pldconf.SequencerMinimum.BlockHeightTolerance, *pldconf.SequencerDefaults.BlockHeightTolerance)
	c.closingGracePeriod = confutil.IntMin(configuration.ClosingGracePeriod, pldconf.SequencerMinimum.ClosingGracePeriod, *pldconf.SequencerDefaults.ClosingGracePeriod)
	c.inactiveGracePeriod = confutil.IntMin(configuration.InactiveGracePeriod, pldconf.SequencerMinimum.InactiveGracePeriod, *pldconf.SequencerDefaults.InactiveGracePeriod)
	c.baseLedgerRevertRetryThreshold = confutil.IntMin(configuration.BaseLedgerRevertRetryThreshold, pldconf.SequencerMinimum.BaseLedgerRevertRetryThreshold, *pldconf.SequencerDefaults.BaseLedgerRevertRetryThreshold)
	c.assembleErrorRetryThreshhold = confutil.IntMin(configuration.AssembleErrorRetryThreshold, pldconf.SequencerMinimum.AssembleErrorRetryThreshold, *pldconf.SequencerDefaults.AssembleErrorRetryThreshold)
	c.signErrorRetryThreshhold = confutil.IntMin(configuration.SignErrorRetryThreshold, pldconf.SequencerMinimum.SignErrorRetryThreshold, *pldconf.SequencerDefaults.SignErrorRetryThreshold)
	c.prepareErrorRetry = retry.NewRetryLimited(&configuration.PrepareErrorRetry, pldconf.GenericRetryDefaults)
	c.maxInflightTransactions = confutil.IntMin(configuration.MaxInflightTransactions, pldconf.SequencerMinimum.MaxInflightTransactions, *pldconf.SequencerDefaults.MaxInflightTransactions)
	c.coordinatorSelectionBlockRange = confutil.Uint64Min(configuration.BlockRange, pldconf.SequencerMinimum.BlockRange, *pldconf.SequencerDefaults.BlockRange)
	c.dispatchCommitErrorRetry = retry.NewRetryIndefinite(&configuration.DispatchCommitErrorRetry, &pldconf.GenericRetryDefaults.RetryConfig)

	// Initialize coordinator selection state from pre-resolved config.
	c.coordinatorSelection = selectionConfig.Mode
	switch selectionConfig.Mode {
	case prototk.ContractConfig_COORDINATOR_STATIC:
		c.currentActiveCoordinator = selectionConfig.StaticCoordinator
	case prototk.ContractConfig_COORDINATOR_SENDER:
		c.currentActiveCoordinator = nodeName
	case prototk.ContractConfig_COORDINATOR_ENDORSER:
		c.endorserCandidates = selectionConfig.Endorsers
	}

	// Initialize the state machine event loop (state machine + event loop combined)
	c.initializeStateMachineEventLoop(State_Initial, coordinatorEventQueueSize, coordinatorPriorityEventQueueSize)

	c.originatorActivity = make(map[string]int)
	c.inFlightEndorsements = make(map[string]struct{})
	c.inFlightMutex = sync.NewCond(&sync.Mutex{})
	c.inFlightTxns = make(map[uuid.UUID]struct{}, c.maxDispatchAhead)
	c.pooledTransactions = make([]transaction.CoordinatorTransaction, 0, c.maxInflightTransactions)
	c.dispatchQueue = make(chan queuedDispatch, c.maxInflightTransactions)

	return c
}

func (c *coordinator) Start(ctx context.Context) {
	if c.started {
		return
	}
	coordCtx := log.WithLogField(ctx, "role", "coordinator")
	c.ctx = coordCtx

	blockHeight := c.engineIntegration.GetBlockHeight(ctx)
	c.currentBlockHeight = blockHeight
	c.effectiveBlockHeight = common.ComputeEffectiveBlockHeight(uint64(blockHeight), c.coordinatorSelectionBlockRange)

	c.started = true

	context.AfterFunc(ctx, func() {
		// the dispatch loop may be waiting on this mutex when the context is cancelled - this wakes
		// it up so it may exit
		c.inFlightMutex.L.Lock()
		c.inFlightMutex.Broadcast()
		c.inFlightMutex.L.Unlock()
	})

	// Start the state machine event loop
	go c.stateMachineEventLoop.Start(coordCtx)

	// Handle loopback messages to the same node without blocking the event loop
	c.transportWriter.StartLoopbackWriter()

	// Trigger the initial transition out of State_Initial
	c.QueueEvent(coordCtx, &CoordinatorCreatedEvent{})
}

// GetCurrentState returns the current state of the coordinator.
// The state machine has its own mutex for protecting the current state variable.
func (c *coordinator) GetCurrentState() State {
	return c.stateMachineEventLoop.GetCurrentState()
}

func (c *coordinator) StateViewProvider() stateview.Provider {
	return c.stateViewProvider
}

func (c *coordinator) WaitForDone(ctx context.Context) {
	if !c.started {
		return
	}
	c.RLock()
	done := c.dispatchLoopDone
	c.RUnlock()

	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return
		}
	}
	c.stateMachineEventLoop.WaitForDone(ctx)
	c.transportWriter.WaitForDone(ctx)
}

func (c *coordinator) propagateEventToTransaction(ctx context.Context, event transaction.Event) error {
	if txn := c.transactionsByID[event.GetTransactionID()]; txn != nil {
		return txn.HandleEvent(ctx, event)
	} else {
		log.L(ctx).Debugf("ignoring event %s because transaction %s not known to this coordinator", event.TypeString(), event.GetTransactionID().String())
	}
	return nil
}

func (c *coordinator) propagateEventToAllTransactions(ctx context.Context, event common.Event) error {
	for _, txn := range c.transactionsByID {
		err := txn.HandleEvent(ctx, event)
		if err != nil {
			log.L(ctx).Errorf("error handling event %v for transaction %s: %v", event.Type(), txn.GetID().String(), err)
			return err
		}
	}
	return nil
}

// setDispatchedInFlight is called synchronously by a coordinator transaction from within its state
// transition callback (while it holds its own lock) as it enters or leaves State_Dispatched, but only
// for transactions that will dispatch a public transaction. The inflight tx map is kept up to date by
// single tx edits, and the dispatch loop is signalled immediately
func (c *coordinator) setDispatchedInFlight(txID uuid.UUID, inFlight bool) {
	c.inFlightMutex.L.Lock()
	defer c.inFlightMutex.L.Unlock()
	if inFlight {
		c.inFlightTxns[txID] = struct{}{}
	} else {
		delete(c.inFlightTxns, txID)
		c.inFlightMutex.Signal()
	}
	c.metrics.SetInflightDispatchedTxns(len(c.inFlightTxns))
}

// setPooled is called synchronously by a coordinator transaction from within its state transition as
// it enters or leaves State_Pooled, so the pool only ever holds transactions that are currently pooled.
// Transactions only enter or leave State_Pooled on the coordinator event loop, so the pool needs no lock.
// Pooling (or re-pooling) puts the transaction at the back of the queue for best-effort FIFO assembly,
// so a transaction re-assembling after a revert follows any that have never been assembled. A
// transaction that has already been cleaned up is not added back.
func (c *coordinator) setPooled(txID uuid.UUID, pooled bool) {
	txn := c.transactionsByID[txID]
	if txn == nil {
		return
	}
	if pooled {
		c.addTransactionToBackOfPool(txn)
	} else {
		c.removeTransactionFromPool(txn)
	}
}

func (c *coordinator) getTransactionsInStates(ctx context.Context, states []transaction.State) []transaction.CoordinatorTransaction {
	//TODO this could be made more efficient by maintaining a separate index of transactions for each state but that is error prone so
	// deferring until we have a comprehensive test suite to catch errors
	log.L(ctx).Debugf("getting transactions in states: %+v", states)
	matchingStates := make(map[transaction.State]bool)
	for _, state := range states {
		matchingStates[state] = true
	}

	log.L(ctx).Tracef("checking %d transactions for those in states: %+v", len(c.transactionsByID), states)
	matchingTxns := make([]transaction.CoordinatorTransaction, 0, len(c.transactionsByID))
	for _, txn := range c.transactionsByID {
		if matchingStates[txn.GetCurrentState()] {
			log.L(ctx).Debugf("found transaction %s in state %s", txn.GetID().String(), txn.GetCurrentState())
			matchingTxns = append(matchingTxns, txn)
		}
	}
	log.L(ctx).Tracef("%d transactions in states: %+v", len(matchingTxns), states)
	return matchingTxns
}

func (c *coordinator) getTransactionsNotInStates(ctx context.Context, states []transaction.State) []transaction.CoordinatorTransaction {
	log.L(ctx).Debugf("getting transactions not in states: %+v", states)
	excludedStates := make(map[transaction.State]bool)
	for _, state := range states {
		excludedStates[state] = true
	}

	log.L(ctx).Tracef("checking %d transactions for those not in states: %+v", len(c.transactionsByID), states)
	matchingTxns := make([]transaction.CoordinatorTransaction, 0, len(c.transactionsByID))
	for _, txn := range c.transactionsByID {
		if !excludedStates[txn.GetCurrentState()] {
			log.L(ctx).Debugf("found transaction %s in state %s", txn.GetID().String(), txn.GetCurrentState())
			matchingTxns = append(matchingTxns, txn)
		}
	}
	log.L(ctx).Tracef("%d transactions not in states: %+v", len(matchingTxns), states)
	return matchingTxns
}
