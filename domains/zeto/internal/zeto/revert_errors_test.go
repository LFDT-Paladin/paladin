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
	"testing"

	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/domain"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func encodeTestRevert(t *testing.T, errorsABI abi.ABI, name, argsJSON string) []byte {
	entry := errorsABI.Errors()[name]
	require.NotNil(t, entry, name)
	data, err := entry.EncodeCallDataJSON([]byte(argsJSON))
	require.NoError(t, err)
	return data
}

func TestZetoErrorsABI(t *testing.T) {
	// the errors come from both variants' interface ABIs and from the extras, with none declared twice
	seen := map[string]bool{}
	for _, e := range zetoErrorsABI {
		assert.Equal(t, abi.Error, e.Type)
		sig, err := e.Signature()
		require.NoError(t, err)
		assert.False(t, seen[sig], "duplicate %s", sig)
		seen[sig] = true
	}
	for _, sig := range []string{
		"UTXOAlreadySpent(uint256)",                 // IZeto, both variants
		"UTXOAlreadyLocked(uint256)",                // IZetoLockable V0 only
		"LockUnauthorized(bytes32,address,address)", // IZetoLockable V1 only
		"InvalidProof()",                            // extras
		"UTXORootNotFound(uint256)",                 // extras
	} {
		assert.True(t, seen[sig], sig)
	}
	// every error classified as retryable is one the domain can decode
	for name := range retryableZetoErrors {
		assert.NotNil(t, zetoErrorsABI.Errors()[name], name)
	}
}

func TestIsBaseLedgerRevertRetryableClassification(t *testing.T) {
	ctx := t.Context()
	z := &Zeto{}
	lockID := `"0xccdd000000000000000000000000000000000000000000000000000000000002"`
	addr := `"0x74e71b05854ee819cb9397be01c82570a178d019"`

	for _, tc := range []struct {
		name      string
		args      string
		retryable bool
	}{
		// the chain moved on since assembly: re-assembling selects other coins / proves on the current root
		{"UTXOAlreadySpent", `["100"]`, true},
		{"UTXOAlreadyLocked", `["100"]`, true},
		{"AlreadyLocked", `["100"]`, true},
		{"UTXONotMinted", `["100"]`, true},
		{"UTXORootNotFound", `["100"]`, true},
		// deterministic for the transaction as submitted
		{"InvalidProof", `[]`, false},
		{"UTXODuplicate", `["100"]`, false},
		{"UTXOAlreadyOwned", `["100"]`, false},
		{"LockUnauthorized", `[` + lockID + `,` + addr + `,` + addr + `]`, false},
		{"LockNotActive", `[` + lockID + `]`, false},
		{"LockImmutable", `[` + lockID + `]`, false},
		{"InvalidUnlockHash", `[` + lockID + `,` + lockID + `]`, false},
		{"DuplicateLock", `[` + lockID + `]`, false},
		{"DuplicateTransaction", `[` + lockID + `]`, false},
		{"NotLocked", `["100"]`, false},
		{"ERC20InsufficientAllowance", `[` + addr + `,"1","2"]`, false},
		{"ERC20InsufficientBalance", `[` + addr + `,"1","2"]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := z.IsBaseLedgerRevertRetryable(ctx, &prototk.IsBaseLedgerRevertRetryableRequest{
				RevertData: encodeTestRevert(t, zetoErrorsABI, tc.name, tc.args),
			})
			require.NoError(t, err)
			assert.Equal(t, tc.retryable, res.Retryable)
			assert.Contains(t, res.DecodedReason, tc.name)
		})
	}
}

func TestIsBaseLedgerRevertRetryableUnclassified(t *testing.T) {
	ctx := t.Context()
	z := &Zeto{}

	// nothing to decode
	for _, data := range [][]byte{nil, {}, {0x01, 0x02, 0x03}} {
		res, err := z.IsBaseLedgerRevertRetryable(ctx, &prototk.IsBaseLedgerRevertRetryableRequest{RevertData: data})
		require.NoError(t, err)
		assert.True(t, res.Retryable)
		assert.Empty(t, res.DecodedReason)
	}

	// a selector that is not a Zeto error
	res, err := z.IsBaseLedgerRevertRetryable(ctx, &prototk.IsBaseLedgerRevertRetryableRequest{RevertData: []byte{0xde, 0xad, 0xbe, 0xef, 0x00}})
	require.NoError(t, err)
	assert.True(t, res.Retryable)
	assert.Empty(t, res.DecodedReason)

	// a revert string (as the ~v0.2.x pools use) is decoded for the reason, but cannot be classified
	revertString := encodeTestRevert(t, abi.ABI{{Type: abi.Error, Name: "Error", Inputs: abi.ParameterArray{{Name: "reason", Type: "string"}}}}, "Error", `["Invalid proof"]`)
	res, err = z.IsBaseLedgerRevertRetryable(ctx, &prototk.IsBaseLedgerRevertRetryableRequest{RevertData: revertString})
	require.NoError(t, err)
	assert.True(t, res.Retryable)
	assert.Contains(t, res.DecodedReason, "Invalid proof")
}

// A pool whose on-chain config names a circuit outside the artifact directories is not a valid Zeto pool for this node.
func TestInitContractRejectsInvalidPoolConfig(t *testing.T) {
	z := New(&domain.MockDomainCallbacks{})
	for name, cfg := range map[string]*types.DomainInstanceConfig{
		"circuit name leaves the artifact directory": {
			TokenName: "Zeto_Anon",
			Circuits: &zetosignerapi.Circuits{
				"deposit":        {Name: "deposit"},
				"withdraw":       {Name: "withdraw"},
				"transfer":       {Name: "../../../tmp/evil"},
				"transferLocked": {Name: "anon"},
			},
		},
		"no transfer circuit": {
			TokenName: "Zeto_Anon",
			Circuits: &zetosignerapi.Circuits{
				"deposit":        {Name: "deposit"},
				"withdraw":       {Name: "withdraw"},
				"transfer":       {},
				"transferLocked": {},
			},
		},
		"no token name": {
			Circuits: &zetosignerapi.Circuits{
				"deposit":        {Name: "deposit"},
				"withdraw":       {Name: "withdraw"},
				"transfer":       {Name: "anon"},
				"transferLocked": {Name: "anon"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			encoded, err := types.EncodeDomainInstanceConfig(t.Context(), cfg)
			require.NoError(t, err)
			res, err := z.InitContract(t.Context(), &prototk.InitContractRequest{ContractConfig: encoded})
			require.NoError(t, err) // not an error in our process, so indexing is not blocked
			assert.False(t, res.Valid)
		})
	}
}
