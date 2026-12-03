// Copyright contributors to Paladin, an LFDT project
//
// SPDX-License-Identifier: Apache-2.0
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package zeto

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/domain"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleEventBatch_V1TransferEvent(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	require.NotEmpty(t, zetoEventSignature(zetoEventTransfer))

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-v1-transfer",
	}
	testCallbacks.MockFindAvailableStates = func(ctx context.Context, req *prototk.FindAvailableStatesRequest) (*prototk.FindAvailableStatesResponse, error) {
		return &prototk.FindAvailableStatesResponse{}, nil
	}

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)

	data, err := json.Marshal(map[string]any{
		"data":    encodedData,
		"inputs":  []string{"100"},
		"outputs": []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"proof":   "0x",
	})
	require.NoError(t, err)
	req.Events = []*prototk.OnChainEvent{{
		DataJson: string(data), SoliditySignature: zetoEventSignature(zetoEventTransfer),
	}}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.NotEmpty(t, res.SpentStates)
	assert.NotEmpty(t, res.ConfirmedStates)
}

func TestHandleEventBatch_KycIdentityAppendsNewStates(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	require.NotEmpty(t, zetoEventSignature(zetoEventIdentityRegistered))

	rootJSON, _ := json.Marshal(map[string]string{
		"rootIndex": "0x1234567890123456789012345678901234567890123456789012345678901234",
	})
	kycCalls := 0
	testCallbacks.MockFindAvailableStates = func(ctx context.Context, req *prototk.FindAvailableStatesRequest) (*prototk.FindAvailableStatesResponse, error) {
		if kycCalls == 0 {
			kycCalls++
			return &prototk.FindAvailableStatesResponse{
				States: []*prototk.StoredState{{DataJson: string(rootJSON)}},
			}, nil
		}
		return &prototk.FindAvailableStatesResponse{}, nil
	}

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	identityData, err := json.Marshal(map[string]any{
		"data":      encodedData,
		"publicKey": []string{"7980718117603030807695495350922077879582656644717071592146865497574198464252", "7980718117603030807695495350922077879582656644717071592146865497574198464251"},
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier_kyc_transfer",
				"tokenName": "Zeto_AnonNullifierKyc",
			}).Pretty(),
		},
		StateQueryContext: "ctx-kyc-batch",
		Events: []*prototk.OnChainEvent{{
			DataJson:          string(identityData),
			SoliditySignature: zetoEventSignature(zetoEventIdentityRegistered),
		}},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.NotEmpty(t, res.NewStates)
}

func batchNullifierKycMerkleMock() func(context.Context, *prototk.FindAvailableStatesRequest) (*prototk.FindAvailableStatesResponse, error) {
	data0, _ := json.Marshal(map[string]string{"rootIndex": "0x1234567890123456789012345678901234567890123456789012345678901234"})
	data1, _ := json.Marshal(map[string]string{
		"index": "0x5f5d5e50a650a20986d496e6645ea31770758d924796f0dfc5ac2ad234b03e30",
		"refKey": "0x789c99b9a2196addb3ac11567135877e8b86bc9b5f7725808a79757fd36b2a2a", "type": "0x02",
		"leftChild": "0x0000000000000000000000000000000000000000000000000000000000000000",
		"rightChild": "0x0000000000000000000000000000000000000000000000000000000000000000",
	})
	data2, _ := json.Marshal(map[string]string{
		"index": "0x8bdc1e9686bc722ac480c60b35090ec521a2d72102b9bbb3043982a138d27514",
		"refKey": "0xb2479166472a0635433159a876d6d8f9b904aa0b9249cd1b596750205a2e2c01", "type": "0x02",
		"leftChild": "0x0000000000000000000000000000000000000000000000000000000000000000",
		"rightChild": "0x0000000000000000000000000000000000000000000000000000000000000000",
	})
	kycCount := 0
	return func(ctx context.Context, req *prototk.FindAvailableStatesRequest) (*prototk.FindAvailableStatesResponse, error) {
		switch kycCount {
		case 0, 5, 10, 15:
			kycCount++
			return &prototk.FindAvailableStatesResponse{States: []*prototk.StoredState{{DataJson: string(data0)}}}, nil
		case 1, 3, 6, 8, 11, 13, 16, 18:
			kycCount++
			return &prototk.FindAvailableStatesResponse{States: []*prototk.StoredState{{DataJson: string(data1)}}}, nil
		case 2, 4, 7, 9, 12, 14, 17, 19:
			kycCount++
			return &prototk.FindAvailableStatesResponse{States: []*prototk.StoredState{{DataJson: string(data2)}}}, nil
		}
		kycCount++
		return &prototk.FindAvailableStatesResponse{}, nil
	}
}

