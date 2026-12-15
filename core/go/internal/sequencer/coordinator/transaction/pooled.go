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
package transaction

import (
	"context"
	"time"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/core/internal/msgs"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/common"
	"github.com/LFDT-Paladin/paladin/core/internal/sequencer/syncpoints"
	"github.com/LFDT-Paladin/paladin/core/pkg/proto/engine"
	"github.com/google/uuid"
)

func action_InitializeForNewAssembly(ctx context.Context, txn *coordinatorTransaction, event common.Event) error {
	return txn.initializeForNewAssembly(ctx)
}

func action_AddToPool(_ context.Context, t *coordinatorTransaction, _ common.Event) error {
	t.setPooled(t.pt.ID, true)
	return nil
}

func action_RemoveFromPool(_ context.Context, t *coordinatorTransaction, _ common.Event) error {
	t.setPooled(t.pt.ID, false)
	return nil
}

// Initializes (or re-initializes) the transaction as it arrives in the pool
func (t *coordinatorTransaction) initializeForNewAssembly(ctx context.Context) error {
	// Reset anything that might have been updated during an initial attempt to assembly, endorse and dispatch this TX. This is a no-op if this is the first
	// and only time we pool & assemble this transaction but if we're re-pooling for any reason we must clear the post-assembly and any post-assembly
	// dependencies from a previous version of the grapher.
	t.pt.CleanUpPostAssemblyData()
	t.dependencyTracker.GetChainedDeps().ForgetChainedChild(ctx, t.pt.ID)
	// Clear post-assembly dependencies. Chained dependencies are tracked separately and persist.
	t.pendingPreDispatchRequest = nil
	t.resetGrapherLocks(ctx)
	t.clearTimeoutSchedules()
	t.resetEndorsementRequests(ctx)

	return nil
}

func action_ResetTransactionLocks(ctx context.Context, txn *coordinatorTransaction, _ common.Event) error {
	log.L(ctx).Debugf("resetting transaction locks for %s", txn.pt.ID.String())
	// Clear minted-state index immediately when resetting in-memory transaction state to avoid
	// later assembles binding to stale minters that have already been reset/reverted.
	txn.resetGrapherLocks(ctx)
	return nil
}

// resetGrapherLocks removes the transaction and its locks from the grapher. When that removes create locks, the
// assembled outputs they held will never exist, so the coordinator is told in case the assembly in flight chose one
// of them as an input.
func (t *coordinatorTransaction) resetGrapherLocks(ctx context.Context) {
	if t.grapher.ForgetTransactionAndLocks(ctx, t.pt.ID) {
		t.queueEventForCoordinator(ctx, &common.GrapherLocksResetEvent{
			BaseEvent:     common.BaseEvent{EventTime: time.Now()},
			TransactionID: t.pt.ID,
		})
	}
}

func guard_HasUnassembledDependencies(ctx context.Context, txn *coordinatorTransaction) bool {
	return txn.dependencyTracker.GetPreassemblyDeps().HasPrerequisite(ctx, txn.pt.ID) ||
		txn.dependencyTracker.GetChainedDeps().HasUnassembledDependencies(ctx, txn.pt.ID)
}

func action_MarkChainedDependencyAssembled(ctx context.Context, txn *coordinatorTransaction, event common.Event) error {
	e := event.(*DependencySelectedForAssemblyEvent)
	log.L(ctx).Debugf("marking chained dependency %s as assembled for TX %s", e.SourceTransactionID, txn.pt.ID)
	txn.dependencyTracker.GetChainedDeps().DeleteUnassembledDependencies(ctx, txn.pt.ID, e.SourceTransactionID)
	return nil
}

func validator_IsChainedDependency(ctx context.Context, txn *coordinatorTransaction, event common.Event) (bool, error) {
	var sourceID uuid.UUID
	switch e := event.(type) {
	case *DependencySelectedForAssemblyEvent:
		sourceID = e.SourceTransactionID
	case *DependencyResetEvent:
		sourceID = e.SourceTransactionID
	case *DependencyConfirmedRevertedEvent:
		sourceID = e.SourceTransactionID
	default:
		return false, nil
	}
	for _, depID := range txn.dependencyTracker.GetChainedDeps().GetPrerequisites(ctx, txn.pt.ID) {
		if depID == sourceID {
			return true, nil
		}
	}
	return false, nil
}

func action_MarkChainedDependencyUnassembled(ctx context.Context, txn *coordinatorTransaction, event common.Event) error {
	var sourceID uuid.UUID
	switch e := event.(type) {
	case *DependencyResetEvent:
		sourceID = e.SourceTransactionID
	case *DependencyConfirmedRevertedEvent:
		sourceID = e.SourceTransactionID
	default:
		return nil
	}
	log.L(ctx).Debugf("marking chained dependency %s as unassembled for TX %s", sourceID, txn.pt.ID)
	txn.dependencyTracker.GetChainedDeps().AddUnassembledDependencies(ctx, txn.pt.ID, sourceID)
	return nil
}

func action_NotifyDependentsOfReset(ctx context.Context, txn *coordinatorTransaction, _ common.Event) error {
	// We emit a DependencyResetEvent for chained and post assembly dependencies whenever we transition to
	// State_Pooled or State_PreAssembly_Blocked.
	// For the initial transition from State_Initial and the transition from State_Assembling to State_Pooled
	// the only dependents we expect are chained dependencies
	txn.notifyDependentsOfReset(ctx)

	// Once dependents have been notified of reset, remove ourselves from the grapher (and indirectly
	// clear post-assemble dependencies) so repeated reset events while dispatched are no-ops and stale
	// dependency links are dropped.
	txn.resetGrapherLocks(ctx)
	return nil
}

