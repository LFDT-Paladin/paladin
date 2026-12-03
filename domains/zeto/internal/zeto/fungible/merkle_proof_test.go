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

package fungible

import (
	"context"
	"testing"

	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSmtProofForInputs_UnlockedAndLockedTrees(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	rootSchema := &prototk.StateSchema{Id: "merkle_tree_root"}
	nodeSchema := &prototk.StateSchema{Id: "merkle_tree_node"}
	coin, err := makeCoin(merkleUTXOCoinJSON)
	require.NoError(t, err)
	cb := newMerkleNullifierCallbacks("coin", merkleUTXOCoinOwnerBJJ)

	mtc := merkleTreeContext{callbacks: cb, merkleTreeRootSchema: rootSchema, merkleTreeNodeSchema: nodeSchema,
		stateQueryContext: "testContext", tokenName: "Zeto_AnonNullifier", contractAddress: contractAddress}

	unlocked, err := mtc.smtProofForInputs(ctx, signercommon.GetHasher(), []*types.ZetoCoin{coin}, false, 2)
	require.NoError(t, err)
	assert.NotNil(t, unlocked)

	locked, err := mtc.smtProofForInputs(ctx, signercommon.GetHasher(), []*types.ZetoCoin{coin}, true, 2)
	require.NoError(t, err)
	assert.NotNil(t, locked)
}

func TestSmtProofForOwners_Success(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	rootSchema := &prototk.StateSchema{Id: "merkle_tree_root"}
	nodeSchema := &prototk.StateSchema{Id: "merkle_tree_node"}
	inputCoin, err := makeCoin(merkleUTXOCoinJSON)
	require.NoError(t, err)
	outputCoin, err := makeCoin(`{"salt":"0x142fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec","owner":"0x8cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025","amount":"0x0f","locked":false}`)
	require.NoError(t, err)
	cb := newMerkleNullifierKycCallbacks("coin")

	mtc := merkleTreeContext{callbacks: cb, merkleTreeRootSchema: rootSchema, merkleTreeNodeSchema: nodeSchema,
		stateQueryContext: "testContext", tokenName: "Zeto_AnonNullifierKyc", contractAddress: contractAddress}

	proof, err := mtc.smtProofForOwners(ctx, inputCoin.Owner.String(), []*types.ZetoCoin{outputCoin}, 2)
	require.NoError(t, err)
	assert.NotNil(t, proof)
}

func TestSmtProofForOutputOwners(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	mtc := merkleTreeContext{callbacks: newMerkleNullifierKycCallbacks("coin"),
		merkleTreeRootSchema: &prototk.StateSchema{Id: "merkle_tree_root"}, merkleTreeNodeSchema: &prototk.StateSchema{Id: "merkle_tree_node"},
		stateQueryContext: "testContext", tokenName: "Zeto_AnonNullifierKyc", contractAddress: contractAddress}
	coin, err := makeCoin(merkleUTXOCoinJSON)
	require.NoError(t, err)

	proof, err := mtc.smtProofForOutputOwners(ctx, []*types.ZetoCoin{coin, coin}, 2)
	require.NoError(t, err)
	assert.Len(t, proof.MerkleProofs, 2)

	badOwnerCoin, err := makeCoin(`{"salt":"0x01","owner":"0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff","amount":"0x0f","locked":false}`)
	require.NoError(t, err)
	_, err = mtc.smtProofForOutputOwners(ctx, []*types.ZetoCoin{badOwnerCoin}, 2)
	assert.ErrorContains(t, err, "PD210037")
}

func TestSmtProofForOwners_InvalidOwners(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	rootSchema := &prototk.StateSchema{Id: "merkle_tree_root"}
	nodeSchema := &prototk.StateSchema{Id: "merkle_tree_node"}
	outputCoin, err := makeCoin(`{"salt":"0x142fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec","owner":"0x8cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025","amount":"0x0f","locked":false}`)
	require.NoError(t, err)
	cb := newMerkleNullifierKycCallbacks("coin")

	mtc := merkleTreeContext{callbacks: cb, merkleTreeRootSchema: rootSchema, merkleTreeNodeSchema: nodeSchema,
		stateQueryContext: "testContext", tokenName: "Zeto_AnonNullifierKyc", contractAddress: contractAddress}

	_, err = mtc.smtProofForOwners(ctx, "not-a-bjj-key", []*types.ZetoCoin{outputCoin}, 2)
	require.Error(t, err)

	badOwnerCoin, err := makeCoin(`{"salt":"0x142fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec","owner":"0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff","amount":"0x0f","locked":false}`)
	require.NoError(t, err)
	_, err = mtc.smtProofForOwners(ctx, merkleUTXOCoinOwnerBJJ, []*types.ZetoCoin{badOwnerCoin}, 2)
	require.Error(t, err)
}

func TestFormatTransferProvingRequest_KycNullifierWithDelegate(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	coin, err := makeCoin(merkleUTXOCoinJSON)
	require.NoError(t, err)
	outputCoin, err := makeCoin(`{"salt":"0x142fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec","owner":"0x8cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025","amount":"0x0f","locked":false}`)
	require.NoError(t, err)
	cb := newMerkleNullifierKycCallbacks("coin")
	circuit := &zetosignerapi.Circuit{UsesNullifiers: true, UsesKyc: true}

	result, err := formatTransferProvingRequest(ctx, &transferProvingRequest{
		merkleTreeContext: merkleTreeContext{
			callbacks:            cb,
			merkleTreeRootSchema: &prototk.StateSchema{Id: "merkle_tree_root"},
			merkleTreeNodeSchema: &prototk.StateSchema{Id: "merkle_tree_node"},
			stateQueryContext:    "testContext",
			tokenName:            "Zeto_AnonNullifierKyc",
			contractAddress:      contractAddress,
		},
		hasher:      signercommon.GetHasher(),
		inputCoins:  []*types.ZetoCoin{coin},
		outputCoins: []*types.ZetoCoin{outputCoin},
		circuit:     circuit,
		delegate:    "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, result)
}

func TestFormatTransferProvingRequest_LockedStatesTreeFlag(t *testing.T) {
	ctx := context.Background()
	contractAddress, err := pldtypes.ParseEthAddress("0x1234567890123456789012345678901234567890")
	require.NoError(t, err)
	coin, err := makeCoin(merkleUTXOCoinJSON)
	require.NoError(t, err)
	cb := newMerkleNullifierCallbacks("coin", merkleUTXOCoinOwnerBJJ)
	circuit := &zetosignerapi.Circuit{UsesNullifiers: true}

	result, err := formatTransferProvingRequest(ctx, &transferProvingRequest{
		merkleTreeContext: merkleTreeContext{
			callbacks:            cb,
			merkleTreeRootSchema: &prototk.StateSchema{Id: "merkle_tree_root"},
			merkleTreeNodeSchema: &prototk.StateSchema{Id: "merkle_tree_node"},
			stateQueryContext:    "testContext",
			tokenName:            "Zeto_AnonNullifier",
			contractAddress:      contractAddress,
		},
		hasher:                  signercommon.GetHasher(),
		inputCoins:              []*types.ZetoCoin{coin},
		outputCoins:             []*types.ZetoCoin{coin},
		circuit:                 circuit,
		smtFromLockedStatesTree: true,
		delegate:                "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	require.NoError(t, err)
	assert.NotEmpty(t, result)
}
