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
	_ "embed"
	"fmt"

	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/solutils"
	"github.com/hyperledger-firefly/signer/pkg/abi"
)

// ILockableCapability is the lock interface of the deployed V1 pools (zeto-contracts ~v0.5.x implement it), compiled
// from solidity/contracts/domains/interfaces/ILockableCapability.sol. It is not IZetoFungible_V1, which is only the
// Paladin domain RPC surface.
//
//go:embed abis/ILockableCapability.json
var lockableCapabilityJSON []byte

var lockableCapabilityABI = solutils.MustParseBuildABI(lockableCapabilityJSON)

// LockableCapabilityCreateLockABI is the pool's createLock(bytes createArgs, bytes32 spendCommitment,
// bytes32 cancelCommitment, bytes data) returns (bytes32 lockId). createLock is the on-chain name: the Paladin domain
// method is METHOD_CREATE_TRANSFER_LOCK.
var LockableCapabilityCreateLockABI = mustLockableCapabilityFunction("createLock")

// LockableCapabilitySpendLockABI is the pool's spendLock(bytes32 lockId, bytes spendArgs, bytes data).
var LockableCapabilitySpendLockABI = mustLockableCapabilityFunction("spendLock")

// LockableCapabilityCancelLockABI is the pool's cancelLock(bytes32 lockId, bytes cancelArgs, bytes data).
var LockableCapabilityCancelLockABI = mustLockableCapabilityFunction("cancelLock")

func mustLockableCapabilityFunction(name string) *abi.Entry {
	fn := lockableCapabilityABI.Functions()[name]
	if fn == nil {
		panic(fmt.Sprintf("ILockableCapability ABI has no function %s", name))
	}
	return fn
}
