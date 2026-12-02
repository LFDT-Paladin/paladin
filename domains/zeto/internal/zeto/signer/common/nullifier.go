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

package common

import (
	"math/big"

	"github.com/LFDT-Paladin/smt/pkg/utxo"
	"github.com/LFDT-Paladin/smt/pkg/utxo/core"
	"github.com/iden3/go-iden3-crypto/poseidon"
)

func CalculateNullifier(value, salt *big.Int, privateKeyForZkp *big.Int) (*big.Int, error) {
	nullifier, err := poseidon.Hash([]*big.Int{value, salt, privateKeyForZkp})
	if err != nil {
		return nil, err
	}
	return nullifier, nil
}

func GetHasher() core.Hasher {
	return utxo.NewPoseidonHasher()
}

// CalculateNonFungibleNullifier computes the nullifier of a non-fungible token, as checked by the
// nf_anon_nullifier circuits: Poseidon(tokenId, tokenUriHash, salt, ownerPrivateKey).
func CalculateNonFungibleNullifier(tokenID, tokenURIHash, salt *big.Int, privateKeyForZkp *big.Int) (*big.Int, error) {
	return poseidon.Hash([]*big.Int{tokenID, tokenURIHash, salt, privateKeyForZkp})
}