func (t *coordinatorTransaction) notifyDependentsOfReset(ctx context.Context) {
	for _, dependentID := range append(t.dependencyTracker.GetPostAssemblyDeps().GetDependents(ctx, t.pt.ID), t.dependencyTracker.GetChainedDeps().GetDependents(ctx, t.pt.ID)...) {
		err := t.coordinatorTransactionHandleEvent(ctx, dependentID, &DependencyResetEvent{
			BaseCoordinatorEvent: BaseCoordinatorEvent{
				TransactionID: dependentID,
			},
			SourceTransactionID: t.pt.ID,
		})
		if err != nil {
			log.L(ctx).Errorf("error notifying dependents of reset for TX %s: %s", t.pt.ID, err)
		}
	}
}

// guard_HasRevertedChainedDependency returns true if any chained dependency is in State_Reverted.
// Used on Event_Delegated to short-circuit directly to State_Reverted when a dependency has already
// failed by the time this transaction is created.
func guard_HasRevertedChainedDependency(ctx context.Context, txn *coordinatorTransaction) bool {
	for _, depID := range txn.dependencyTracker.GetChainedDeps().GetPrerequisites(ctx, txn.pt.ID) {
		state, ok := txn.getCoordinatorTransactionState(ctx, depID)
		if ok && state == State_Reverted {
			return true
		}
	}
	return false
}

// guard_HasEvictedChainedDependency returns true if any chained dependency is in State_Evicted.
// Used on Event_Delegated to short-circuit directly to State_Evicted when a dependency has already
// been evicted by the time this transaction is created.
func guard_HasEvictedChainedDependency(ctx context.Context, txn *coordinatorTransaction) bool {
	for _, depID := range txn.dependencyTracker.GetChainedDeps().GetPrerequisites(ctx, txn.pt.ID) {
		state, ok := txn.getCoordinatorTransactionState(ctx, depID)
		if ok && state == State_Evicted {
			return true
		}
	}
	return false
}

// action_FinalizeOnRevertedChainedDependencyAtCreation scans the chained dependencies to find the
// reverted one and queues a finalization with the appropriate failure message. This handles the race
// where a chained dependency has already reverted by the time this transaction is delegated.
func action_FinalizeOnRevertedChainedDependencyAtCreation(ctx context.Context, t *coordinatorTransaction, _ common.Event) error {
	for _, depID := range t.dependencyTracker.GetChainedDeps().GetPrerequisites(ctx, t.pt.ID) {
		state, ok := t.getCoordinatorTransactionState(ctx, depID)
		if ok && state == State_Reverted {
			log.L(ctx).Infof("finalizing TX %s at creation due to chained dependency %s already reverted", t.pt.ID, depID)
			var tryFinalize func()
			tryFinalize = func() {
				t.syncPoints.QueueTransactionFinalize(ctx,
					&syncpoints.TransactionFinalizeRequest{
						Domain:          t.pt.Domain,
						ContractAddress: t.pt.Address,
						Originator:      t.originator,
						TransactionID:   t.pt.ID,
						FailureMessage:  i18n.NewError(ctx, msgs.MsgTxMgrDependencyFailed, depID).Error(),
					},
					func(ctx context.Context) {
						log.L(ctx).Debugf("finalized TX %s due to chained dependency failure at creation", t.pt.ID)
					},
					func(ctx context.Context, err error) {
						log.L(ctx).Errorf("error finalizing TX %s due to chained dependency failure at creation: %s", t.pt.ID, err)
						tryFinalize()
					},
				)
			}
			tryFinalize()
			return nil
		}
	}
	return nil
}

func action_NotifyOriginatorOfChainedDependencyFailureAtCreation(ctx context.Context, t *coordinatorTransaction, _ common.Event) error {
	for _, depID := range t.dependencyTracker.GetChainedDeps().GetPrerequisites(ctx, t.pt.ID) {
		state, ok := t.getCoordinatorTransactionState(ctx, depID)
		if ok && state == State_Reverted {
			failureMessage := i18n.NewError(ctx, msgs.MsgTxMgrDependencyFailed, depID).Error()
			return t.transportWriter.SendTransactionConfirmed(ctx, t.originatorNode, &engine.TransactionConfirmed{
				Id:              uuid.New().String(),
				TransactionId:   t.pt.ID.String(),
				ContractAddress: t.pt.Address.HexString(),
				Outcome:         engine.TransactionConfirmed_OUTCOME_REVERTED,
				FailureMessage:  failureMessage,
			})
		}
	}
	return nil
}

func validator_IsPreAssembleDependency(ctx context.Context, txn *coordinatorTransaction, event common.Event) (bool, error) {
	e := event.(*DependencySelectedForAssemblyEvent)
	pre, ok := txn.dependencyTracker.GetPreassemblyDeps().GetPrerequisite(ctx, txn.pt.ID)
	return ok && pre == e.SourceTransactionID, nil
}

func action_RemovePreAssembleDependency(ctx context.Context, txn *coordinatorTransaction, _ common.Event) error {
	txn.dependencyTracker.GetPreassemblyDeps().ClearPrerequisite(ctx, txn.pt.ID)
	return nil
}

func action_RemovePreAssemblePrereqOf(ctx context.Context, txn *coordinatorTransaction, _ common.Event) error {
	txn.dependencyTracker.GetPreassemblyDeps().ClearDependent(ctx, txn.pt.ID)
	return nil
}
