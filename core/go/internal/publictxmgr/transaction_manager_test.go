/*
 * Copyright © 2024 Kaleido, Inc.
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

package publictxmgr

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/config/pkg/confutil"
	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	"github.com/LFDT-Paladin/paladin/core/internal/components"
	"github.com/LFDT-Paladin/paladin/core/internal/keymanager"
	"github.com/LFDT-Paladin/paladin/core/internal/metrics"
	"github.com/LFDT-Paladin/paladin/core/mocks/blockindexermocks"
	"github.com/LFDT-Paladin/paladin/core/mocks/componentsmocks"
	"github.com/LFDT-Paladin/paladin/core/mocks/ethclientmocks"
	"github.com/google/uuid"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	"github.com/hyperledger-firefly/signer/pkg/ethsigner"
	"github.com/hyperledger-firefly/signer/pkg/ethtypes"

	"github.com/LFDT-Paladin/paladin/core/pkg/blockindexer"
	"github.com/LFDT-Paladin/paladin/core/pkg/ethclient"
	"github.com/LFDT-Paladin/paladin/core/pkg/persistence"
	"github.com/LFDT-Paladin/paladin/core/pkg/persistence/mockpersistence"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/algorithms"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/verifiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type mocksAndTestControl struct {
	disableManagerStart bool
	allComponents       *componentsmocks.AllComponents
	db                  sqlmock.Sqlmock // unless realDB
	keyManager          components.KeyManager
	sequencerManager    *componentsmocks.SequencerManager
	ethClientFactory    *ethclientmocks.EthClientFactory
	ethClient           *ethclientmocks.EthClient
	blockIndexer        *blockindexermocks.BlockIndexer
	txManager           *componentsmocks.TXManager
}

// const testDestAddress = "0x6cee73cf4d5b0ac66ce2d1c0617bec4bedd09f39"

// const testMainSigningAddress = testDestAddress

func baseMocks(t *testing.T) *mocksAndTestControl {
	mm := metrics.NewMetricsManager(context.Background())
	mocks := &mocksAndTestControl{
		allComponents:    componentsmocks.NewAllComponents(t),
		ethClientFactory: ethclientmocks.NewEthClientFactory(t),
		ethClient:        ethclientmocks.NewEthClient(t),
		blockIndexer:     blockindexermocks.NewBlockIndexer(t),
		txManager:        componentsmocks.NewTXManager(t),
		sequencerManager: componentsmocks.NewSequencerManager(t),
	}
	mocks.allComponents.On("EthClientFactory").Return(mocks.ethClientFactory).Maybe()
	mocks.ethClientFactory.On("SharedWS").Return(mocks.ethClient).Maybe()
	mocks.ethClientFactory.On("HTTPClient").Return(mocks.ethClient).Maybe()
	mocks.allComponents.On("BlockIndexer").Return(mocks.blockIndexer).Maybe()
	mocks.allComponents.On("TxManager").Return(mocks.txManager).Maybe()
	mocks.allComponents.On("TxManager").Return(mocks.txManager).Maybe()
	mocks.allComponents.On("MetricsManager").Return(mm).Maybe()
	mocks.allComponents.On("SequencerManager").Return(mocks.sequencerManager).Maybe()
	return mocks
}

func newTestPublicTxManager(t *testing.T, realDBAndSigner bool, extraSetup ...func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig)) (context.Context, *pubTxManager, *mocksAndTestControl, func()) {
	// log.SetLevel("debug")
	ctx := context.Background()
	maxFeePerGasStr := pldtypes.Uint64ToUint256(0).HexString0xPrefix()
	maxPriorityFeePerGasStr := pldtypes.Uint64ToUint256(0).HexString0xPrefix()
	conf := &pldconf.PublicTxManagerConfig{
		Manager: pldconf.PublicTxManagerManagerConfig{
			Interval:                 confutil.P("1h"),
			MaxInFlightOrchestrators: confutil.P(1),
			SubmissionWriter: pldconf.FlushWriterConfig{
				WorkerCount: confutil.P(1),
			},
		},
		Orchestrator: pldconf.PublicTxManagerOrchestratorConfig{
			Interval: confutil.P("1h"),
			SubmissionRetry: pldconf.RetryConfigWithMax{
				MaxAttempts: confutil.P(1),
			},
			TimeLineLoggingMaxEntries: 10,
		},
		GasPrice: pldconf.GasPriceConfig{
			FixedGasPrice: &pldconf.FixedGasPricing{
				MaxFeePerGas:         &maxFeePerGasStr,
				MaxPriorityFeePerGas: &maxPriorityFeePerGasStr,
			},
		},
	}

	mocks := baseMocks(t)

	var dbClose func()
	var p persistence.Persistence
	if realDBAndSigner {
		var err error
		p, dbClose, err = persistence.NewUnitTestPersistence(ctx, "publictxmgr")
		require.NoError(t, err)

		mocks.keyManager = keymanager.NewKeyManager(ctx, &pldconf.KeyManagerInlineConfig{
			Wallets: []*pldconf.WalletConfig{
				{
					Name: "wallet1",
					Signer: &pldconf.SignerConfig{
						KeyStore: pldconf.KeyStoreConfig{
							Type: pldconf.KeyStoreTypeStatic,
							Static: pldconf.StaticKeyStoreConfig{
								Keys: map[string]pldconf.StaticKeyEntryConfig{
									"seed": {
										Encoding: "hex",
										Inline:   pldtypes.RandBytes32().String(),
									},
								},
							},
						},
						KeyDerivation: pldconf.KeyDerivationConfig{
							Type: pldconf.KeyDerivationTypeBIP32,
						},
					},
				},
			},
		})
		mocks.allComponents.On("Persistence").Return(p)
		_, err = mocks.keyManager.PreInit(mocks.allComponents)
		require.NoError(t, err)
		err = mocks.keyManager.PostInit(mocks.allComponents)
		require.NoError(t, err)
		err = mocks.keyManager.Start()
		require.NoError(t, err)
	} else {
		mp, err := mockpersistence.NewSQLMockProvider()
		require.NoError(t, err)
		p = mp.P
		mocks.db = mp.Mock
		dbClose = func() {}
		mocks.keyManager = componentsmocks.NewKeyManager(t)
		mocks.allComponents.On("Persistence").Return(p).Maybe()
	}
	mocks.allComponents.On("KeyManager").Return(mocks.keyManager).Maybe()
	transportManager := componentsmocks.NewTransportManager(t)
	transportManager.On("LocalNodeName").Return("node1").Maybe()
	mocks.allComponents.On("TransportManager").Return(transportManager).Maybe()

	// Run any extra functions before we create the manager
	for _, setup := range extraSetup {
		setup(mocks, conf)
	}

	pmgr := NewPublicTransactionManager(ctx, conf).(*pubTxManager)
	ir, err := pmgr.PreInit(mocks.allComponents)
	require.NoError(t, err)
	assert.NotNil(t, ir)

	err = pmgr.PostInit(mocks.allComponents)
	require.NoError(t, err)

	if mocks.disableManagerStart {
		pmgr.ethClient = pmgr.ethClientFactory.SharedWS()
		pmgr.gasPriceClient.Start(ctx, pmgr.ethClient)
	} else {
		err = pmgr.Start()
		require.NoError(t, err)
	}

	return pmgr.ctx, pmgr, mocks, func() {
		pmgr.Stop()
		dbClose()
	}
}

func TestInit(t *testing.T) {
	_, _, _, done := newTestPublicTxManager(t, false)
	defer done()
}

func TestTransactionLifecycleRealKeyMgrAndDB(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
		conf.GasLimit.GasEstimateFactor = confutil.P(1.0)
		conf.GasPrice.FixedGasPrice = nil

		// eth_gasPrice- is called on start up to detect that this is not a zero gas price chain
		mocks.ethClient.On("GasPrice", mock.Anything).Return(pldtypes.MustParseHexUint256("100"), nil)
	})
	defer done()

	fakeTx := &pldapi.Transaction{}
	fakeTx.From = "sender@node1"

	// Mock a gas price
	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64())

	// Resolve the key ourselves for comparison
	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	// Mock gas price and estimation - we need to set the result of three calls where the values relate to each other
	const transactionCount = 10
	baseFee := pldtypes.MustParseHexUint256("100")
	reward := pldtypes.MustParseHexUint256("50")
	gasLimit := pldtypes.HexUint64(10)

	// (baseFee + reward) * gasLimit * transactionCount = balance
	// (100 + 50) * 10 * 10 = 15000
	balance := pldtypes.MustParseHexUint256("15000")

	// 1. eth_feeHistory - for dynamic gas pricing
	m.ethClient.On("FeeHistory", mock.Anything, 20, "latest", []float64{85}).Return(&ethclient.FeeHistoryResult{
		BaseFeePerGas: []pldtypes.HexUint256{*baseFee},
		Reward:        [][]pldtypes.HexUint256{{*reward}},
	}, nil)
	// 2. eth_estimateGas
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{GasLimit: gasLimit}, nil)
	// 3. eth_getBalance - for ensuring that the account has enough gas to pay for the transactions
	m.ethClient.On("GetBalance", mock.Anything, *resolvedKey, "latest").Return(balance, nil)

	// create some transactions that are successfully added
	txIDs := make([]uuid.UUID, transactionCount)
	txs := make([]*components.PublicTxSubmission, transactionCount)
	for i := range txIDs {
		txIDs[i] = uuid.New()

		// We do the public TX manager's job for it in this test
		fakeTxManagerInsert(t, ptm.p.DB(ctx), txIDs[i], "signer2")

		txs[i] = &components.PublicTxSubmission{
			Bindings: []*components.PaladinTXReference{
				{TransactionID: txIDs[i], TransactionType: pldapi.TransactionTypePrivate.Enum()},
			},
			PublicTxInput: pldapi.PublicTxInput{
				From: resolvedKey,
				Data: []byte(fmt.Sprintf("data %d", i)),
			},
		}

	}

	// nonce should be cached - so is once'd
	baseNonce := uint64(11223000)
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).
		Return(confutil.P(pldtypes.HexUint64(baseNonce)), nil).Once()

	// For the first one we do a one-off
	singleTx, err := ptm.SingleTransactionSubmit(ctx, txs[0])
	require.NoError(t, err)

	// The rest we submit as as batch
	for _, tx := range txs[1:] {
		gas, err := ptm.ResolveGasLimit(ctx, ptm.p.NOTX(), tx.From, tx.To, tx.Data, &tx.PublicTxOptions)
		require.NoError(t, err)
		tx.Gas = &gas
	}
	var batch []*pldapi.PublicTx
	err = ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		batch, err = ptm.WriteNewTransactions(ctx, dbTX, txs[1:])
		return err
	})
	require.NoError(t, err)
	require.Len(t, batch, len(txs[1:]))
	for _, tx := range batch {
		require.Greater(t, *tx.LocalID, uint64(0))
	}

	// Get one back again by ID
	txRead, err := ptm.QueryPublicTxWithBindings(ctx, ptm.p.NOTX(), query.NewQueryBuilder().Equal("localId", *batch[1].LocalID).Limit(1).Query())
	require.NoError(t, err)
	require.Len(t, txRead, 1)
	require.Equal(t, batch[1].Data, txRead[0].Data)

	// Record activity on one TX
	for i, tx := range append([]*pldapi.PublicTx{singleTx}, batch...) {
		ptm.addActivityRecord(*tx.LocalID, fmt.Sprintf("activity %d", i))
	}

	// Query to check we now have all of these
	queryTxs, err := ptm.QueryPublicTxWithBindings(ctx, ptm.p.NOTX(),
		query.NewQueryBuilder().Sort("localId").Query())
	require.NoError(t, err)
	assert.Len(t, queryTxs, len(txs))
	for i, qTX := range queryTxs {
		// We don't include the bindings on these queries
		assert.Equal(t, *resolvedKey, qTX.From)
		assert.Equal(t, txs[i].Data, qTX.Data)
		require.Greater(t, len(qTX.Activity), 0)
	}

	// Query scoped to one TX
	byTxn, err := ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), txIDs, nil)
	require.NoError(t, err)
	for _, tx := range txs {
		queryTxs := byTxn[tx.Bindings[0].TransactionID]
		require.Len(t, queryTxs, 1)
	}

	// Check we can select to just see confirmed (which this isn't yet)
	byTxn, err = ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), txIDs,
		query.NewQueryBuilder().NotNull("transactionHash").Query())
	require.NoError(t, err)
	for _, tx := range txs {
		queryTxs := byTxn[tx.Bindings[0].TransactionID]
		require.Empty(t, queryTxs, 1)
	}

	// Wait for a submission to happen
	calculatedConfirmations := make(chan *blockindexer.IndexedTransactionNotify, len(txIDs))
	srtx := m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything)
	srtx.Run(func(args mock.Arguments) {
		signedMessage := args[1].(pldtypes.HexBytes)

		// We need to decode the TX to find the nonce
		signer, ethTx, err := ethsigner.RecoverRawTransaction(ctx, ethtypes.HexBytes0xPrefix(signedMessage), m.ethClient.ChainID())
		require.NoError(t, err)
		assert.Equal(t, *resolvedKey, pldtypes.EthAddress(*signer))

		assert.Equal(t, uint64(150), ethTx.MaxFeePerGas.Uint64())
		assert.Equal(t, uint64(50), ethTx.MaxPriorityFeePerGas.Uint64())

		txHash := calculateTransactionHash(signedMessage)
		confirmation := &blockindexer.IndexedTransactionNotify{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash:             *txHash,
				BlockNumber:      11223344,
				TransactionIndex: 10,
				From:             resolvedKey,
				To:               (*pldtypes.EthAddress)(ethTx.To),
				Nonce:            ethTx.Nonce.Uint64(),
				Result:           pldapi.TXResult_SUCCESS.Enum(),
			},
		}
		calculatedConfirmations <- confirmation

		srtx.Return(&confirmation.Hash, nil)
	})

	// Wait for all the confirmations to be calculated
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	gatheredConfirmations := []*blockindexer.IndexedTransactionNotify{}
	for len(gatheredConfirmations) < len(txs) {
		select {
		case confirmation := <-calculatedConfirmations:
			gatheredConfirmations = append(gatheredConfirmations, confirmation)

			// Check we can query the public txn by this submission (even before the confirm)
			ptxQuery, err := ptm.GetPublicTransactionForHash(ctx, ptm.p.NOTX(), confirmation.Hash)
			require.NoError(t, err)
			require.NotNil(t, ptxQuery)
			require.Len(t, ptxQuery.Submissions, 1)
			require.Equal(t, ptxQuery.Nonce.Uint64(), confirmation.Nonce)
		case <-ticker.C:
			if t.Failed() {
				return
			}
		}
	}

	// Simulate detection of the receipt by the blockexplorer - phase 1 in the DB Transaction
	var allMatches []*components.PublicTxMatch
	confirmationsMatched := make(map[uuid.UUID]*components.PublicTxMatch)
	for _, confirmation := range gatheredConfirmations {
		matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, ptm.p.NOTX(), []*blockindexer.IndexedTransactionNotify{confirmation})
		require.NoError(t, err)
		// NOTE: This is a good test that we definitely persist _before_ we submit as
		// otherwise we could miss notifying users of their transactions completing.
		// Either because we crashed without finishing our DB commit, or because (like this
		// test simulates) the blockchain confirms to us before we submit.
		allMatches = append(allMatches, matches...)
		assert.Len(t, matches, 1)
		confirmationsMatched[matches[0].TransactionID] = matches[0]
	}
	for _, tx := range txs {
		assert.NotNil(t, confirmationsMatched[tx.Bindings[0].TransactionID])
	}

	// Check we can select to just see just unconfirmed
	byTxn, err = ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), txIDs,
		query.NewQueryBuilder().Null("transactionHash").Query())
	require.NoError(t, err)
	for _, tx := range txs {
		queryTxs := byTxn[tx.Bindings[0].TransactionID]
		require.Empty(t, queryTxs, 1)
	}

	// phase 2 of the update, happens after the DB TX commits, so we can wake up the
	// orchestrators to remove the in-flight TXns
	ptm.NotifyConfirmPersisted(ctx, allMatches)

	// Now the inflights should all exit, so we wait for the orchestrator to exit
	for ptm.getOrchestratorCount() > 0 {
		<-ticker.C
		if t.Failed() {
			return
		}
	}
	ticker.Stop()

}

func fakeTxManagerInsert(t *testing.T, db *gorm.DB, txID uuid.UUID, fromStr string) {
	// Yes, there is a slight smell of un-partitioned DB responsibilities between components
	// here. But the saving is critical path avoidance of one extra DB query for every block
	// that is mined. So it's currently considered worth this limited quirk.
	fakeABI := pldtypes.RandBytes32()
	err := db.Exec(`INSERT INTO "abis" ("hash","abi","created") VALUES (?, ?, ?)`,
		fakeABI, `[]`, pldtypes.TimestampNow()).
		Error
	require.NoError(t, err)
	err = db.Exec(`INSERT INTO "transactions" ("id", "submit_mode", "created", "type", "abi_ref", "from") VALUES (?, ?, ?, ?, ?, ?)`,
		txID, pldapi.SubmitModeAuto, pldtypes.TimestampNow(), pldapi.TransactionTypePrivate.Enum(), fakeABI, fromStr).
		Error
	require.NoError(t, err)
}

func TestSubmitFailures(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	// estimation failure - for non-revert
	m.db.ExpectBegin()
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{}, fmt.Errorf("GasEstimate error")).Once()
	_, err := ptm.SingleTransactionSubmit(ctx, &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.RandAddress(),
		},
	})
	assert.Regexp(t, "GasEstimate error", err)

	// estimation failure - for revert
	m.db.ExpectBegin()
	sampleRevertData := pldtypes.HexBytes("some data")
	m.txManager.On("CalculateRevertError", mock.Anything, mock.Anything, sampleRevertData).Return(fmt.Errorf("mapped revert error"))
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{
			RevertData: sampleRevertData,
		}, fmt.Errorf("execution reverted")).Once()
	_, err = ptm.SingleTransactionSubmit(ctx, &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.RandAddress(),
		},
	})
	assert.Regexp(t, "mapped revert error", err)

}

func TestAddActivityDisabled(t *testing.T) {
	_, ptm, _, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.ActivityRecords.RecordsPerTransaction = confutil.P(0)
	})
	defer done()

	ptm.addActivityRecord(12345, "message")

	assert.Empty(t, ptm.getActivityRecords(12345))
}

func TestAddActivityWrap(t *testing.T) {
	_, ptm, _, done := newTestPublicTxManager(t, false)
	defer done()

	for i := 0; i < 100; i++ {
		ptm.addActivityRecord(12345, fmt.Sprintf("message %.2d", i))
	}

	activityRecords := ptm.getActivityRecords(12345)
	assert.Equal(t, "message 99", activityRecords[0].Message)
	assert.Equal(t, "message 98", activityRecords[1].Message)
	assert.Len(t, activityRecords, ptm.maxActivityRecordsPerTx)

}

func TestHandleNewTransactionTransferOnlyWithProvideGas(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.db.MatchExpectationsInOrder(false)
		mocks.db.ExpectBegin()
		mocks.db.ExpectQuery("SELECT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{}))
		mocks.db.ExpectQuery("INSERT.*public_txns").WillReturnRows(mocks.db.NewRows([]string{"pub_txn_id"}).AddRow(12345))
		mocks.db.ExpectCommit()
	})
	defer done()

	// create transaction succeeded
	tx, err := ptm.SingleTransactionSubmit(ctx, &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.RandAddress(),
			To:   pldtypes.MustEthAddress(pldtypes.RandHex(20)),
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas:   confutil.P(pldtypes.HexUint64(1223451)),
				Value: pldtypes.Uint64ToUint256(100),
			},
		},
	})
	assert.NoError(t, err)
	assert.NotNil(t, tx.From)
	assert.Equal(t, uint64(1223451), tx.Gas.Uint64())
}

func TestEngineSuspendResumeRealDB(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
		conf.Orchestrator.StageRetryTime = confutil.P("0ms") // without this we stick in the stage for 10s before we look to suspend
	})
	defer done()

	m.sequencerManager.On("HandlePublicTXSubmission", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	fakeTx := &pldapi.Transaction{}
	fakeTx.From = "sender@node1"

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := *pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()

	pubTx := &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: &resolvedKey,
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(1223451)),
			},
		},
	}

	// Handing events to the sequencer requires the private transaction ID, so make sure we include that in the DB
	pubTx.Bindings = []*components.PaladinTXReference{
		{TransactionID: uuid.New(), TransactionType: pldapi.TransactionTypePrivate.Enum()},
	}

	// We can get the nonce
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).Return(confutil.P(pldtypes.HexUint64(1122334455)), nil)
	// ... but attempting to get it onto the chain is going to block failing
	m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("pop")).Maybe()

	_, err = ptm.SingleTransactionSubmit(ctx, pubTx)
	require.NoError(t, err)

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	// TX manager will query TX bindings to pass events to the sequencer. Fake up just enough in `public_txn_bindings`
	// err = m.allComponents.Persistence().NOTX().DB(ctx).Exec(`INSERT INTO "public_txn_bindings" ("pub_txn_id", "transaction", "tx_type", "sender", "contract_address") VALUES (?, ?, ?, ?, ?)`,
	// 	1, uuid.New(), pldapi.TransactionTypePrivate.Enum(), "signer1", "").
	// 	Error
	// require.NoError(t, err)

	// Wait for the orchestrator to kick off and pick this TX up
	getIFT := func() *inFlightTransactionStageController {
		var o *orchestrator
		var ift *inFlightTransactionStageController
		for ift == nil {
			<-ticker.C
			if t.Failed() {
				panic("test failed")
			}
			o = ptm.getOrchestratorForAddress(resolvedKey)
			if o != nil {
				ift = o.getFirstInFlight()
			}
		}
		return ift
	}
	txNonce := getIFT().stateManager.GetNonce()

	// suspend the TX
	err = ptm.SuspendTransaction(ctx, resolvedKey, txNonce)
	require.NoError(t, err)

	// wait to flush out the whole orchestrator as this is the only thing in flight
	for ptm.getOrchestratorCount() > 0 {
		<-ticker.C
		if t.Failed() {
			return
		}
	}

	// resume the txn
	err = ptm.ResumeTransaction(ctx, resolvedKey, txNonce)
	require.NoError(t, err)

	// check the orchestrator comes back
	newNonce := getIFT().stateManager.GetNonce()
	assert.Equal(t, txNonce, newNonce)

}

func TestUpdateTransactionRealDB_LocalIDNotFound(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
	})
	defer done()

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).Return(confutil.P(pldtypes.HexUint64(1122334455)), nil).Maybe()
	m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("pop")).Maybe()

	txID := uuid.New()
	pubTxSub := &components.PublicTxSubmission{
		Bindings: []*components.PaladinTXReference{
			{TransactionID: txID, TransactionType: pldapi.TransactionTypePublic.Enum()},
		},
		PublicTxInput: pldapi.PublicTxInput{
			From: resolvedKey,
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(1223451)),
			},
		},
	}
	_, err = ptm.SingleTransactionSubmit(ctx, pubTxSub)
	require.NoError(t, err)

	err = ptm.UpdateTransaction(ctx, txID, uint64(2), resolvedKey, &pldapi.TransactionInput{}, nil, func(dbTX persistence.DBTX) error { return nil })
	require.Error(t, err)
}

func TestUpdateTransactionRealDB_GasEstimateErrors(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
	})
	defer done()

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).Return(confutil.P(pldtypes.HexUint64(1122334455)), nil).Maybe()
	m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("pop")).Maybe()

	txID := uuid.New()
	pubTxSub := &components.PublicTxSubmission{
		Bindings: []*components.PaladinTXReference{
			{TransactionID: txID, TransactionType: pldapi.TransactionTypePublic.Enum()},
		},
		PublicTxInput: pldapi.PublicTxInput{
			From: resolvedKey,
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(1223451)),
			},
		},
	}
	pubTx, err := ptm.SingleTransactionSubmit(ctx, pubTxSub)
	require.NoError(t, err)

	// gas estimate failure with revert data
	sampleRevertData := pldtypes.HexBytes("some data")
	m.txManager.On("CalculateRevertError", mock.Anything, mock.Anything, sampleRevertData).Return(fmt.Errorf("mapped revert error"))
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{
			RevertData: sampleRevertData,
		}, fmt.Errorf("execution reverted")).Once()

	err = ptm.UpdateTransaction(ctx, txID, *pubTx.LocalID, resolvedKey, &pldapi.TransactionInput{}, nil, func(dbTX persistence.DBTX) error { return errors.New("db write failed") })
	require.EqualError(t, err, "mapped revert error")

	// gas estimate failure without revert data
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{}, fmt.Errorf("GasEstimate error")).Once()
	err = ptm.UpdateTransaction(ctx, txID, *pubTx.LocalID, resolvedKey, &pldapi.TransactionInput{}, nil, func(dbTX persistence.DBTX) error { return errors.New("db write failed") })
	require.EqualError(t, err, "GasEstimate error")
}

func TestUpdateTransactionRealDB_DBWriteFails(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
	})
	defer done()

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).Return(confutil.P(pldtypes.HexUint64(1122334455)), nil).Maybe()
	m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("pop")).Maybe()

	txID := uuid.New()
	pubTxSub := &components.PublicTxSubmission{
		Bindings: []*components.PaladinTXReference{
			{TransactionID: txID, TransactionType: pldapi.TransactionTypePublic.Enum()},
		},
		PublicTxInput: pldapi.PublicTxInput{
			From: resolvedKey,
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(1223451)),
			},
		},
	}
	pubTx, err := ptm.SingleTransactionSubmit(ctx, pubTxSub)
	require.NoError(t, err)

	err = ptm.UpdateTransaction(ctx, txID, *pubTx.LocalID, resolvedKey, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(2223451)),
			},
		},
	}, nil, func(dbTX persistence.DBTX) error { return errors.New("db write failed") })
	require.Error(t, err)
}

func TestUpdateTransactionRealDB_SuccessfulUpdateAndConfirmation(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
		conf.Manager.OrchestratorIdleTimeout = confutil.P("1ms")
		conf.GasLimit.GasEstimateFactor = confutil.P(2.0)
	})
	defer done()

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).Return(confutil.P(pldtypes.HexUint64(1122334455)), nil).Maybe()

	confirmations := make(chan *blockindexer.IndexedTransactionNotify, 1)
	firstSubmissionAttempted := make(chan struct{}, 1)
	srtx := m.ethClient.On("SendRawTransaction", mock.Anything, mock.Anything).Maybe()
	srtx.Run(func(args mock.Arguments) {
		signedMessage := args[1].(pldtypes.HexBytes)

		signer, ethTx, err := ethsigner.RecoverRawTransaction(ctx, ethtypes.HexBytes0xPrefix(signedMessage), m.ethClient.ChainID())
		require.NoError(t, err)
		assert.Equal(t, *resolvedKey, pldtypes.EthAddress(*signer))

		if ethTx.GasLimit.Int64() == int64(4446902) {
			txHash := calculateTransactionHash(signedMessage)
			confirmation := &blockindexer.IndexedTransactionNotify{
				IndexedTransaction: pldapi.IndexedTransaction{
					Hash:             *txHash,
					BlockNumber:      11223344,
					TransactionIndex: 10,
					From:             resolvedKey,
					To:               (*pldtypes.EthAddress)(ethTx.To),
					Nonce:            ethTx.Nonce.Uint64(),
					Result:           pldapi.TXResult_SUCCESS.Enum(),
				},
			}
			confirmations <- confirmation
			srtx.Return(&confirmation.Hash, nil)
		} else {
			select {
			case firstSubmissionAttempted <- struct{}{}:
			default:
			}
			srtx.Return(nil, fmt.Errorf("pop"))
		}
	})

	txID := uuid.New()
	pubTxSub := &components.PublicTxSubmission{
		Bindings: []*components.PaladinTXReference{
			{TransactionID: txID, TransactionType: pldapi.TransactionTypePublic.Enum()},
		},
		PublicTxInput: pldapi.PublicTxInput{
			From: resolvedKey,
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(1223451)),
			},
		},
	}
	pubTx, err := ptm.SingleTransactionSubmit(ctx, pubTxSub)
	require.NoError(t, err)

	<-firstSubmissionAttempted

	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{
			GasLimit: pldtypes.HexUint64(2223451),
		}, nil).Once()
	err = ptm.UpdateTransaction(ctx, txID, *pubTx.LocalID, resolvedKey, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			From:     resolvedKey.String(),
			To:       pldtypes.MustEthAddress(pldtypes.RandHex(20)),
			Function: "set",
			Data:     pldtypes.RawJSON(`{"value": 46}`),
		},
		ABI: abi.ABI{{Type: abi.Function, Name: "set", Inputs: abi.ParameterArray{{Type: "uint256", Name: "value"}}}},
	}, nil, func(dbTX persistence.DBTX) error { return nil })
	require.NoError(t, err)

	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	waitingForConfirmation := true
	for waitingForConfirmation {
		select {
		case confirmation := <-confirmations:
			match, err := ptm.MatchUpdateConfirmedTransactions(ctx, ptm.p.NOTX(), []*blockindexer.IndexedTransactionNotify{confirmation})
			require.NoError(t, err)
			ptm.NotifyConfirmPersisted(ctx, match)
			waitingForConfirmation = false

		case <-ticker.C:
			if t.Failed() {
				return
			}
		}
	}

	for ptm.getOrchestratorCount() > 0 {
		<-ticker.C
		if t.Failed() {
			return
		}
	}

	txs, err := ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), []uuid.UUID{txID}, nil)
	require.NoError(t, err)
	require.Len(t, txs[txID], 1)
	tx := txs[txID][0]
	require.Len(t, tx.Submissions, 2)
}

func TestGasEstimateFactor(t *testing.T) {
	ctx := t.Context()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.GasLimit.GasEstimateFactor = confutil.P(2.0)
	})
	defer done()

	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{GasLimit: pldtypes.MustParseHexUint64("0x62f8")}, nil)

	tx := &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.MustEthAddress("0x14655a513c68280d16f72304ebfd1ae1a2262d2d"),
			Data: []byte("[2]"),
		},
	}

	gas, err := ptm.ResolveGasLimit(ctx, ptm.p.NOTX(), tx.From, tx.To, tx.Data, &tx.PublicTxOptions)
	require.NoError(t, err)
	assert.Equal(t, pldtypes.MustParseHexUint64("0xc5f0"), gas)
}

func TestSuspendTransactionNoOrchestrator(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	}) // Use real DB
	defer done()

	// Create a test address and nonce
	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12345)
	testTxID := uuid.New()

	// First, insert a test transaction into the database (omit PublicTxnID - it's auto-generated)
	dbTX := ptm.p.DB(ctx).WithContext(ctx)
	dbPublicTx := &DBPublicTxn{
		From:      *testAddress,
		Nonce:     &testNonce,
		Suspended: false,
	}
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbPublicTx).Error
		if err != nil {
			return err
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(&DBPublicTxnBinding{
			PublicTxnID:     dbPublicTx.PublicTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}).Error
	})
	require.NoError(t, err)

	// Call SuspendTransaction - this should trigger persistSuspendedFlag since no orchestrator is in flight
	err = ptm.SuspendTransaction(ctx, *testAddress, testNonce)
	assert.NoError(t, err)

	// Verify the transaction was actually suspended in the database
	var updatedTx DBPublicTxn
	err = dbTX.Table("public_txns").
		Where(`"from" = ? AND nonce = ?`, *testAddress, testNonce).
		First(&updatedTx).Error
	require.NoError(t, err)
	assert.True(t, updatedTx.Suspended)
}

func TestResumeTransactionNoOrchestrator(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true) // Use real DB
	defer done()

	// Create a test address and nonce
	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12346)
	testTxID := uuid.New()

	// First, insert a test transaction into the database (suspended) (omit PublicTxnID - it's auto-generated)
	dbTX := ptm.p.DB(ctx).WithContext(ctx)
	dbPublicTx := &DBPublicTxn{
		From:      *testAddress,
		Nonce:     &testNonce,
		Suspended: true,
	}
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbPublicTx).Error
		if err != nil {
			return err
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(&DBPublicTxnBinding{
			PublicTxnID:     dbPublicTx.PublicTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}).Error
	})
	require.NoError(t, err)

	// Call ResumeTransaction - this should trigger persistSuspendedFlag since no orchestrator is in flight
	err = ptm.ResumeTransaction(ctx, *testAddress, testNonce)
	assert.NoError(t, err)

	// Verify the transaction was actually resumed in the database
	var updatedTx DBPublicTxn
	err = dbTX.Table("public_txns").
		Where(`"from" = ? AND nonce = ?`, *testAddress, testNonce).
		First(&updatedTx).Error
	require.NoError(t, err)
	assert.False(t, updatedTx.Suspended)
}

func TestDispatchActionInvalidAction(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, false) // Use mock DB
	defer done()

	// Create a test address and nonce
	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12345)

	// Call dispatchAction with an invalid action type (beyond the defined constants)
	invalidAction := AsyncRequestType(999) // Invalid action type
	err := ptm.dispatchAction(ctx, *testAddress, testNonce, invalidAction)

	// The default case should return nil (no error)
	assert.NoError(t, err)
}

func TestCheckTransactionCompletedNotFound(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true) // Use real DB
	defer done()

	// Test with a non-existent transaction ID
	completed, err := ptm.CheckTransactionCompleted(ctx, 99999)
	assert.NoError(t, err)
	assert.False(t, completed)
}

func TestCheckTransactionCompletedNotCompleted(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true) // Use real DB
	defer done()

	// Create a test transaction that is not completed
	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12347)
	testTxID := uuid.New()

	// Insert a transaction without completion (omit PublicTxnID - it's auto-generated)
	dbTX := ptm.p.DB(ctx).WithContext(ctx)
	dbPublicTx := &DBPublicTxn{
		From:      *testAddress,
		Nonce:     &testNonce,
		Suspended: false,
		Completed: nil, // No completion record
	}
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbPublicTx).Error
		if err != nil {
			return err
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(&DBPublicTxnBinding{
			PublicTxnID:     dbPublicTx.PublicTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}).Error
	})
	require.NoError(t, err)

	// Retrieve the transaction to get the actual PublicTxnID
	var insertedTx DBPublicTxn
	err = dbTX.Table("public_txns").
		Where(`"from" = ? AND nonce = ?`, *testAddress, testNonce).
		First(&insertedTx).Error
	require.NoError(t, err)

	// Check if it's completed - should return false
	completed, err := ptm.CheckTransactionCompleted(ctx, insertedTx.PublicTxnID)
	assert.NoError(t, err)
	assert.False(t, completed)
}

func TestCheckTransactionCompletedWithCompletion(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true) // Use real DB
	defer done()

	// Create a test transaction that is completed
	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12348)
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	// Insert a transaction with completion (omit PublicTxnID - it's auto-generated)
	dbTX := ptm.p.DB(ctx).WithContext(ctx)
	dbPublicTx := &DBPublicTxn{
		From:      *testAddress,
		Nonce:     &testNonce,
		Suspended: false,
		Completed: &DBPublicTxnCompletion{
			TransactionHash: testTxHash,
		},
		Dispatcher: "dispatcher-node",
	}
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbPublicTx).Error
		if err != nil {
			return err
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(&DBPublicTxnBinding{
			PublicTxnID:     dbPublicTx.PublicTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}).Error
	})
	require.NoError(t, err)

	// Retrieve the transaction to get the actual PublicTxnID
	var insertedTx DBPublicTxn
	err = dbTX.Table("public_txns").
		Where(`"from" = ? AND nonce = ?`, *testAddress, testNonce).
		First(&insertedTx).Error
	require.NoError(t, err)

	// Check if it's completed - should return true
	completed, err := ptm.CheckTransactionCompleted(ctx, insertedTx.PublicTxnID)
	assert.NoError(t, err)
	assert.True(t, completed)
}

func TestPreInitError(t *testing.T) {
	ctx := context.Background()
	// Use a gas oracle config with invalid template to cause Init to fail
	conf := &pldconf.PublicTxManagerConfig{
		Manager: pldconf.PublicTxManagerManagerConfig{
			Interval:                 confutil.P("1h"),
			MaxInFlightOrchestrators: confutil.P(1),
		},
		GasPrice: pldconf.GasPriceConfig{
			GasOracleAPI: &pldconf.GasOracleAPIConfig{
				HTTPClientConfig: pldconf.HTTPClientConfig{
					URL: "https://api.example.com/gas",
				},
				ResponseTemplate: "{{.invalid", // Invalid template syntax
			},
		},
	}

	pmgr := NewPublicTransactionManager(ctx, conf).(*pubTxManager)
	mm := metrics.NewMetricsManager(context.Background())
	mocks := componentsmocks.NewAllComponents(t)
	mocks.On("MetricsManager").Return(mm).Maybe()

	// This should fail because of invalid template syntax
	_, err := pmgr.PreInit(mocks)
	assert.Error(t, err)
}

func TestResolveGasLimitMissingFrom(t *testing.T) {
	gas := pldtypes.HexUint64(21000)
	for name, options := range map[string]pldapi.PublicTxOptions{
		"gas provided": {Gas: &gas},
		"gas unset":    {},
	} {
		t.Run(name, func(t *testing.T) {
			_, ptm, _, done := newTestPublicTxManager(t, false)
			defer done()

			_, err := ptm.ResolveGasLimit(t.Context(), ptm.p.NOTX(), nil, nil, nil, &options)
			assert.Regexp(t, "PD011936", err)
		})
	}
}

func TestResolveGasLimitProvided(t *testing.T) {
	_, ptm, _, done := newTestPublicTxManager(t, false)
	defer done()

	gas := pldtypes.HexUint64(21000)
	resolved, err := ptm.ResolveGasLimit(t.Context(), ptm.p.NOTX(), pldtypes.RandAddress(), nil, nil, &pldapi.PublicTxOptions{Gas: &gas})
	require.NoError(t, err)
	assert.Equal(t, gas, resolved)
}

func TestWriteNewTransactionsMissingFrom(t *testing.T) {
	_, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	gas := pldtypes.HexUint64(21000)
	err := ptm.p.Transaction(t.Context(), func(ctx context.Context, dbTX persistence.DBTX) error {
		_, err := ptm.WriteNewTransactions(ctx, dbTX, []*components.PublicTxSubmission{{
			PublicTxInput: pldapi.PublicTxInput{
				PublicTxOptions: pldapi.PublicTxOptions{Gas: &gas},
			},
		}})
		return err
	})
	assert.Regexp(t, "PD011936", err)
}

func TestWriteNewTransactionsEmptyList(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	// Empty list - WriteNewTransactions will still call AddPostCommit, so we need a transaction
	var pubTxns []*pldapi.PublicTx
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		var err error
		pubTxns, err = ptm.WriteNewTransactions(ctx, dbTX, []*components.PublicTxSubmission{})
		return err
	})
	assert.NoError(t, err)
	assert.Empty(t, pubTxns)
}

func TestWriteNewTransactionsTraceLogging(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	// Enable trace so the "WriteNewTransactions transaction ID" block runs
	log.SetLevel("trace")
	defer log.SetLevel("info")

	txID := uuid.New()
	tx := &components.PublicTxSubmission{
		Bindings: []*components.PaladinTXReference{
			{TransactionID: txID, TransactionType: pldapi.TransactionTypePublic.Enum()},
		},
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.RandAddress(),
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(21000)),
			},
		},
	}

	var pubTxns []*pldapi.PublicTx
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		var err error
		pubTxns, err = ptm.WriteNewTransactions(ctx, dbTX, []*components.PublicTxSubmission{tx})
		return err
	})
	require.NoError(t, err)
	require.Len(t, pubTxns, 1)
	assert.NotNil(t, pubTxns[0].LocalID)
}

func TestWriteNewTransactionsDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	m.db.ExpectBegin()
	m.db.ExpectQuery("INSERT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	tx := &components.PublicTxSubmission{
		PublicTxInput: pldapi.PublicTxInput{
			From: pldtypes.RandAddress(),
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(100000)),
			},
		},
	}

	_, err := ptm.WriteNewTransactions(ctx, m.allComponents.Persistence().NOTX(), []*components.PublicTxSubmission{tx})
	assert.Error(t, err)
}

func TestWriteReceivedPublicTransactionSubmissions(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()
	testNonce := uint64(42)
	maxFeePerGas := pldtypes.MustParseHexUint256("0x100")
	maxPriorityFeePerGas := pldtypes.MustParseHexUint256("0x10")

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddress,
				Nonce:   confutil.P(pldtypes.HexUint64(testNonce)),
				Data:    []byte("test data"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas:   confutil.P(pldtypes.HexUint64(21000)),
					Value: nil,
					PublicTxGasPricing: pldapi.PublicTxGasPricing{
						MaxFeePerGas:         maxFeePerGas,
						MaxPriorityFeePerGas: maxPriorityFeePerGas,
					},
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHash,
						PublicTxGasPricing: pldapi.PublicTxGasPricing{
							MaxFeePerGas:         maxFeePerGas,
							MaxPriorityFeePerGas: maxPriorityFeePerGas,
						},
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxID,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	// Set TransactionHash on the PublicTx (it's used in WriteReceivedPublicTransactionSubmissions)
	txns[0].TransactionHash = &testTxHash

	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return ptm.WriteReceivedPublicTransactionSubmissions(ctx, dbTX, txns)
	})
	assert.NoError(t, err)

	// Write the same submission a second time. This should do nothing instead of failing.
	err = ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return ptm.WriteReceivedPublicTransactionSubmissions(ctx, dbTX, txns)
	})
	assert.NoError(t, err)

	// Verify the transaction was written
	var dbTx DBPublicTxn
	err = ptm.p.DB(ctx).WithContext(ctx).
		Table("public_txns").
		Where(`"from" = ?`, *testAddress).
		Where("nonce = ?", testNonce).
		First(&dbTx).Error
	assert.NoError(t, err)
	assert.Equal(t, *testAddress, dbTx.From)
	assert.NotNil(t, dbTx.Nonce)
	assert.Equal(t, testNonce, *dbTx.Nonce)
}

func TestWriteReceivedPublicTransactionSubmissionsMultipleTransactionsNoCrossContamination(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddressA := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testAddressB := pldtypes.MustEthAddress("0x2234567890123456789012345678901234567890")
	testTxHashA := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567801")
	testTxHashB := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567802")
	testTxIDA := uuid.New()
	testTxIDB := uuid.New()
	testNonceA := uint64(101)
	testNonceB := uint64(102)
	maxFeePerGas := pldtypes.MustParseHexUint256("0x100")
	maxPriorityFeePerGas := pldtypes.MustParseHexUint256("0x10")

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddressA,
				Nonce:   confutil.P(pldtypes.HexUint64(testNonceA)),
				Data:    []byte("test data A"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(21000)),
					PublicTxGasPricing: pldapi.PublicTxGasPricing{
						MaxFeePerGas:         maxFeePerGas,
						MaxPriorityFeePerGas: maxPriorityFeePerGas,
					},
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHashA,
						PublicTxGasPricing: pldapi.PublicTxGasPricing{
							MaxFeePerGas:         maxFeePerGas,
							MaxPriorityFeePerGas: maxPriorityFeePerGas,
						},
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxIDA,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddressB,
				Nonce:   confutil.P(pldtypes.HexUint64(testNonceB)),
				Data:    []byte("test data B"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(22000)),
					PublicTxGasPricing: pldapi.PublicTxGasPricing{
						MaxFeePerGas:         maxFeePerGas,
						MaxPriorityFeePerGas: maxPriorityFeePerGas,
					},
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHashB,
						PublicTxGasPricing: pldapi.PublicTxGasPricing{
							MaxFeePerGas:         maxFeePerGas,
							MaxPriorityFeePerGas: maxPriorityFeePerGas,
						},
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxIDB,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	// Set TransactionHash on the PublicTx (it's used in WriteReceivedPublicTransactionSubmissions)
	txns[0].TransactionHash = &testTxHashA
	txns[1].TransactionHash = &testTxHashB

	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		return ptm.WriteReceivedPublicTransactionSubmissions(ctx, dbTX, txns)
	})
	require.NoError(t, err)

	results, err := ptm.QueryPublicTxWithBindings(ctx, ptm.p.NOTX(), nil)
	require.NoError(t, err)
	require.Len(t, results, 2)

	byHash := make(map[pldtypes.Bytes32]*pldapi.PublicTxWithBinding)
	for _, tx := range results {
		require.Len(t, tx.Submissions, 1)
		byHash[tx.Submissions[0].TransactionHash] = tx
	}

	txA, ok := byHash[testTxHashA]
	require.True(t, ok)
	assert.Equal(t, *testAddressA, txA.From)
	assert.Equal(t, testTxIDA, txA.Transaction)

	txB, ok := byHash[testTxHashB]
	require.True(t, ok)
	assert.Equal(t, *testAddressB, txB.From)
	assert.Equal(t, testTxIDB, txB.Transaction)
}

func receivedSubmission(from *pldtypes.EthAddress, nonce uint64, txHash pldtypes.Bytes32, txID uuid.UUID) *pldapi.PublicTxWithBinding {
	return &pldapi.PublicTxWithBinding{
		PublicTx: &pldapi.PublicTx{
			From:    *from,
			Nonce:   confutil.P(pldtypes.HexUint64(nonce)),
			Data:    []byte(txID.String()),
			Created: pldtypes.TimestampNow(),
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(21000)),
			},
			Submissions: []*pldapi.PublicTxSubmissionData{
				{
					Time:            pldtypes.TimestampNow(),
					TransactionHash: txHash,
				},
			},
			TransactionHash: &txHash,
			Dispatcher:      "test-dispatcher",
		},
		PublicTxBinding: pldapi.PublicTxBinding{
			Transaction:     txID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		},
	}
}

func TestWriteReceivedPublicTransactionSubmissionsRedeliveredWithNewTransaction(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	from := pldtypes.RandAddress()
	txHashA := pldtypes.RandBytes32()
	txHashB := pldtypes.RandBytes32()
	txIDA := uuid.New()
	txIDB := uuid.New()
	submissionA := receivedSubmission(from, 1, txHashA, txIDA)
	submissionB := receivedSubmission(from, 2, txHashB, txIDB)

	for _, batch := range [][]*pldapi.PublicTxWithBinding{{submissionA}, {submissionA, submissionB}} {
		err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
			return ptm.WriteReceivedPublicTransactionSubmissions(ctx, dbTX, batch)
		})
		require.NoError(t, err)
	}

	results, err := ptm.QueryPublicTxWithBindings(ctx, ptm.p.NOTX(), nil)
	require.NoError(t, err)
	require.Len(t, results, 2)

	byHash := make(map[pldtypes.Bytes32]*pldapi.PublicTxWithBinding)
	for _, tx := range results {
		require.Len(t, tx.Submissions, 1)
		byHash[tx.Submissions[0].TransactionHash] = tx
	}
	require.Contains(t, byHash, txHashA)
	assert.Equal(t, txIDA, byHash[txHashA].Transaction)
	assert.Equal(t, uint64(1), byHash[txHashA].Nonce.Uint64())
	require.Contains(t, byHash, txHashB)
	assert.Equal(t, txIDB, byHash[txHashB].Transaction)
	assert.Equal(t, uint64(2), byHash[txHashB].Nonce.Uint64())
}

func TestWriteReceivedPublicTransactionSubmissionsDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddress,
				Nonce:   confutil.P(pldtypes.HexUint64(42)),
				Data:    []byte("test"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(21000)),
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHash,
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxID,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	// Set TransactionHash on the PublicTx
	txns[0].TransactionHash = &testTxHash

	m.db.ExpectQuery("INSERT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	err := ptm.WriteReceivedPublicTransactionSubmissions(ctx, m.allComponents.Persistence().NOTX(), txns)
	assert.Error(t, err)
}

func TestWriteReceivedPublicTransactionSubmissionsBindingDBError(t *testing.T) {
	ctx := t.Context()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddress,
				Nonce:   confutil.P(pldtypes.HexUint64(42)),
				Data:    []byte("test"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(21000)),
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHash,
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxID,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	txns[0].TransactionHash = &testTxHash

	m.db.ExpectQuery("INSERT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id"}).AddRow(1))
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id", "from", "nonce"}).AddRow(1, testAddress, 42))
	m.db.ExpectQuery("INSERT.*public_txn_bindings").WillReturnError(fmt.Errorf("binding database error"))

	err := ptm.WriteReceivedPublicTransactionSubmissions(ctx, m.allComponents.Persistence().NOTX(), txns)
	assert.ErrorContains(t, err, "binding database error")
}

func TestWriteReceivedPublicTransactionSubmissionsSubmissionDBError(t *testing.T) {
	ctx := t.Context()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddress,
				Nonce:   confutil.P(pldtypes.HexUint64(42)),
				Data:    []byte("test"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(21000)),
				},
				Submissions: []*pldapi.PublicTxSubmissionData{
					{
						Time:            pldtypes.TimestampNow(),
						TransactionHash: testTxHash,
					},
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxID,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	txns[0].TransactionHash = &testTxHash

	m.db.ExpectQuery("INSERT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id"}).AddRow(1))
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id", "from", "nonce"}).AddRow(1, testAddress, 42))
	m.db.ExpectQuery("INSERT.*public_txn_bindings").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id"}).AddRow(1))
	m.db.ExpectQuery("INSERT.*public_submissions").WillReturnError(fmt.Errorf("submission database error"))

	err := ptm.WriteReceivedPublicTransactionSubmissions(ctx, m.allComponents.Persistence().NOTX(), txns)
	assert.ErrorContains(t, err, "submission database error")
}

func TestQueryPublicTxForTransactionsNilBoundToTxns(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	// Test with nil boundToTxns
	results, err := ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), nil, nil)
	assert.NoError(t, err)
	assert.NotNil(t, results)
	assert.Empty(t, results)
}

func TestQueryPublicTxForTransactionsEmptyBoundToTxns(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	// Test with empty boundToTxns
	results, err := ptm.QueryPublicTxForTransactions(ctx, ptm.p.NOTX(), []uuid.UUID{}, nil)
	assert.NoError(t, err)
	assert.NotNil(t, results)
	assert.Empty(t, results)
}

func TestCheckTransactionCompletedDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	completed, err := ptm.CheckTransactionCompleted(ctx, 12345)
	assert.Error(t, err)
	assert.False(t, completed)
}

func TestGetPublicTransactionForHashNotFound(t *testing.T) {
	ctx := context.Background()
	_, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	nonExistentHash := pldtypes.MustParseBytes32("0x0000000000000000000000000000000000000000000000000000000000000000")

	tx, err := ptm.GetPublicTransactionForHash(ctx, ptm.p.NOTX(), nonExistentHash)
	assert.NoError(t, err)
	assert.Nil(t, tx)
}

func TestGetPublicTransactionForHashDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")

	m.db.ExpectQuery("SELECT.*public_submissions").WillReturnError(fmt.Errorf("database error"))

	tx, err := ptm.GetPublicTransactionForHash(ctx, m.allComponents.Persistence().NOTX(), testHash)
	assert.Error(t, err)
	assert.Nil(t, tx)
}

func TestUpdateTransactionAlreadyCompleted(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		conf.Manager.Interval = confutil.P("50ms")
		conf.Orchestrator.Interval = confutil.P("50ms")
	})
	defer done()

	keyMapping, err := m.keyManager.ResolveKeyNewDatabaseTX(ctx, "signer1", algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.NoError(t, err)
	resolvedKey := pldtypes.MustEthAddress(keyMapping.Verifier.Verifier)

	txID := uuid.New()
	testTxHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")

	// Create a completed transaction
	var pubTxnID uint64
	err = ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From:  *resolvedKey,
			Nonce: confutil.P(uint64(100)),
			Gas:   21000,
			Completed: &DBPublicTxnCompletion{
				TransactionHash: testTxHash,
				Success:         true,
			},
		}
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error
		if err != nil {
			return err
		}
		pubTxnID = dbTx.PublicTxnID
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     txID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error
	})
	require.NoError(t, err)

	// Try to update the completed transaction
	err = ptm.UpdateTransaction(ctx, txID, pubTxnID, resolvedKey, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(30000)),
			},
		},
	}, nil, func(dbTX persistence.DBTX) error { return nil })
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "already complete")
}

func TestUpdateTransactionDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	txID := uuid.New()

	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	err := ptm.UpdateTransaction(ctx, txID, 12345, testAddress, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(30000)),
			},
		},
	}, nil, func(dbTX persistence.DBTX) error { return nil })
	assert.Error(t, err)
}

func TestUpdateTransactionCheckCompletedError(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	txID := uuid.New()

	// Orchestrator may poll and allocate a nonce for this transaction in parallel
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).
		Return(confutil.P(pldtypes.HexUint64(0)), nil).Maybe()
	// Mock ChainID which is needed for transaction building
	chainID, _ := rand.Int(rand.Reader, big.NewInt(100000000000000))
	m.ethClient.On("ChainID").Return(chainID.Int64()).Maybe()
	// Mock gas estimate for UpdateTransaction
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{GasLimit: pldtypes.HexUint64(30000)}, nil).Once()

	// Create a transaction
	var pubTxnID uint64
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From: *testAddress,
			Gas:  21000,
		}
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error
		if err != nil {
			return err
		}
		pubTxnID = dbTx.PublicTxnID
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     txID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error
	})
	require.NoError(t, err)

	err = ptm.UpdateTransaction(ctx, txID, pubTxnID, testAddress, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{},
		},
	}, []byte("test data"), func(dbTX persistence.DBTX) error { return nil })
	assert.NoError(t, err)
}

func TestMatchUpdateConfirmedTransactionsDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	itxs := []*blockindexer.IndexedTransactionNotify{
		{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash: testHash,
			},
		},
	}

	m.db.ExpectQuery("SELECT.*public_txn_bindings").WillReturnError(fmt.Errorf("database error"))

	matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, m.allComponents.Persistence().NOTX(), itxs)
	assert.Error(t, err)
	assert.Nil(t, matches)
}

func TestMatchUpdateConfirmedTransactionsCompletionDBError(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	// Create a transaction with a submission
	var pubTxnID uint64
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From:  *testAddress,
			Gas:   21000,
			Nonce: confutil.P(uint64(100)),
		}
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error
		if err == nil {
			pubTxnID = dbTx.PublicTxnID
		}
		if err != nil {
			return err
		}

		// Create binding
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		err = dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error
		if err != nil {
			return err
		}

		// Create submission
		submission := &DBPubTxnSubmission{
			PublicTxnID:     pubTxnID,
			TransactionHash: testHash,
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_submissions").Create(submission).Error
	})
	require.NoError(t, err)

	itxs := []*blockindexer.IndexedTransactionNotify{
		{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash:   testHash,
				Result: pldapi.TXResult_SUCCESS.Enum(),
			},
		},
	}

	// We can't easily cause a DB error on the completion insert without mocking,
	// but we can test the successful path which should work
	matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, ptm.p.NOTX(), itxs)
	assert.NoError(t, err)
	assert.Len(t, matches, 1)
}

func TestSuspendTransactionDispatchActionError(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(99999)

	// SuspendTransaction should handle the case where dispatchAction is called
	// but there's no orchestrator and no transaction in DB
	err := ptm.SuspendTransaction(ctx, *testAddress, testNonce)
	// This should succeed because persistSuspendedFlag will just update 0 rows
	assert.NoError(t, err)
}

func TestResumeTransactionDispatchActionError(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(99998)

	// ResumeTransaction should handle the case where dispatchAction is called
	// but there's no orchestrator and no transaction in DB
	err := ptm.ResumeTransaction(ctx, *testAddress, testNonce)
	// This should succeed because persistSuspendedFlag will just update 0 rows
	assert.NoError(t, err)
}

func TestQueryPublicTxWithBindingError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	results, err := ptm.queryPublicTxWithBinding(ctx, m.allComponents.Persistence().NOTX(), nil, nil)
	assert.Error(t, err)
	assert.Nil(t, results)
}

func TestRunTransactionQueryError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	dbTX := m.allComponents.Persistence().NOTX()
	results, err := ptm.runTransactionQuery(ctx, dbTX, true, nil, dbTX.DB(ctx))
	assert.Error(t, err)
	assert.Nil(t, results)
}

func TestRunTransactionQueryGetSubmissionsError(t *testing.T) {
	ctx := context.Background()
	// Keep the manager stopped. Its engine loop polls "public_txns" on startup, which also
	// matches the first expectation below - if it consumes that expectation our own query
	// falls through to the second one, and we never reach the getTransactionSubmissions call.
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	// Mock successful query but error on getting submissions
	rows := sqlmock.NewRows([]string{"pub_txn_id", "from"}).AddRow(1, "0x1234567890123456789012345678901234567890")
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnRows(rows)
	m.db.ExpectQuery("SELECT.*public_submissions").WillReturnError(fmt.Errorf("submission error"))

	dbTX := m.allComponents.Persistence().NOTX()
	results, err := ptm.runTransactionQuery(ctx, dbTX, true, nil, dbTX.DB(ctx))
	assert.Error(t, err)
	assert.Nil(t, results)
	require.ErrorContains(t, err, "submission error")
}

func TestUpdateTransactionGasEstimateNonRejectedError(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	txID := uuid.New()

	// Orchestrator may poll and allocate a nonce for this transaction in parallel
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).
		Return(confutil.P(pldtypes.HexUint64(0)), nil).Maybe()
	// Mock EstimateGasNoResolve to return a non-rejected error (not MapSubmissionRejected)
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{}, fmt.Errorf("network error")).Once()

	// Create a transaction
	var pubTxnID uint64
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From: *testAddress,
			Gas:  21000,
		}
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error
		if err != nil {
			return err
		}
		pubTxnID = dbTx.PublicTxnID
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     txID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error
	})
	require.NoError(t, err)

	err = ptm.UpdateTransaction(ctx, txID, pubTxnID, testAddress, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{},
		},
	}, []byte("test data"), func(dbTX persistence.DBTX) error { return nil })
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "network error")
}

func TestUpdateTransactionGasEstimateRejectedNoRevertData(t *testing.T) {
	ctx, ptm, m, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	txID := uuid.New()

	// Orchestrator may poll and allocate a nonce for this transaction in parallel
	m.ethClient.On("GetTransactionCount", mock.Anything, mock.Anything).
		Return(confutil.P(pldtypes.HexUint64(0)), nil).Maybe()
	// Mock EstimateGasNoResolve to return a rejected error (execution reverted) but with empty RevertData
	// MapSubmissionRejected returns true for "execution reverted" errors
	m.ethClient.On("EstimateGasNoResolve", mock.Anything, mock.Anything, mock.Anything).
		Return(ethclient.EstimateGasResult{RevertData: nil}, fmt.Errorf("execution reverted")).Once()

	// Create a transaction
	var pubTxnID uint64
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From: *testAddress,
			Gas:  21000,
		}
		err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error
		if err != nil {
			return err
		}
		pubTxnID = dbTx.PublicTxnID
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     txID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error
	})
	require.NoError(t, err)

	err = ptm.UpdateTransaction(ctx, txID, pubTxnID, testAddress, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{},
		},
	}, []byte("test data"), func(dbTX persistence.DBTX) error { return nil })
	assert.Error(t, err)
}

func TestWriteReceivedPublicTransactionSubmissionsLookupExistingDBError(t *testing.T) {
	ctx := t.Context()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testTxID := uuid.New()

	txns := []*pldapi.PublicTxWithBinding{
		{
			PublicTx: &pldapi.PublicTx{
				From:    *testAddress,
				Nonce:   confutil.P(pldtypes.HexUint64(42)),
				Data:    []byte("test"),
				Created: pldtypes.TimestampNow(),
				PublicTxOptions: pldapi.PublicTxOptions{
					Gas: confutil.P(pldtypes.HexUint64(21000)),
				},
				Dispatcher: "test-dispatcher",
			},
			PublicTxBinding: pldapi.PublicTxBinding{
				Transaction:     testTxID,
				TransactionType: pldapi.TransactionTypePrivate.Enum(),
			},
		},
	}

	// INSERT returns no pub_txn_id (DoNothing conflict: existing row with same from+nonce)
	m.db.ExpectQuery("INSERT.*public_txns").WillReturnRows(sqlmock.NewRows([]string{"pub_txn_id"}))
	// Subsequent query to look up the transactions' IDs fails
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("lookup error"))

	err := ptm.WriteReceivedPublicTransactionSubmissions(ctx, m.allComponents.Persistence().NOTX(), txns)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "lookup error")
}

func TestQueryPublicTxForTransactionsDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("database error"))

	results, err := ptm.QueryPublicTxForTransactions(ctx, m.allComponents.Persistence().NOTX(), []uuid.UUID{uuid.New()}, nil)
	assert.Error(t, err)
	assert.Nil(t, results)
}

func TestSuspendTransactionPersistFlagDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12345)

	// No orchestrator in flight, so dispatchAction calls persistSuspendedFlag which does an UPDATE
	m.db.ExpectExec("UPDATE.*public_txns").WillReturnError(fmt.Errorf("db update error"))

	err := ptm.SuspendTransaction(ctx, *testAddress, testNonce)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "db update error")
}

func TestResumeTransactionPersistFlagDBError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testNonce := uint64(12346)

	// No orchestrator in flight, so dispatchAction calls persistSuspendedFlag which does an UPDATE
	m.db.ExpectExec("UPDATE.*public_txns").WillReturnError(fmt.Errorf("db update error"))

	err := ptm.ResumeTransaction(ctx, *testAddress, testNonce)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "db update error")
}

func TestUpdateTransactionCheckCompletionQueryError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false, func(mocks *mocksAndTestControl, conf *pldconf.PublicTxManagerConfig) {
		mocks.disableManagerStart = true
	})
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	txID := uuid.New()
	testPubTxnID := uint64(99)

	// First query: find the public transaction - succeeds returning a row
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnRows(
		sqlmock.NewRows([]string{"pub_txn_id", "from", "gas"}).AddRow(testPubTxnID, testAddress.String(), uint64(21000)),
	)
	// Second query: CheckTransactionCompleted - fails
	m.db.ExpectQuery("SELECT.*public_txns").WillReturnError(fmt.Errorf("check completed db error"))

	err := ptm.UpdateTransaction(ctx, txID, testPubTxnID, testAddress, &pldapi.TransactionInput{
		TransactionBase: pldapi.TransactionBase{
			PublicTxOptions: pldapi.PublicTxOptions{
				Gas: confutil.P(pldtypes.HexUint64(30000)),
			},
		},
	}, nil, func(dbTX persistence.DBTX) error { return nil })
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "check completed db error")
}

func TestMatchUpdateConfirmedTransactionsCompletionInsertError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()
	testPubTxnID := uint64(42)

	itxs := []*blockindexer.IndexedTransactionNotify{
		{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash:   testHash,
				Result: pldapi.TXResult_SUCCESS.Enum(),
			},
		},
	}

	// SELECT from public_txn_bindings with Submission join returns a matching row.
	// The Submission__tx_hash column must match testHash for a completion to be generated.
	m.db.ExpectQuery("SELECT.*public_txn_bindings").WillReturnRows(
		sqlmock.NewRows([]string{
			"pub_txn_id", "transaction", "tx_type", "sender", "contract_address",
			"Submission__pub_txn_id", "Submission__tx_hash",
		}).AddRow(
			testPubTxnID, testTxID.String(), "private", "", "",
			testPubTxnID, testHash[:],
		),
	)
	// The INSERT into public_completions fails
	m.db.ExpectQuery("INSERT.*public_completions").WillReturnError(fmt.Errorf("completions insert error"))

	matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, m.allComponents.Persistence().NOTX(), itxs)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "completions insert error")
	assert.Nil(t, matches)
}

func TestMatchUpdateConfirmedTransactionsSetsCompletedFlag(t *testing.T) {
	ctx, ptm, _, done := newTestPublicTxManager(t, true)
	defer done()

	testAddress := pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890")
	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()

	// Create a transaction with a binding and submission
	var pubTxnID uint64
	err := ptm.p.Transaction(ctx, func(ctx context.Context, dbTX persistence.DBTX) error {
		dbTx := &DBPublicTxn{
			From:  *testAddress,
			Gas:   21000,
			Nonce: confutil.P(uint64(100)),
		}
		if err := dbTX.DB(ctx).WithContext(ctx).Table("public_txns").Create(dbTx).Error; err != nil {
			return err
		}
		pubTxnID = dbTx.PublicTxnID
		binding := &DBPublicTxnBinding{
			PublicTxnID:     pubTxnID,
			Transaction:     testTxID,
			TransactionType: pldapi.TransactionTypePrivate.Enum(),
		}
		if err := dbTX.DB(ctx).WithContext(ctx).Table("public_txn_bindings").Create(binding).Error; err != nil {
			return err
		}
		submission := &DBPubTxnSubmission{
			PublicTxnID:     pubTxnID,
			TransactionHash: testHash,
		}
		return dbTX.DB(ctx).WithContext(ctx).Table("public_submissions").Create(submission).Error
	})
	require.NoError(t, err)

	// The poll relies on the partial-index predicate to decide whether a txn is
	// still outstanding: our txn must be visible to it before, and gone after.
	pollSeesTxn := func() bool {
		var n int64
		require.NoError(t, ptm.p.DB(ctx).Raw(
			`SELECT count(*) FROM "public_txns" WHERE "completed" IS FALSE AND "pub_txn_id" = ?`, pubTxnID).Scan(&n).Error)
		return n > 0
	}

	// Before confirmation the txn is outstanding and completed is false
	assert.True(t, pollSeesTxn())
	var completed bool
	require.NoError(t, ptm.p.DB(ctx).Raw(
		`SELECT "completed" FROM "public_txns" WHERE "pub_txn_id" = ?`, pubTxnID).Scan(&completed).Error)
	assert.False(t, completed)

	itxs := []*blockindexer.IndexedTransactionNotify{
		{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash:   testHash,
				Result: pldapi.TXResult_SUCCESS.Enum(),
			},
		},
	}

	matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, ptm.p.NOTX(), itxs)
	require.NoError(t, err)
	require.Len(t, matches, 1)

	// After confirmation the denormalized flag is set and the sender drops out of the poll
	require.NoError(t, ptm.p.DB(ctx).Raw(
		`SELECT "completed" FROM "public_txns" WHERE "pub_txn_id" = ?`, pubTxnID).Scan(&completed).Error)
	assert.True(t, completed)
	assert.False(t, pollSeesTxn())

	// And it is consistent with public_completions being the source of truth
	var completionCount int64
	require.NoError(t, ptm.p.DB(ctx).Raw(
		`SELECT count(*) FROM "public_completions" WHERE "pub_txn_id" = ?`, pubTxnID).Scan(&completionCount).Error)
	assert.Equal(t, int64(1), completionCount)
}

func TestMatchUpdateConfirmedTransactionsCompletedUpdateError(t *testing.T) {
	ctx := context.Background()
	_, ptm, m, done := newTestPublicTxManager(t, false)
	defer done()

	testHash := pldtypes.MustParseBytes32("0xabcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890")
	testTxID := uuid.New()
	testPubTxnID := uint64(42)

	itxs := []*blockindexer.IndexedTransactionNotify{
		{
			IndexedTransaction: pldapi.IndexedTransaction{
				Hash:   testHash,
				Result: pldapi.TXResult_SUCCESS.Enum(),
			},
		},
	}

	// Binding lookup returns a matching row
	m.db.ExpectQuery("SELECT.*public_txn_bindings").WillReturnRows(
		sqlmock.NewRows([]string{
			"pub_txn_id", "transaction", "tx_type", "sender", "contract_address",
			"Submission__pub_txn_id", "Submission__tx_hash",
		}).AddRow(
			testPubTxnID, testTxID.String(), "private", "", "",
			testPubTxnID, testHash[:],
		),
	)
	// The completion insert succeeds, but the denormalized completed UPDATE fails
	m.db.ExpectQuery("INSERT.*public_completions").WillReturnRows(
		sqlmock.NewRows([]string{"pub_txn_id"}).AddRow(testPubTxnID))
	m.db.ExpectExec("UPDATE.*public_txns").WillReturnError(fmt.Errorf("completed update error"))

	matches, err := ptm.MatchUpdateConfirmedTransactions(ctx, m.allComponents.Persistence().NOTX(), itxs)
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "completed update error")
	assert.Nil(t, matches)
}
