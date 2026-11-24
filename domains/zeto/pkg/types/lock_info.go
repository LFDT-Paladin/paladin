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

package types

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"math/big"

	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/hyperledger-firefly/signer/pkg/abi"
)

// ZetoLockInfoState is persisted off-chain (Paladin state DB). The Paladin state row id equals lockId (unique per pool
// on-chain); JSON lockId matches for queries. Mirrors the intent of
// ZetoLockableStorage.ZetoLockInfo in upstream zeto_lockable.sol plus preimage fields required to:
//   - rebuild spend/cancel unlock hashes (IZetoLockableCapability.computeSpendHash / computeCancelHash), and
//   - assemble ZetoSpendLockArgs-shaped calldata (txId, lockedOutputs, outputs, proof, data) for spendLock/cancelLock.
//
// Upstream ZetoSpendLockArgs omits lockedInputs — the contract reads them from lock storage. Paladin persists the
// locked collateral commitment strings (uint256 hex, from lockedOutputCoins at createLock) in LockedOutputs. spendLock
// and cancelLock both use this same set as proof inputs. SpendOutputs / CancelOutputs are pre-pinned Paladin coin state
// ids (info states) for the proposed spend and cancel paths; SpendRecipients / CancelRecipients hold the matching
// recipients, which spendLock / cancelLock assemble uses (amounts, and the nullifier owners of the pinned outputs).
//
// SpendCommitment / CancelCommitment match IZetoLockableCapability.computeSpendHash / computeCancelHash at createLock.
// Commitment preimages use zeto_lockable._buildUnlockHash (domain-separated spend vs cancel), and their `data` is
// SpendData / CancelData, which spendLock / cancelLock must send in the clear as ZetoSpendLockArgs.data for the
// contract to recompute the hash. They are therefore always empty, and never carry the recipients: anything in them
// would be published in the spend/cancel calldata. The pinned outputs in the preimage already fix where the value goes.
type ZetoLockInfoState struct {
	Salt   *pldtypes.HexUint256 `json:"salt"`
	LockID pldtypes.Bytes32     `json:"lockId"`

	Owner   *pldtypes.EthAddress `json:"owner"`
	Spender *pldtypes.EthAddress `json:"spender"`

	// Locked collateral commitments (shared proof inputs for spendLock and cancelLock).
	LockedOutputs []pldtypes.HexUint256 `json:"lockedOutputs"`

	// Preimage for spend commitment (see _buildUnlockHash with _SPEND_HASH_DOMAIN). SpendData is always empty (see above).
	SpendOutputs    []pldtypes.HexUint256 `json:"spendOutputs"`
	SpendData       pldtypes.HexBytes     `json:"spendData"`
	SpendCommitment pldtypes.Bytes32      `json:"spendCommitment"`
	// Recipients of SpendOutputs, in the same order. Off-chain only.
	SpendRecipients []*FungibleTransferParamEntry `json:"spendRecipients"`

	// Preimage for cancel commitment (see _buildUnlockHash with _CANCEL_HASH_DOMAIN). CancelData is always empty (see above).
	CancelOutputs    []pldtypes.HexUint256 `json:"cancelOutputs"`
	CancelData       pldtypes.HexBytes     `json:"cancelData"`
	CancelCommitment pldtypes.Bytes32      `json:"cancelCommitment"`
	// Recipients of CancelOutputs (the owner), in the same order. Off-chain only.
	CancelRecipients []*FungibleTransferParamEntry `json:"cancelRecipients"`

	// Opaque copy of IZetoFungible_V1.createLock unlockData from the createLock request.
	// No omitempty: ZetoLockInfoState AbiStateSchema validation requires this key (bytes may be empty "0x").
	UnlockData pldtypes.HexBytes `json:"unlockData"`

	hash *pldtypes.HexUint256 `json:"-"`
}

// lockRecipientComponents matches the JSON of FungibleTransferParamEntry.
var lockRecipientComponents = abi.ParameterArray{
	{Name: "to", Type: "string"},
	{Name: "amount", Type: "uint256"},
	{Name: "data", Type: "bytes"},
}

// ZetoLockInfoStateABI is registered as the 6th AbiStateSchema (see GetStateSchemas); query with Equal("lockId", lockID)
// (pass pldtypes.Bytes32; same as Noto lock queries — avoids query value shape drift).
var ZetoLockInfoStateABI = &abi.Parameter{
	Name:         "ZetoLockInfoState",
	Type:         "tuple",
	InternalType: "struct ZetoLockInfoState",
	Components: abi.ParameterArray{
		{Name: "salt", Type: "uint256"},
		{Name: "lockId", Type: "bytes32", Indexed: true},
		{Name: "owner", Type: "address"},
		{Name: "spender", Type: "address"},
		{Name: "lockedOutputs", Type: "uint256[]"},
		{Name: "spendOutputs", Type: "uint256[]"},
		{Name: "spendData", Type: "bytes"},
		{Name: "spendCommitment", Type: "bytes32"},
		{Name: "spendRecipients", Type: "tuple[]", InternalType: "struct FungibleTransferParamEntry[]", Components: lockRecipientComponents},
		{Name: "cancelOutputs", Type: "uint256[]"},
		{Name: "cancelData", Type: "bytes"},
		{Name: "cancelCommitment", Type: "bytes32"},
		{Name: "cancelRecipients", Type: "tuple[]", InternalType: "struct FungibleTransferParamEntry[]", Components: lockRecipientComponents},
		{Name: "unlockData", Type: "bytes"},
	},
}

func (z *ZetoLockInfoState) Hash(ctx context.Context) (*pldtypes.HexUint256, error) {
	if z.hash != nil {
		return z.hash, nil
	}
	b, err := json.Marshal(z)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	if z.Salt != nil {
		h.Write(z.Salt.Int().Bytes())
	}
	h.Write(b)
	sum := h.Sum(nil)
	hi := new(big.Int).SetBytes(sum)
	out := pldtypes.HexUint256(*hi)
	z.hash = &out
	return z.hash, nil
}
