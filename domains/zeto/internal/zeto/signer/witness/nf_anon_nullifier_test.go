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

package witness

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"

	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	pb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newNFNullifierInputs() *NonFungibleNullifierWitnessInputs {
	return &NonFungibleNullifierWitnessInputs{
		NonFungibleWitnessInputs: NonFungibleWitnessInputs{
			CommonWitnessInputs: CommonWitnessInputs{
				inputCommitments:      []*big.Int{big.NewInt(1)},
				inputSalts:            []*big.Int{big.NewInt(3)},
				outputCommitments:     []*big.Int{big.NewInt(9)},
				outputSalts:           []*big.Int{big.NewInt(10)},
				outputOwnerPublicKeys: [][]*big.Int{{big.NewInt(11), big.NewInt(12)}},
			},
			tokenIDs:  []*big.Int{big.NewInt(5)},
			tokenURIs: []*big.Int{big.NewInt(7)},
		},
		Extras: &pb.ProvingRequestExtras_Nullifiers{
			SmtProof: &pb.MerkleProofObject{
				Root:         "abc",
				MerkleProofs: []*pb.MerkleProof{{Nodes: []string{"1", "ff", "0"}}},
				Enabled:      []bool{true},
			},
		},
	}
}

func TestAssembleNonFungibleNullifierWitnessInputs(t *testing.T) {
	ctx := context.Background()
	inputs := newNFNullifierInputs()
	key := core.KeyEntry{PrivateKeyForZkp: big.NewInt(123456789)}

	result, err := inputs.Assemble(ctx, &key)
	require.NoError(t, err)

	expectedNullifier, err := common.CalculateNonFungibleNullifier(big.NewInt(5), big.NewInt(7), big.NewInt(3), key.PrivateKeyForZkp)
	require.NoError(t, err)
	// the circuit signals are scalars, not the arrays the other circuits take
	assert.Equal(t, big.NewInt(5), result["tokenId"])
	assert.Equal(t, big.NewInt(7), result["tokenUri"])
	assert.Equal(t, expectedNullifier, result["nullifier"])
	assert.Equal(t, big.NewInt(1), result["inputCommitment"])
	assert.Equal(t, big.NewInt(3), result["inputSalt"])
	assert.Equal(t, key.PrivateKeyForZkp, result["inputOwnerPrivateKey"])
	assert.Equal(t, big.NewInt(0xabc), result["root"])
	assert.Equal(t, "[1 255 0]", fmt.Sprint(result["merkleProof"]))
	assert.Equal(t, big.NewInt(9), result["outputCommitment"])
	assert.Equal(t, []*big.Int{big.NewInt(11), big.NewInt(12)}, result["outputOwnerPublicKey"])
	assert.Equal(t, big.NewInt(10), result["outputSalt"])
	assert.NotContains(t, result, "inputCommitments")
	assert.NotContains(t, result, "enabled")
}

func TestAssembleNonFungibleNullifierWitnessInputsBadExtras(t *testing.T) {
	ctx := context.Background()
	key := core.KeyEntry{PrivateKeyForZkp: big.NewInt(1)}

	inputs := newNFNullifierInputs()
	inputs.Extras.SmtProof.Root = "not-hex"
	_, err := inputs.Assemble(ctx, &key)
	assert.ErrorContains(t, err, "PD210080")

	inputs = newNFNullifierInputs()
	inputs.Extras.SmtProof.MerkleProofs[0].Nodes = []string{"zz"}
	_, err = inputs.Assemble(ctx, &key)
	assert.ErrorContains(t, err, "PD210081")
}

func TestValidateNonFungibleNullifierWitnessInputs(t *testing.T) {
	ctx := context.Background()
	secrets, _ := json.Marshal(&pb.TokenSecrets_NonFungible{TokenIds: []string{"5"}, TokenUris: []string{"uri"}})
	common1 := func(inputs, outputs int) *pb.ProvingRequestCommon {
		return &pb.ProvingRequestCommon{
			TokenType:         pb.TokenType_nunFungible,
			TokenSecrets:      secrets,
			InputCommitments:  make([]string, inputs),
			InputSalts:        make([]string, inputs),
			OutputCommitments: make([]string, outputs),
		}
	}

	assert.NoError(t, newNFNullifierInputs().Validate(ctx, common1(1, 1)))
	assert.ErrorContains(t, newNFNullifierInputs().Validate(ctx, common1(2, 1)), "PD210169")
	assert.ErrorContains(t, newNFNullifierInputs().Validate(ctx, common1(1, 2)), "PD210169")

	noProofs := newNFNullifierInputs()
	noProofs.Extras.SmtProof.MerkleProofs = nil
	assert.ErrorContains(t, noProofs.Validate(ctx, common1(1, 1)), "PD210081")

	wrongType := common1(1, 1)
	wrongType.TokenType = pb.TokenType_fungible
	assert.Error(t, newNFNullifierInputs().Validate(ctx, wrongType))
}
