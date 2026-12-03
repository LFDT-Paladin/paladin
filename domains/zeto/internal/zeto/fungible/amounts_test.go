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

package fungible

import (
	"encoding/json"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/core"
	"math/big"
	"testing"

	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/witness"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	corepb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// the largest amount a coin can hold: the circuits accept values in [0, 2^100)
func maxCoinAmount() *big.Int {
	return new(big.Int).Sub(MAX_TRANSFER_AMOUNT, big.NewInt(1))
}

func TestValidateAmountParamRange(t *testing.T) {
	ctx := t.Context()
	assert.ErrorContains(t, validateAmountParam(ctx, nil, 3), "PD210026")
	assert.ErrorContains(t, validateAmountParam(ctx, (*pldtypes.HexUint256)(big.NewInt(0)), 3), "PD210027")
	assert.NoError(t, validateAmountParam(ctx, (*pldtypes.HexUint256)(big.NewInt(1)), 3))
	// beyond 64 bits is fine: 2^64 is under 18.5 tokens at 18 decimals
	assert.NoError(t, validateAmountParam(ctx, (*pldtypes.HexUint256)(new(big.Int).Lsh(big.NewInt(1), 64)), 3))
	assert.NoError(t, validateAmountParam(ctx, (*pldtypes.HexUint256)(maxCoinAmount()), 3))
	// 2^100 and above cannot be proven, so are rejected up front (this is the only bound deposit and withdraw have)
	assert.ErrorContains(t, validateAmountParam(ctx, (*pldtypes.HexUint256)(MAX_TRANSFER_AMOUNT), 3), "PD210027")
}

func TestNewRemainderAmount(t *testing.T) {
	ctx := t.Context()

	// not truncated to 64 bits
	remainder := new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(5))
	amount, err := newRemainderAmount(ctx, remainder)
	require.NoError(t, err)
	assert.Equal(t, "18446744073709551621", amount.Int().Text(10))
	// a copy: changing the caller's value afterwards does not change the coin
	remainder.SetInt64(1)
	assert.Equal(t, "18446744073709551621", amount.Int().Text(10))

	amount, err = newRemainderAmount(ctx, maxCoinAmount())
	require.NoError(t, err)
	assert.Equal(t, maxCoinAmount().Text(10), amount.Int().Text(10))

	// inputs can total more than one coin can hold, leaving a remainder that no output can carry
	_, err = newRemainderAmount(ctx, MAX_TRANSFER_AMOUNT)
	assert.ErrorContains(t, err, "PD210167")
	assert.ErrorContains(t, err, MAX_TRANSFER_AMOUNT.Text(10))
}

// Amounts above 64 bits must reach the witness exactly: the prover used to receive them as uint64, which silently
// truncated them and produced a witness that did not match the coins' commitments.
func TestLargeAmountsReachTheWitnessExactly(t *testing.T) {
	ctx := t.Context()
	owner := pldtypes.MustParseHexBytes("0x7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025")
	newCoin := func(salt string, amount *big.Int) *types.ZetoCoin {
		return &types.ZetoCoin{
			Salt:   pldtypes.MustParseHexUint256(salt),
			Owner:  owner,
			Amount: (*pldtypes.HexUint256)(amount),
		}
	}
	// 1000 tokens at 18 decimals, paid as 400 + 600
	e18 := new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil)
	in := new(big.Int).Mul(big.NewInt(1000), e18)
	out1 := new(big.Int).Mul(big.NewInt(400), e18)
	out2 := new(big.Int).Mul(big.NewInt(600), e18)
	require.False(t, in.IsUint64())

	inputCoins := []*types.ZetoCoin{newCoin("0x042fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec", in)}
	outputCoins := []*types.ZetoCoin{
		newCoin("0x142fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec", out1),
		newCoin("0x242fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec", out2),
	}

	payloadBytes, err := formatTransferProvingRequest(ctx, &transferProvingRequest{
		merkleTreeContext: merkleTreeContext{
			stateQueryContext: "testContext",
			tokenName:         constants.TOKEN_ANON,
			contractAddress:   pldtypes.MustEthAddress("0x1234567890123456789012345678901234567890"),
		},
		hasher:      signercommon.GetHasher(),
		inputCoins:  inputCoins,
		outputCoins: outputCoins,
		circuit:     &zetosignerapi.Circuit{Name: "anon", Type: "transfer"},
	})
	require.NoError(t, err)

	var provingReq corepb.ProvingRequest
	require.NoError(t, proto.Unmarshal(payloadBytes, &provingReq))
	var secrets corepb.TokenSecrets_Fungible
	require.NoError(t, json.Unmarshal(provingReq.Common.TokenSecrets, &secrets))
	assert.Equal(t, []string{in.Text(10), "0"}, secrets.InputValues)
	assert.Equal(t, []string{out1.Text(10), out2.Text(10)}, secrets.OutputValues)

	// the prover side: the witness holds the same values, and the output commitments it derives from them are the
	// coins' own hashes
	var w witness.FungibleWitnessInputs
	require.NoError(t, w.Validate(ctx, provingReq.Common))
	require.NoError(t, w.Build(ctx, provingReq.Common))
	assembled, err := w.Assemble(ctx, &core.KeyEntry{PrivateKeyForZkp: big.NewInt(1)})
	require.NoError(t, err)
	assert.Equal(t, in, assembled["inputValues"].([]*big.Int)[0])
	assert.Equal(t, []*big.Int{out1, out2}, assembled["outputValues"])
	for i, coin := range outputCoins {
		hash, err := coin.Hash(ctx)
		require.NoError(t, err)
		assert.Equal(t, hash.Int().Text(10), assembled["outputCommitments"].([]*big.Int)[i].Text(10))
	}
}
