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

package zetosignerapi

import (
	"regexp"

	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/signerapi"
)

// StaticKeyEntryConfig is the configuration for a ZK prover
// based on SNARK, which typically takes a circuit and proving key
type SnarkProverConfig struct {
	signerapi.ConfigNoExt
	// CircuitsDir and ProvingKeysDir are the roots of the proving-artifact trees. For a Zeto domain configured with
	// variants, artifacts are looked up under a per-variant subdirectory — <dir>/V<n>/<circuit>_js/<circuit>.wasm and
	// <dir>/V<n>/<circuit>.zkey, where V<n> is the pool's ZetoVariant — so one node can serve pools of every variant.
	// Circuit names are not unique across upstream zeto releases, which is why the variant cannot be left out of the path.
	//
	// A root laid out flat (no V<n> directories) is read by a Zeto domain configured with domainContracts, and by the
	// standalone signing module; such a prover can only serve the variant it holds.
	CircuitsDir         string `json:"circuitsDir"`         // directory for the circuits runtime (WASM currently supported)
	ProvingKeysDir      string `json:"provingKeysDir"`      // public parameters for the prover, specific to each circuit
	MaxProverPerCircuit *int   `json:"maxProverPerCircuit"` // maximum number of proving runtime per circuit, each prover owns a standalone WASM instance
}

type CircuitType string

const (
	Deposit        CircuitType = "deposit"
	Withdraw       CircuitType = "withdraw"
	Transfer       CircuitType = "transfer"
	TransferLocked CircuitType = "transferLocked"
)

type Circuit struct {
	Name           string      `yaml:"name" json:"name"`
	Type           CircuitType `yaml:"type" json:"type"`
	UsesNullifiers bool        `yaml:"usesNullifiers" json:"usesNullifiers"`
	UsesEncryption bool        `yaml:"usesEncryption" json:"usesEncryption"`
	UsesKyc        bool        `yaml:"usesKyc" json:"usesKyc"`
	// Variant is the pool's ZetoVariant, stamped when the on-chain domain config is decoded. It selects which
	// proving-artifact tree this circuit's .wasm and .zkey are read from.
	Variant uint64 `yaml:"variant,omitempty" json:"variant,omitempty"`
}

func (c *Circuit) ToProto() *proto.Circuit {
	return &proto.Circuit{
		Name:           c.Name,
		Type:           string(c.Type),
		UsesNullifiers: c.UsesNullifiers,
		UsesEncryption: c.UsesEncryption,
		UsesKyc:        c.UsesKyc,
		Variant:        c.Variant,
	}
}

// circuitNamePattern is the only shape a circuit name can take. The name comes from a pool's on-chain config, which
// anyone can deploy, and is joined into the paths of the proving artifacts read from disk, so it must not be able to
// carry a path separator or a relative path element.
var circuitNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// IsValidCircuitName reports whether name is safe to use as a proving-artifact file name.
func IsValidCircuitName(name string) bool {
	return circuitNamePattern.MatchString(name)
}

type Circuits map[string]*Circuit

func (cs Circuits) Init() {
	for circuitType, circuit := range cs {
		circuit.Type = CircuitType(circuitType)
	}
}

// StampVariant records the pool's variant on every circuit, so the prover reads artifacts from that variant's tree.
// Called when the on-chain domain instance config is decoded.
func (cs Circuits) StampVariant(variant uint64) {
	for _, circuit := range cs {
		if circuit != nil {
			circuit.Variant = variant
		}
	}
}

func NewCircuitFromProto(pb *proto.Circuit) *Circuit {
	return &Circuit{
		Name:           pb.Name,
		Type:           CircuitType(pb.Type),
		UsesNullifiers: pb.UsesNullifiers,
		UsesEncryption: pb.UsesEncryption,
		UsesKyc:        pb.UsesKyc,
		Variant:        pb.Variant,
	}
}

// Implements the extensible config interface of the signer
var _ signerapi.ExtensibleConfig = &SnarkProverConfig{}

func (c *SnarkProverConfig) KeyStoreConfig() *pldconf.KeyStoreConfig {
	return &c.KeyStore
}

func (c *SnarkProverConfig) KeyDerivationConfig() *pldconf.KeyDerivationConfig {
	return &c.KeyDerivation
}
