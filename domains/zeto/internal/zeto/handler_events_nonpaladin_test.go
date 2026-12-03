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
	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	zetosmt "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/smt"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/domain"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/smt"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	nonPaladinTestOutput       = "7980718117603030807695495350922077879582656644717071592146865497574198464253"
	nonPaladinTestLockedOutput = "200"
	zeroTxID                   = "0x0000000000000000000000000000000000000000000000000000000000000000"
)

func newNonPaladinTestTree(t *testing.T, callbacks *domain.MockDomainCallbacks, name string) (*common.MerkleTreeSpec, smt.StatesStorage) {
	storage := smt.NewStatesStorage(callbacks, name, "context1", "merkle_tree_root", "merkle_tree_node", signercommon.GetHasher(), false)
	tree, err := zetosmt.NewSmt(t.Context(), storage, zetosmt.SMT_HEIGHT_UTXO)
	require.NoError(t, err)
	return &common.MerkleTreeSpec{MerkleTreeSpec: smt.MerkleTreeSpec{Tree: tree, Storage: storage}}, storage
}

// The pools are public contracts: anyone can call them without going through Paladin (deposit is open to any
// account), so events arrive whose `data` is not the Paladin envelope. The contract has inserted their outputs into
// its merkle tree, so the local tree must take them too, or its root never matches an on-chain root again and every
// later nullifier proof for the pool fails. Nothing else can be recorded for them: there is no Paladin transaction.
func TestNonPaladinEventsStillUpdateMerkleTree(t *testing.T) {
	type handlerFn func(z *Zeto, ctx context.Context, tree, lockedTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error

	// envelope prefix followed by bytes that do not ABI-decode
	corruptEnvelope := types.ZetoTransactionDataID_V0.String() + "ffff"

	for _, tc := range []struct {
		name          string
		event         map[string]any
		handler       handlerFn
		updatesLocked bool
	}{
		{
			name:  "UTXOMint",
			event: map[string]any{"outputs": []string{nonPaladinTestOutput}},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleMintEvent(ctx, tree, ev, "Zeto_AnonNullifier", res)
			},
		},
		{
			name:  "UTXOTransfer",
			event: map[string]any{"inputs": []string{"100"}, "outputs": []string{nonPaladinTestOutput}},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleTransferEvent(ctx, tree, ev, "Zeto_AnonNullifier", res)
			},
		},
		{
			name:  "UTXOTransferWithEncryptedValues",
			event: map[string]any{"inputs": []string{"100"}, "outputs": []string{nonPaladinTestOutput}},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleTransferWithEncryptionEvent(ctx, tree, ev, "Zeto_AnonNullifier", res)
			},
		},
		{
			name:  "UTXOWithdraw",
			event: map[string]any{"amount": "1", "inputs": []string{"100"}, "output": nonPaladinTestOutput},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleWithdrawEvent(ctx, tree, ev, "Zeto_AnonNullifier", res)
			},
		},
		{
			name:  "UTXOsLocked",
			event: map[string]any{"inputs": []string{"100"}, "outputs": []string{nonPaladinTestOutput}, "lockedOutputs": []string{nonPaladinTestLockedOutput}},
			handler: func(z *Zeto, ctx context.Context, tree, lockedTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleLockedEvent(ctx, tree, lockedTree, ev, "Zeto_AnonNullifier", res)
			},
			updatesLocked: true,
		},
		{
			name: "ZetoLockCreated",
			event: map[string]any{
				"txId":          "0xaabb000000000000000000000000000000000000000000000000000000000001",
				"lockId":        "0xccdd000000000000000000000000000000000000000000000000000000000002",
				"inputs":        []string{"100"},
				"outputs":       []string{nonPaladinTestOutput},
				"lockedOutputs": []string{nonPaladinTestLockedOutput},
			},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleZetoLockCreatedEvent(ctx, "ctx", tree, ev, "Zeto_AnonNullifier", res)
			},
		},
		{
			// neither the Paladin envelope nor an event txId: nothing to attribute states to
			name: "ZetoLockSpent",
			event: map[string]any{
				"txId":          zeroTxID,
				"lockId":        "0xccdd000000000000000000000000000000000000000000000000000000000002",
				"lockedInputs":  []string{nonPaladinTestLockedOutput},
				"lockedOutputs": []string{},
				"outputs":       []string{nonPaladinTestOutput},
			},
			handler: func(z *Zeto, ctx context.Context, tree, _ *common.MerkleTreeSpec, ev *prototk.OnChainEvent, res *prototk.HandleEventBatchResponse) error {
				return z.handleZetoLockSpentLikeEvent(ctx, tree, ev, "Zeto_AnonNullifier", res, "ZetoLockSpent")
			},
		},
	} {
		for dataName, data := range map[string]string{
			"empty data":       "0x",
			"foreign data":     "0x0001ffff",
			"corrupt envelope": corruptEnvelope,
		} {
			t.Run(tc.name+"/"+dataName, func(t *testing.T) {
				ctx := t.Context()
				z, callbacks := newTestZeto()
				tree, storage := newNonPaladinTestTree(t, callbacks, "unlocked")
				lockedTree, lockedStorage := newNonPaladinTestTree(t, callbacks, "locked")

				event := map[string]any{"data": data}
				for k, v := range tc.event {
					event[k] = v
				}
				eventJSON, err := json.Marshal(event)
				require.NoError(t, err)
				ev := &prototk.OnChainEvent{DataJson: string(eventJSON)}

				res := &prototk.HandleEventBatchResponse{}
				require.NoError(t, tc.handler(z, ctx, tree, lockedTree, ev, res))

				// no Paladin transaction, so nothing to complete, spend or confirm
				assert.Empty(t, res.TransactionsComplete)
				assert.Empty(t, res.SpentStates)
				assert.Empty(t, res.ConfirmedStates)
				assert.Empty(t, res.InfoStates)

				// but the output is in the tree: a new root and a new leaf, attributed to the zero transaction ID
				newStates, err := storage.GetNewStates(ctx)
				require.NoError(t, err)
				require.Len(t, newStates, 2)
				assert.Equal(t, "merkle_tree_root", newStates[0].SchemaId)
				assert.Equal(t, "merkle_tree_node", newStates[1].SchemaId)
				for _, s := range newStates {
					assert.Equal(t, zeroTxID, s.TransactionId)
				}

				lockedNewStates, err := lockedStorage.GetNewStates(ctx)
				require.NoError(t, err)
				if tc.updatesLocked {
					assert.Len(t, lockedNewStates, 2)
				} else {
					assert.Empty(t, lockedNewStates)
				}
			})
		}
	}
}

