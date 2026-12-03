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

	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/solutils"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/hyperledger-firefly/signer/pkg/abi"
)

// zetoExtraErrorsABI declares the pool errors that the embedded interface ABIs do not: they are defined on the
// implementation contracts and libraries (zeto_common.sol, storage/nullifier.sol, registry.sol, zeto_fungible.sol and
// the OpenZeppelin ERC20 the fungible pools wrap), not on IZeto / IZetoLockable / IZetoKyc. Kept in step with the
// upstream releases the domain supports (zeto-contracts ~v0.2.x and ~v0.5.x).
var zetoExtraErrorsABI = abi.ABI{
	{Type: abi.Error, Name: "InvalidProof"},
	{Type: abi.Error, Name: "UTXORootNotFound", Inputs: abi.ParameterArray{{Name: "root", Type: "uint256"}}},
	{Type: abi.Error, Name: "AlreadyRegistered", Inputs: abi.ParameterArray{{Name: "publicKey", Type: "uint256[2]"}}},
	{Type: abi.Error, Name: "WithdrawArrayTooLarge", Inputs: abi.ParameterArray{{Name: "maxAllowed", Type: "uint256"}}},
	{Type: abi.Error, Name: "InvalidNonFungibleArity", Inputs: abi.ParameterArray{{Name: "inputs", Type: "uint256"}, {Name: "outputs", Type: "uint256"}, {Name: "lockedOutputs", Type: "uint256"}}},
	{Type: abi.Error, Name: "NotSelf", Inputs: abi.ParameterArray{{Name: "sender", Type: "address"}}},
	{Type: abi.Error, Name: "ERC20InsufficientBalance", Inputs: abi.ParameterArray{{Name: "sender", Type: "address"}, {Name: "balance", Type: "uint256"}, {Name: "needed", Type: "uint256"}}},
	{Type: abi.Error, Name: "ERC20InsufficientAllowance", Inputs: abi.ParameterArray{{Name: "spender", Type: "address"}, {Name: "allowance", Type: "uint256"}, {Name: "needed", Type: "uint256"}}},
	{Type: abi.Error, Name: "SafeERC20FailedOperation", Inputs: abi.ParameterArray{{Name: "token", Type: "address"}}},
	{Type: abi.Error, Name: "ZeroERC20Address"},
}

// zetoErrorsABI is every custom error a pool can revert with that the domain can name: the errors declared on the
// embedded target-core interface ABIs of every supported variant, plus zetoExtraErrorsABI.
var zetoErrorsABI = buildZetoErrorsABI()

func buildZetoErrorsABI() abi.ABI {
	var errors abi.ABI
	seen := make(map[string]bool)
	add := func(entries abi.ABI) {
		for _, e := range entries {
			if e.Type != abi.Error {
				continue
			}
			sig, err := e.Signature()
			if err != nil {
				panic(err)
			}
			if !seen[sig] {
				seen[sig] = true
				errors = append(errors, e)
			}
		}
	}
	// The variants are visited in a fixed order, so that the result does not depend on map iteration.
	for _, set := range []struct{ core, lockable, kyc []byte }{
		{zetoCoreJSON_V0, zetoLockableJSON_V0, zetoKycJSON_V0},
		{zetoCoreJSON_V1, zetoLockableJSON_V1, zetoKycJSON_V1},
	} {
		add(solutils.MustLoadBuild(set.core).ABI)
		add(solutils.MustLoadBuild(set.lockable).ABI)
		add(solutils.MustLoadBuild(set.kyc).ABI)
	}
	add(zetoExtraErrorsABI)
	return errors
}

// retryableZetoErrors are the pool errors that come from the on-chain state having moved on since the transaction
// was assembled. A retry re-assembles the transaction: it selects coins again and proves against the current merkle
// root, so these can succeed on another attempt.
//
// Every other error the domain can name is deterministic for the transaction as submitted, and retrying only repeats
// the failure until the retry threshold: an invalid proof, a lock the sender may not spend or that is no longer
// active, a spend that does not match the lock's commitment, an ERC20 balance or allowance the sender must fix.
var retryableZetoErrors = map[string]bool{
	// an input was spent, or locked, by another transaction that was mined first
	"UTXOAlreadySpent":  true,
	"UTXOAlreadyLocked": true,
	"AlreadyLocked":     true,
	// an input, or the merkle root the proof was built on, is not on chain yet
	"UTXONotMinted":    true,
	"UTXORootNotFound": true,
}

// IsBaseLedgerRevertRetryable decides whether a transaction that reverted on the base ledger is worth re-assembling.
//
// A revert the domain cannot name stays retryable, up to the sequencer's retry threshold: revert strings (the
// ~v0.2.x pools use them), panics, and errors of contracts the pool calls into give no basis for calling the failure
// permanent.
func (z *Zeto) IsBaseLedgerRevertRetryable(ctx context.Context, req *prototk.IsBaseLedgerRevertRetryableRequest) (*prototk.IsBaseLedgerRevertRetryableResponse, error) {
	if len(req.GetRevertData()) < 4 {
		return &prototk.IsBaseLedgerRevertRetryableResponse{Retryable: true}, nil
	}
	entry, cv, ok := zetoErrorsABI.ParseErrorCtx(ctx, req.GetRevertData())
	if !ok {
		return &prototk.IsBaseLedgerRevertRetryableResponse{Retryable: true}, nil
	}
	retryable, known := retryableZetoErrors[entry.Name]
	if !known {
		// either a deterministic pool error, or a built-in Error(string) / Panic(uint256) that cannot be classified
		_, isZetoError := zetoErrorsABI.Errors()[entry.Name]
		retryable = !isZetoError
	}
	return &prototk.IsBaseLedgerRevertRetryableResponse{
		Retryable:     retryable,
		DecodedReason: abi.FormatErrorStringCtx(ctx, entry, cv),
	}, nil
}
