/*
 * Copyright © 2026 Kaleido, Inc.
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

package nonfungible

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	corepb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/domain"
	pb "github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/core"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/node"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const (
	testMTRootSchemaID = "merkle-root-schema"
	testMTNodeSchemaID = "merkle-node-schema"
)

// singleLeafTreeCallbacks serves, from the state store, a UTXO Merkle tree holding just the given token: the tree's
// root is then the token's own leaf node.
func singleLeafTreeCallbacks(t *testing.T, token *types.ZetoNFToken) (*domain.MockDomainCallbacks, core.NodeRef) {
	hash, err := token.Hash(context.Background())
	require.NoError(t, err)
	idx, err := node.NewNodeIndexFromBigInt(hash.Int(), signercommon.GetHasher())
	require.NoError(t, err)
	leaf, err := node.NewLeafNode(node.NewIndexOnly(idx), nil)
	require.NoError(t, err)

	rootJSON, _ := json.Marshal(map[string]string{"rootIndex": "0x" + leaf.Ref().Hex()})
	nodeJSON, _ := json.Marshal(map[string]string{
		"refKey":     "0x" + leaf.Ref().Hex(),
		"index":      "0x" + idx.Hex(),
		"type":       "0x02", // leaf
		"leftChild":  "0x0000000000000000000000000000000000000000000000000000000000000000",
		"rightChild": "0x0000000000000000000000000000000000000000000000000000000000000000",
	})
	return &domain.MockDomainCallbacks{
		MockFindAvailableStates: func(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
			switch {
			case req.SchemaId == testMTRootSchemaID:
				return &pb.FindAvailableStatesResponse{States: []*pb.StoredState{{DataJson: string(rootJSON)}}}, nil
			case req.SchemaId == testMTNodeSchemaID && strings.Contains(req.QueryJson, leaf.Ref().Hex()):
				return &pb.FindAvailableStatesResponse{States: []*pb.StoredState{{DataJson: string(nodeJSON)}}}, nil
			default:
				return &pb.FindAvailableStatesResponse{}, nil
			}
		},
	}, leaf.Ref()
}

func newNullifierTransferHandler(callbacks *domain.MockDomainCallbacks) *transferHandler {
	return &transferHandler{
		callbacks:            callbacks,
		merkleTreeRootSchema: &pb.StateSchema{Id: testMTRootSchemaID},
		merkleTreeNodeSchema: &pb.StateSchema{Id: testMTNodeSchemaID},
	}
}

func TestFormatProvingRequestNullifier(t *testing.T) {
	ctx := context.Background()
	contractAddr := pldtypes.MustEthAddress("0xabc123abc123abc123abc123abc123abc123abc1")
	circuit := &zetosignerapi.Circuit{Name: "nf_anon_nullifier_transfer", Type: zetosignerapi.Transfer, UsesNullifiers: true}
	input := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(1)), "https://input.com", mockPubKey(), big.NewInt(2))
	output := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(1)), "https://input.com", mockPubKey(), big.NewInt(3))

	callbacks, root := singleLeafTreeCallbacks(t, input)
	handler := newNullifierTransferHandler(callbacks)

	payloadBytes, err := handler.formatProvingRequest(ctx, []*types.ZetoNFToken{input}, []*types.ZetoNFToken{output}, circuit, constants.TOKEN_NF_ANON_NULLIFIER, "ctx1", contractAddr)
	require.NoError(t, err)

	var payload corepb.ProvingRequest
	require.NoError(t, proto.Unmarshal(payloadBytes, &payload))
	assert.True(t, payload.Circuit.UsesNullifiers)

	var extras corepb.ProvingRequestExtras_Nullifiers
	require.NoError(t, proto.Unmarshal(payload.Extras, &extras))
	require.NotNil(t, extras.SmtProof)
	assert.Equal(t, root.BigInt().Text(16), extras.SmtProof.Root)
	// one proof for the single input token, with a sibling per level of the UTXO tree
	require.Len(t, extras.SmtProof.MerkleProofs, 1)
	assert.Len(t, extras.SmtProof.MerkleProofs[0].Nodes, 64)
	assert.Equal(t, []bool{true}, extras.SmtProof.Enabled)
}

func TestFormatProvingRequestNullifierTokenNotInTree(t *testing.T) {
	ctx := context.Background()
	contractAddr := pldtypes.MustEthAddress("0xabc123abc123abc123abc123abc123abc123abc1")
	circuit := &zetosignerapi.Circuit{Name: "nf_anon_nullifier_transfer", Type: zetosignerapi.Transfer, UsesNullifiers: true}
	inTree := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(1)), "https://input.com", mockPubKey(), big.NewInt(2))
	notInTree := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(9)), "https://other.com", mockPubKey(), big.NewInt(4))

	// the token's commitment has not been indexed into the tree yet (e.g. its mint event is still being processed)
	callbacks, _ := singleLeafTreeCallbacks(t, inTree)
	handler := newNullifierTransferHandler(callbacks)
	_, err := handler.formatProvingRequest(ctx, []*types.ZetoNFToken{notInTree}, []*types.ZetoNFToken{inTree}, circuit, constants.TOKEN_NF_ANON_NULLIFIER, "ctx1", contractAddr)
	assert.ErrorContains(t, err, "PD210052") // MsgErrorGenerateMTP
	assert.ErrorContains(t, err, "PD021211") // the leaf node is not in the tree
}

func TestFormatProvingRequestNullifierTreeQueryFails(t *testing.T) {
	ctx := context.Background()
	contractAddr := pldtypes.MustEthAddress("0xabc123abc123abc123abc123abc123abc123abc1")
	circuit := &zetosignerapi.Circuit{Name: "nf_anon_nullifier_transfer", Type: zetosignerapi.Transfer, UsesNullifiers: true}
	token := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(1)), "https://input.com", mockPubKey(), big.NewInt(2))

	handler := newNullifierTransferHandler(&domain.MockDomainCallbacks{
		MockFindAvailableStates: func(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
			return nil, errors.New("state store unavailable")
		},
	})
	_, err := handler.formatProvingRequest(ctx, []*types.ZetoNFToken{token}, []*types.ZetoNFToken{token}, circuit, constants.TOKEN_NF_ANON_NULLIFIER, "ctx1", contractAddr)
	assert.ErrorContains(t, err, "state store unavailable")
}

func TestSmtProofForInputsBadToken(t *testing.T) {
	ctx := context.Background()
	contractAddr := pldtypes.MustEthAddress("0xabc123abc123abc123abc123abc123abc123abc1")
	token := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(1)), "https://input.com", mockPubKey(), big.NewInt(2))
	callbacks, _ := singleLeafTreeCallbacks(t, token)
	handler := newNullifierTransferHandler(callbacks)

	// a token with no owner key cannot be hashed into its commitment
	_, err := handler.smtProofForInputs(ctx, constants.TOKEN_NF_ANON_NULLIFIER, "ctx1", contractAddr, []*types.ZetoNFToken{{TokenID: token.TokenID, URI: token.URI, Salt: token.Salt}})
	assert.Error(t, err)
}
