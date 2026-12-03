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

package witness

import (
	"context"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	pb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/core"
)

// DepositKycWitnessInputs assembles the deposit_kyc circuit witness: the deposit witness plus the proof that the
// owner of each output is in the identities (KYC) tree. KYC tokens verify deposits against the identities root, so
// a deposit can only mint coins to registered owners. Like transferLocked on KYC tokens, there are no nullifiers,
// so only the KYC proof of the extras is used.
type DepositKycWitnessInputs struct {
	DepositWitnessInputs
	Extras *pb.ProvingRequestExtras_NullifiersKyc
}

func (inputs *DepositKycWitnessInputs) Assemble(ctx context.Context, keyEntry *core.KeyEntry) (map[string]interface{}, error) {
	if inputs.Extras == nil || inputs.Extras.SmtKycProof == nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMissingKycProofExtras)
	}
	m, err := inputs.DepositWitnessInputs.Assemble(ctx, keyEntry)
	if err != nil {
		return nil, err
	}
	var kycHelper FungibleNullifierKycWitnessInputs
	kycRoot, kycProofs, _, err := kycHelper.decodeSmtProofObject(ctx, inputs.Extras.SmtKycProof)
	if err != nil {
		return nil, err
	}
	m["identitiesRoot"] = kycRoot
	m["identitiesMerkleProof"] = kycProofs
	return m, nil
}