func TestHandleEventBatch_KycTokenMintAndIdentity(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	testCallbacks.MockFindAvailableStates = batchNullifierKycMerkleMock()

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)

	mintData, err := json.Marshal(map[string]any{
		"data":      encodedData,
		"outputs":   []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"submitter": "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	require.NoError(t, err)
	identityData, err := json.Marshal(map[string]any{
		"data":      encodedData,
		"publicKey": []string{"7980718117603030807695495350922077879582656644717071592146865497574198464252", "7980718117603030807695495350922077879582656644717071592146865497574198464251"},
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier_kyc_transfer",
				"tokenName": "Zeto_AnonNullifierKyc",
			}).Pretty(),
		},
		StateQueryContext: "ctx-kyc-mint-identity",
		Events: []*prototk.OnChainEvent{
			{DataJson: string(mintData), SoliditySignature: zetoEventSignature(zetoEventMint)},
			{DataJson: string(identityData), SoliditySignature: zetoEventSignature(zetoEventIdentityRegistered)},
		},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 1)
	assert.NotEmpty(t, res.NewStates)
}

// batchMockNoLockInfoQuery serves the Merkle tree queries, and fails the test if the lock-info state is queried: the
// lock-info spend must be recorded from the event's lock ID alone.
func batchMockNoLockInfoQuery(t *testing.T, z *Zeto, testCallbacks *domain.MockDomainCallbacks) {
	z.lockInfoSchema = &prototk.StateSchema{Id: "lock_info"}
	merkleMock := batchNullifierKycMerkleMock()
	testCallbacks.MockFindAvailableStates = func(ctx context.Context, req *prototk.FindAvailableStatesRequest) (*prototk.FindAvailableStatesResponse, error) {
		if req.SchemaId == "lock_info" {
			t.Fatalf("unexpected lock-info state query")
		}
		return merkleMock(ctx, req)
	}
}

func stateIDs(updates []*prototk.StateUpdate) []string {
	ids := make([]string, len(updates))
	for i, u := range updates {
		ids[i] = u.Id
	}
	return ids
}

