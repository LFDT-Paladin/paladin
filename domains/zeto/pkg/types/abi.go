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

package types

import (
	_ "embed"

	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/solutils"
	"github.com/hyperledger-firefly/signer/pkg/abi"
)

//go:embed abis/IZetoFungible_V0.json
var zetoFungibleJSON_V0 []byte

//go:embed abis/IZetoFungible_V1.json
var zetoFungibleJSON_V1 []byte

//go:embed abis/IZetoNonFungible_V0.json
var zetoNonFungibleJSON_V0 []byte

// zetoFungibleABIBuilds holds one parsed private ABI per ZetoVariant. Adding a variant means adding an embed above and
// a row here; nothing else is needed to serve its private ABI.
var zetoFungibleABIBuilds = map[ZetoVariant]abi.ABI{
	ZetoVariant_V0: solutils.MustParseBuildABI(zetoFungibleJSON_V0),
	ZetoVariant_V1: solutils.MustParseBuildABI(zetoFungibleJSON_V1),
}

// ZetoNonFungibleABI_V0 is the only non-fungible variant today. The _V0 suffix is deliberate: it asserts the variant
// exists for non-fungible too, so a future variant is an added row rather than a rename.
var ZetoNonFungibleABI_V0 = solutils.MustParseBuildABI(zetoNonFungibleJSON_V0)

// ZetoFungibleABIForVariant returns the private ABI for a variant, or nil for a value this build does not know (callers
// validate with ValidateZetoVariant where the value is untrusted).
func ZetoFungibleABIForVariant(variant ZetoVariant) abi.ABI {
	return zetoFungibleABIBuilds[variant]
}

// ZetoFungibleFunctionForVariant resolves the function entry using the variant's private ABI (IZetoFungible_V*.json).
func ZetoFungibleFunctionForVariant(variant ZetoVariant, name string) *abi.Entry {
	return ZetoFungibleABIForVariant(variant).Functions()[name]
}

const (
	METHOD_MINT                 = "mint"
	METHOD_TRANSFER             = "transfer"
	METHOD_TRANSFER_LOCKED      = "transferLocked"
	METHOD_LOCK                 = "lock"
	METHOD_CREATE_TRANSFER_LOCK = "createTransferLock"
	METHOD_SPEND_LOCK           = "spendLock"
	METHOD_CANCEL_LOCK          = "cancelLock"
	METHOD_DEPOSIT              = "deposit"
	METHOD_WITHDRAW             = "withdraw"
	METHOD_BALANCE_OF           = "balanceOf"
)

type InitializerParams struct {
	Name      string `json:"name"`
	Symbol    string `json:"symbol"`
	TokenName string `json:"tokenName"`
	// InitialOwner string `json:"initialOwner"` // TODO: allow the initial owner to be specified by the deploy request
	// Variant is omitted to deploy at the domain's default variant. Typed rather than a bare uint64 because the
	// deploy params are serialized from the constructor ABI, where uint256 renders as a decimal string.
	Variant *ZetoVariant `json:"variant,omitempty"`
}

type DeployParams struct {
	TransactionID string            `json:"transactionId"`
	Data          pldtypes.HexBytes `json:"data"`
	TokenName     string            `json:"tokenName"`
	Name          string            `json:"name"`
	Symbol        string            `json:"symbol"`
	InitialOwner  string            `json:"initialOwner"`
	IsNonFungible bool              `json:"isNonFungible"`
}

type NonFungibleMintParams struct {
	Mints []*NonFungibleTransferParamEntry `json:"mints"`
}

type FungibleMintParams struct {
	Mints []*FungibleTransferParamEntry `json:"mints"`
}

type FungibleTransferParams struct {
	Transfers []*FungibleTransferParamEntry `json:"transfers"`
}

type FungibleTransferParamEntry struct {
	To     string               `json:"to"`
	Amount *pldtypes.HexUint256 `json:"amount"`
	Data   pldtypes.HexBytes    `json:"data"`
}

