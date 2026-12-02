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
	"math/big"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	pb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/core"
)

// NonFungibleNullifierWitnessInputs builds the witness for the nf_anon_nullifier_transfer circuit, which spends exactly
// one token into one output. Unlike the other circuits its signals are scalars (tokenId, nullifier, merkleProof[n], ...)
// rather than arrays.
type NonFungibleNullifierWitnessInputs struct {
	NonFungibleWitnessInputs
	Extras *pb.ProvingRequestExtras_Nullifiers
}

func (inputs *NonFungibleNullifierWitnessInputs) Validate(ctx context.Context, commonInputs *pb.ProvingRequestCommon) error {
	if err := inputs.NonFungibleWitnessInputs.Validate(ctx, commonInputs); err != nil {
		return err
	}
	if len(commonInputs.InputCommitments) != 1 || len(commonInputs.OutputCommitments) != 1 {
		return i18n.NewError(ctx, msgs.MsgErrorNonFungibleNullifierSingleToken, len(commonInputs.InputCommitments), len(commonInputs.OutputCommitments))
	}
	if inputs.Extras == nil || inputs.Extras.SmtProof == nil || len(inputs.Extras.SmtProof.MerkleProofs) != 1 {
		return i18n.NewError(ctx, msgs.MsgErrorDecodeMTPNodeExtras)
	}
	return nil
}

func (inputs *NonFungibleNullifierWitnessInputs) Assemble(ctx context.Context, keyEntry *core.KeyEntry) (map[string]interface{}, error) {
	nullifier, err := common.CalculateNonFungibleNullifier(inputs.tokenIDs[0], inputs.tokenURIs[0], inputs.inputSalts[0], keyEntry.PrivateKeyForZkp)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorCalcNullifier, err)
	}
	root, ok := new(big.Int).SetString(inputs.Extras.SmtProof.Root, 16)
	if !ok {
		return nil, i18n.NewError(ctx, msgs.MsgErrorDecodeRootExtras)
	}
	nodes := inputs.Extras.SmtProof.MerkleProofs[0].Nodes
	merkleProof := make([]*big.Int, len(nodes))
	for i, n := range nodes {
		merkleProof[i], ok = new(big.Int).SetString(n, 16)
		if !ok {
			return nil, i18n.NewError(ctx, msgs.MsgErrorDecodeMTPNodeExtras)
		}
	}
	return map[string]interface{}{
		"tokenId":              inputs.tokenIDs[0],
		"tokenUri":             inputs.tokenURIs[0],
		"nullifier":            nullifier,
		"inputCommitment":      inputs.inputCommitments[0],
		"inputSalt":            inputs.inputSalts[0],
		"inputOwnerPrivateKey": keyEntry.PrivateKeyForZkp,
		"root":                 root,
		"merkleProof":          merkleProof,
		"outputCommitment":     inputs.outputCommitments[0],
		"outputOwnerPublicKey": inputs.outputOwnerPublicKeys[0],
		"outputSalt":           inputs.outputSalts[0],
	}, nil
}