func TestHandleEventBatch_LockSpentConfirmsPinnedOutputs(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	batchMockNoLockInfoQuery(t, z, testCallbacks)

	lockID := pldtypes.MustParseBytes32("0xccdd000000000000000000000000000000000000000000000000000000000002")

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	lockSpent, err := json.Marshal(map[string]any{
		"txId":          "0xaabb000000000000000000000000000000000000000000000000000000000001",
		"lockId":        lockID.HexString0xPrefix(),
		"spender":       "0x74e71b05854ee819cb9397be01c82570a178d019",
		"lockedInputs":  []string{"300"},
		"lockedOutputs": []string{},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"proof":         "0x",
		"data":          encodedData,
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-lock-spent-confirm",
		Events: []*prototk.OnChainEvent{{
			DataJson: string(lockSpent), SoliditySignature: zetoEventSignature(zetoEventLockSpent),
		}},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 1)
	assert.NotEmpty(t, res.ConfirmedStates)
	assert.Contains(t, stateIDs(res.SpentStates), lockID.String(), "the lock-info state is spent")
}

func TestHandleEventBatch_LockCancelledSpendsLockInfo(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	batchMockNoLockInfoQuery(t, z, testCallbacks)

	lockID := pldtypes.MustParseBytes32("0xeeff000000000000000000000000000000000000000000000000000000000003")

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x40e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	lockCancelled, err := json.Marshal(map[string]any{
		"txId":          "0xbbcc000000000000000000000000000000000000000000000000000000000002",
		"lockId":        lockID.HexString0xPrefix(),
		"spender":       "0x74e71b05854ee819cb9397be01c82570a178d019",
		"lockedInputs":  []string{"300"},
		"lockedOutputs": []string{},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"proof":         "0x",
		"data":          encodedData,
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-lock-cancelled",
		Events: []*prototk.OnChainEvent{{
			DataJson: string(lockCancelled), SoliditySignature: zetoEventSignature(zetoEventLockCancelled),
		}},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 1)
	assert.Contains(t, stateIDs(res.SpentStates), lockID.String(), "the lock-info state is spent")
}

// A lock created and spent in the same event batch: core writes the batch's confirm records only after
// HandleEventBatch returns, so the lock-info state is not yet available to a query here. The spend must still be
// recorded, from the event's lock ID, alongside the confirm from ZetoLockCreated.
func TestHandleEventBatch_LockCreatedAndSpentInSameBatch(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	batchMockNoLockInfoQuery(t, z, testCallbacks)

	lockID := pldtypes.MustParseBytes32("0xaa11000000000000000000000000000000000000000000000000000000000004")
	createData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x50e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	spendData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x60e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	lockCreated, err := json.Marshal(map[string]any{
		"txId":          "0xccdd000000000000000000000000000000000000000000000000000000000005",
		"lockId":        lockID.HexString0xPrefix(),
		"owner":         "0x74e71b05854ee819cb9397be01c82570a178d019",
		"inputs":        []string{"100"},
		"outputs":       []string{},
		"lockedOutputs": []string{"200"},
		"proof":         "0x",
		"data":          createData,
	})
	require.NoError(t, err)
	lockSpent, err := json.Marshal(map[string]any{
		"txId":          "0xccdd000000000000000000000000000000000000000000000000000000000006",
		"lockId":        lockID.HexString0xPrefix(),
		"spender":       "0x74e71b05854ee819cb9397be01c82570a178d019",
		"lockedInputs":  []string{"200"},
		"lockedOutputs": []string{},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"proof":         "0x",
		"data":          spendData,
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-lock-same-batch",
		Events: []*prototk.OnChainEvent{
			{DataJson: string(lockCreated), SoliditySignature: zetoEventSignature(zetoEventLockCreated)},
			{DataJson: string(lockSpent), SoliditySignature: zetoEventSignature(zetoEventLockSpent)},
		},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 2)

	createTxID := "0x50e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000"
	spendTxID := "0x60e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000"
	assert.Contains(t, res.ConfirmedStates, &prototk.StateUpdate{Id: lockID.String(), TransactionId: createTxID},
		"the lock-info state is confirmed by the createLock transaction")
	assert.Contains(t, res.SpentStates, &prototk.StateUpdate{Id: lockID.String(), TransactionId: spendTxID},
		"and spent by the spendLock transaction in the same batch")
}

func TestHandleEventBatch_LockEventUpdatesBothSMTs(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	testCallbacks.MockFindAvailableStates = batchNullifierKycMerkleMock()

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	lockData, err := json.Marshal(map[string]any{
		"data":          encodedData,
		"inputs":        []string{"100"},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"lockedOutputs": []string{"7980718117603030807695495350922077879582656644717071592146865497574198464254"},
		"submitter":     "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-lock-dual-smt",
		Events: []*prototk.OnChainEvent{{
			DataJson: string(lockData), SoliditySignature: zetoEventSignature(zetoEventLocked),
		}},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 1)
	assert.NotEmpty(t, res.NewStates)
}

func TestHandleEventBatch_WithdrawUpdatesSMT(t *testing.T) {
	ctx := context.Background()
	z, testCallbacks := newTestZeto()
	testCallbacks.MockFindAvailableStates = batchNullifierKycMerkleMock()

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)
	withdrawData, err := json.Marshal(map[string]any{
		"data":      encodedData,
		"inputs":    []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"output":    "7980718117603030807695495350922077879582656644717071592146865497574198464253",
		"submitter": "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	require.NoError(t, err)

	req := &prototk.HandleEventBatchRequest{
		ContractInfo: &prototk.ContractInfo{
			ContractAddress: "0x1234567890123456789012345678901234567890",
			ContractConfigJson: pldtypes.JSONString(map[string]interface{}{
				"circuitId": "anon_nullifier",
				"tokenName": "Zeto_AnonNullifier",
			}).Pretty(),
		},
		StateQueryContext: "ctx-withdraw-batch",
		Events: []*prototk.OnChainEvent{{
			DataJson: string(withdrawData), SoliditySignature: zetoEventSignature(zetoEventWithdraw),
		}},
	}
	res, err := z.HandleEventBatch(ctx, req)
	require.NoError(t, err)
	assert.Len(t, res.TransactionsComplete, 1)
	assert.NotEmpty(t, res.NewStates)
}