type FungibleTransferLockedParams struct {
	LockedInputs []*pldtypes.HexUint256        `json:"lockedInputs"`
	Delegate     string                        `json:"delegate"`
	Transfers    []*FungibleTransferParamEntry `json:"transfers"`
}

type NonFungibleTransferParams struct {
	Transfers []*NonFungibleTransferParamEntry `json:"transfers"`
}

type NonFungibleTransferParamEntry struct {
	To      string               `json:"to"`
	URI     string               `json:"uri,omitempty"`
	TokenID *pldtypes.HexUint256 `json:"tokenID"`
}

type LockParams struct {
	Amount   *pldtypes.HexUint256 `json:"amount"`
	Delegate *pldtypes.EthAddress `json:"delegate"`
}

// CreateLockParams is the Paladin domain JSON for IZetoFungible_V1.createTransferLock (see ZetoVariant_V1 / IZetoFungible_V1.sol).
//
// The lock is created by, and over the tokens of, the transaction sender: only the sender can prove the spend of its
// own coins, so there is no separate "from". The locked value is the sum of the recipients' amounts.
// data is recorded as a private data info state, shared with the sender and the recipients; each recipient's own data is shared with that recipient
// when the lock is spent.
// The prepared public transaction uses ILockableCapability.createLock on the pool (see types.LockableCapabilityCreateLockABI).
type CreateLockParams struct {
	Recipients []*FungibleTransferParamEntry `json:"recipients,omitempty"`
	// No omitempty: IZetoFungible_V1.createTransferLock ABI validation requires a data key (bytes may be empty "0x").
	Data pldtypes.HexBytes `json:"data"`
}

// SpendLockParams is the Paladin domain JSON for IZetoFungible_V1.spendLock (see ZetoVariant_V1).
//
// The prepared public transaction uses ILockableCapability.spendLock on the pool (lockId, spendArgs, data);
// ZetoSpendLockArgs from IZetoLockableCapability is ABI-encoded in spendArgs (see types.LockableCapabilitySpendLockABI).
//
// The transaction sender proves the spend, so it must hold the locked coins (the lock owner). Locked coin ids, lock
// spender witness inputs, and the spend recipient list come from persisted ZetoLockInfoState (see lockedOutputs,
// spendRecipients, Spender). data is recorded as a private data info state, shared with the sender and the recipients.
type SpendLockParams struct {
	LockId pldtypes.Bytes32 `json:"lockId"`
	// No omitempty: IZetoFungible_V1.spendLock ABI validation requires a `data` key (bytes may be empty "0x").
	Data pldtypes.HexBytes `json:"data"`
}

// CancelLockParams is the Paladin domain JSON for IZetoFungible_V1.cancelLock (see ZetoVariant_V1).
//
// The prepared public transaction uses ILockableCapability.cancelLock on the pool (lockId, cancelArgs, data);
// ZetoSpendLockArgs from IZetoLockableCapability is ABI-encoded in cancelArgs (see types.LockableCapabilityCancelLockABI).
//
// As with spendLock, the transaction sender proves the cancel. Locked collateral and cancel return outputs come from
// persisted ZetoLockInfoState (see lockedOutputs, cancelRecipients, cancelOutputs, Spender). data is recorded as a
// private data info state, shared with the sender and the lock owner.
type CancelLockParams struct {
	LockId pldtypes.Bytes32  `json:"lockId"`
	Data   pldtypes.HexBytes `json:"data"`
}

type DepositParams struct {
	Amount *pldtypes.HexUint256 `json:"amount"`
}

type WithdrawParams struct {
	Amount *pldtypes.HexUint256 `json:"amount"`
}

type FungibleBalanceOfParam struct {
	Account string `json:"account"`
}

type BalanceOfResult struct {
	TotalBalance *pldtypes.HexUint256 `json:"totalBalance"`
	TotalStates  *pldtypes.HexUint256 `json:"totalStates"`
	Overflow     bool                 `json:"overflow"`
}