// A non-Paladin transaction and a Paladin one must leave the local tree with the same root as a tree that saw both
// outputs through Paladin, which is what the contract's tree holds.
func TestNonPaladinEventKeepsMerkleRootInSync(t *testing.T) {
	ctx := t.Context()
	z, callbacks := newTestZeto()
	const secondOutput = "12345678901234567890"

	encodedData, err := common.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)

	mint := func(tree *common.MerkleTreeSpec, data any, output string) {
		eventJSON, err := json.Marshal(map[string]any{"data": data, "outputs": []string{output}})
		require.NoError(t, err)
		res := &prototk.HandleEventBatchResponse{}
		require.NoError(t, z.handleMintEvent(ctx, tree, &prototk.OnChainEvent{DataJson: string(eventJSON)}, "Zeto_AnonNullifier", res))
	}

	expected, _ := newNonPaladinTestTree(t, callbacks, "expected")
	mint(expected, encodedData, nonPaladinTestOutput)
	mint(expected, encodedData, secondOutput)

	actual, _ := newNonPaladinTestTree(t, callbacks, "actual")
	mint(actual, "0x", nonPaladinTestOutput) // direct on-chain call, such as a public deposit
	mint(actual, encodedData, secondOutput)

	assert.Equal(t, expected.Tree.Root().Hex(), actual.Tree.Root().Hex())
}
