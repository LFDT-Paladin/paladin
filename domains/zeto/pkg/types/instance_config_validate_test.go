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
	"strings"
	"testing"

	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsValidCircuitName(t *testing.T) {
	for _, name := range []string{"anon", "anon_nullifier_kyc_transferLocked_batch", "circuit-transfer", "A1", strings.Repeat("a", 128)} {
		assert.True(t, zetosignerapi.IsValidCircuitName(name), name)
	}
	for _, name := range []string{
		"", "..", "../anon", "../../etc/passwd", "a/b", `a\b`, "anon.zkey", "anon ", "anon\x00", "anon\n",
		strings.Repeat("a", 129),
	} {
		assert.False(t, zetosignerapi.IsValidCircuitName(name), "%q", name)
	}
}

func TestDomainInstanceConfigValidate(t *testing.T) {
	ctx := t.Context()
	valid := func() *DomainInstanceConfig {
		return &DomainInstanceConfig{
			TokenName: "Zeto_Anon",
			Circuits: &zetosignerapi.Circuits{
				"deposit":        {Name: "deposit"},
				"withdraw":       {Name: "withdraw"},
				"transfer":       {Name: "anon"},
				"transferLocked": {Name: "anon"},
			},
		}
	}
	require.NoError(t, valid().Validate(ctx))

	// a token without some of the circuits, as the on-chain tuple decodes for one: present with an empty name
	partial := valid()
	(*partial.Circuits)["deposit"] = &zetosignerapi.Circuit{}
	(*partial.Circuits)["withdraw"] = nil
	delete(*partial.Circuits, "transferLocked")
	require.NoError(t, partial.Validate(ctx))

	noName := valid()
	noName.TokenName = ""
	assert.ErrorContains(t, noName.Validate(ctx), "PD210174")

	noCircuits := valid()
	noCircuits.Circuits = nil
	assert.ErrorContains(t, noCircuits.Validate(ctx), "PD210175")

	// every token has a transfer circuit
	noTransfer := valid()
	(*noTransfer.Circuits)["transfer"] = &zetosignerapi.Circuit{}
	assert.ErrorContains(t, noTransfer.Validate(ctx), "PD210172")

	// a circuit name is joined into the proving artifact paths, so one that could leave the artifact directory makes
	// the whole pool invalid, whichever circuit carries it
	for _, method := range []string{"deposit", "withdraw", "transfer", "transferLocked"} {
		traversal := valid()
		(*traversal.Circuits)[method] = &zetosignerapi.Circuit{Name: "../../../tmp/evil"}
		err := traversal.Validate(ctx)
		assert.ErrorContains(t, err, "PD210171", method)
		assert.ErrorContains(t, err, "../../../tmp/evil", method)
	}
}

func TestDomainInstanceConfigCircuit(t *testing.T) {
	ctx := t.Context()
	cfg := &DomainInstanceConfig{
		TokenName: "Zeto_NfAnon",
		Circuits: &zetosignerapi.Circuits{
			"transfer": {Name: "nf_anon"},
			"deposit":  {},
			"withdraw": nil,
			"bad":      {Name: "a/b"},
		},
	}
	circuit, err := cfg.Circuit(ctx, METHOD_TRANSFER)
	require.NoError(t, err)
	assert.Equal(t, "nf_anon", circuit.Name)

	// each of these was a nil pointer dereference in the handlers
	for _, method := range []string{METHOD_DEPOSIT, METHOD_WITHDRAW, METHOD_TRANSFER_LOCKED} {
		_, err = cfg.Circuit(ctx, method)
		assert.ErrorContains(t, err, "PD210172", method)
		assert.ErrorContains(t, err, "Zeto_NfAnon", method)
	}
	_, err = cfg.Circuit(ctx, "bad")
	assert.ErrorContains(t, err, "PD210171")

	_, err = (&DomainInstanceConfig{}).Circuit(ctx, METHOD_TRANSFER)
	assert.ErrorContains(t, err, "PD210175")
}
