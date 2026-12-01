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
	"testing"

	"github.com/hyperledger-firefly/signer/pkg/abi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The lock functions parsed from ILockableCapability must be exactly the pool entrypoints the domain prepares calls
// for: same signature (so the same function selector), outputs and state mutability.
func TestLockableCapabilityABI(t *testing.T) {
	for _, tc := range []struct {
		entry     *abi.Entry
		signature string
		outputs   []string
	}{
		{LockableCapabilityCreateLockABI, "createLock(bytes,bytes32,bytes32,bytes)", []string{"lockId:bytes32"}},
		{LockableCapabilitySpendLockABI, "spendLock(bytes32,bytes,bytes)", nil},
		{LockableCapabilityCancelLockABI, "cancelLock(bytes32,bytes,bytes)", nil},
	} {
		t.Run(tc.signature, func(t *testing.T) {
			require.NotNil(t, tc.entry)
			assert.Equal(t, abi.Function, tc.entry.Type)
			assert.Equal(t, abi.NonPayable, tc.entry.StateMutability)
			sig, err := tc.entry.Signature()
			require.NoError(t, err)
			assert.Equal(t, tc.signature, sig)
			var outputs []string
			for _, o := range tc.entry.Outputs {
				outputs = append(outputs, o.Name+":"+o.Type)
			}
			assert.Equal(t, tc.outputs, outputs)
		})
	}

	// the input names are part of the prepared calls' JSON params
	names := func(e *abi.Entry) (n []string) {
		for _, i := range e.Inputs {
			n = append(n, i.Name)
		}
		return n
	}
	assert.Equal(t, []string{"createArgs", "spendCommitment", "cancelCommitment", "data"}, names(LockableCapabilityCreateLockABI))
	assert.Equal(t, []string{"lockId", "spendArgs", "data"}, names(LockableCapabilitySpendLockABI))
	assert.Equal(t, []string{"lockId", "cancelArgs", "data"}, names(LockableCapabilityCancelLockABI))

	assert.Panics(t, func() { mustLockableCapabilityFunction("notAFunction") })
}
