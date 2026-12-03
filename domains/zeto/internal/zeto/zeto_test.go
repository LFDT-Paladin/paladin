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

package zeto

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"testing"

	zetocommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer"
	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	protoz "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/domain"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	pb "github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/smt/pkg/utxo"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/crypto"
	"github.com/iden3/go-iden3-crypto/babyjub"
	"github.com/iden3/go-iden3-crypto/poseidon"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

type testDomainCallbacks struct {
	returnFunc func() (*pb.FindAvailableStatesResponse, error)
}

func (dc *testDomainCallbacks) FindAvailableStates(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
	return dc.returnFunc()
}

func (dc *testDomainCallbacks) EncodeData(ctx context.Context, req *pb.EncodeDataRequest) (*pb.EncodeDataResponse, error) {
	return nil, nil
}
func (dc *testDomainCallbacks) RecoverSigner(ctx context.Context, req *pb.RecoverSignerRequest) (*pb.RecoverSignerResponse, error) {
	return nil, nil
}

func (dc *testDomainCallbacks) DecodeData(context.Context, *pb.DecodeDataRequest) (*pb.DecodeDataResponse, error) {
	return nil, nil
}
func (dc *testDomainCallbacks) GetStatesByID(ctx context.Context, req *pb.GetStatesByIDRequest) (*pb.GetStatesByIDResponse, error) {
	return nil, nil
}
func (dc *testDomainCallbacks) LocalNodeName(context.Context, *pb.LocalNodeNameRequest) (*pb.LocalNodeNameResponse, error) {
	return nil, nil
}

func (dc *testDomainCallbacks) SendTransaction(ctx context.Context, tx *pb.SendTransactionRequest) (*pb.SendTransactionResponse, error) {
	return nil, nil
}

func TestNew(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	assert.NotNil(t, z)
}

func TestConfigureDomain(t *testing.T) {
	z := &Zeto{}
	dfConfig := &types.DomainFactoryConfig{
		SnarkProver: zetosignerapi.SnarkProverConfig{
			CircuitsDir: "circuit-dir",
		},
	}
	configBytes, err := json.Marshal(dfConfig)
	assert.NoError(t, err)
	req := &pb.ConfigureDomainRequest{
		Name:       "z1",
		ConfigJson: "bad json",
	}
	_, err = z.ConfigureDomain(t.Context(), req)
	assert.EqualError(t, err, "PD210002: Failed to parse domain config json. invalid character 'b' looking for beginning of value")

	req.ConfigJson = string(configBytes)
	res, err := z.ConfigureDomain(t.Context(), req)
	assert.NoError(t, err)
	assert.NotNil(t, res)

	req.ConfigJson = `{"variants": {"V0": {}, "V1": {}}, "defaultVariant": "V2"}`
	_, err = z.ConfigureDomain(t.Context(), req)
	assert.Regexp(t, "PD210002.*PD210143", err)
}

func TestDecodeDomainConfig(t *testing.T) {
	config := &types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit":        &zetosignerapi.Circuit{Name: "circuit-deposit"},
			"withdraw":       &zetosignerapi.Circuit{Name: "circuit-withdraw"},
			"transfer":       &zetosignerapi.Circuit{Name: "circuit-transfer"},
			"transferLocked": &zetosignerapi.Circuit{Name: "circuit-transfer-locked"},
		},
		TokenName: "token-name",
	}
	configJSON, err := json.Marshal(config)
	assert.NoError(t, err)

	encoded, err := types.DomainInstanceConfigABI.EncodeABIDataJSON(configJSON)
	assert.NoError(t, err)

	z := &Zeto{name: "z1"}
	decoded, err := z.decodeDomainConfig(t.Context(), encoded)
	assert.NoError(t, err)
	assert.Equal(t, config, decoded)

	assert.Equal(t, z.getAlgoZetoSnarkBJJ(), "domain:z1:snark:babyjubjub")
}

func TestInitDomain(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	req := &pb.InitDomainRequest{
		AbiStateSchemas: []*pb.StateSchema{
			{
				Id: "schema1",
			},
			{
				Id: "schema2",
			},
			{
				Id: "schema3",
			},
			{
				Id: "schema4",
			},
			{
				Id: "schema5",
			},
		},
	}
	res, err := z.InitDomain(context.Background(), req)
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, "schema1", z.coinSchema.Id)
	assert.Equal(t, "schema2", z.nftSchema.Id)
	assert.Equal(t, "schema3", z.merkleTreeRootSchema.Id)
	assert.Equal(t, "schema4", z.merkleTreeNodeSchema.Id)
}

func TestInitDeploy(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	req := &pb.InitDeployRequest{
		Transaction: &pb.DeployTransactionSpecification{
			TransactionId:         "0x1234",
			ConstructorParamsJson: "bad json",
		},
	}
	_, err := z.InitDeploy(context.Background(), req)
	assert.EqualError(t, err, "PD210005: Failed to validate init deploy parameters. invalid character 'b' looking for beginning of value")

	req.Transaction.ConstructorParamsJson = "{}"
	_, err = z.InitDeploy(context.Background(), req)
	assert.NoError(t, err)
}

func TestPrepareDeploy(t *testing.T) {
	testCases := []struct {
		name                  string
		constructorParamsJson string
		errorMsg              string
		tokenName             string
		circuits              *zetosignerapi.Circuits
		isNonFungible         bool
	}{
		{
			name:                  "Invalid JSON in ConstructorParamsJson",
			constructorParamsJson: "bad json",
			errorMsg:              "PD210006: Failed to validate prepare deploy parameters. invalid character 'b' looking for beginning of value",
		},
		{
			name:                  "Circuit ID Not Found",
			constructorParamsJson: "{}",
			circuits: &zetosignerapi.Circuits{
				"deposit": &zetosignerapi.Circuit{Name: "circuit1"},
			},
			tokenName: "testToken1",
			errorMsg:  "PD210007: Failed to find circuit ID based on the token name. PD210146: No implementation '' is configured for Zeto variant V0",
		},
		{
			name:      "Valid fungible token",
			tokenName: constants.TOKEN_ANON,
			circuits: &zetosignerapi.Circuits{
				"deposit":        &zetosignerapi.Circuit{Name: "circuit-deposit"},
				"withdraw":       &zetosignerapi.Circuit{Name: "circuit-withdraw"},
				"transfer":       &zetosignerapi.Circuit{Name: "circuit-transfer"},
				"transferLocked": &zetosignerapi.Circuit{Name: "circuit-transfer-locked"},
			},
			constructorParamsJson: fmt.Sprintf("{\"tokenName\":\"%s\"}", constants.TOKEN_ANON),
			isNonFungible:         false,
		},
		{
			name:      "Non-fungible token",
			tokenName: constants.TOKEN_NF_ANON,
			circuits: &zetosignerapi.Circuits{
				"deposit":        &zetosignerapi.Circuit{Name: "circuit-deposit"},
				"withdraw":       &zetosignerapi.Circuit{Name: "circuit-withdraw"},
				"transfer":       &zetosignerapi.Circuit{Name: "circuit-transfer"},
				"transferLocked": &zetosignerapi.Circuit{Name: "circuit-transfer-locked"},
			},
			constructorParamsJson: fmt.Sprintf("{\"tokenName\":\"%s\"}", constants.TOKEN_NF_ANON),
			isNonFungible:         true,
		},
		{
			name:      "Non-fungible token with nullifier",
			tokenName: constants.TOKEN_NF_ANON_NULLIFIER,
			circuits: &zetosignerapi.Circuits{
				"deposit":        &zetosignerapi.Circuit{Name: "circuit-deposit"},
				"withdraw":       &zetosignerapi.Circuit{Name: "circuit-withdraw"},
				"transfer":       &zetosignerapi.Circuit{Name: "circuit-transfer"},
				"transferLocked": &zetosignerapi.Circuit{Name: "circuit-transfer-locked"},
			},
			constructorParamsJson: fmt.Sprintf("{\"tokenName\":\"%s\"}", constants.TOKEN_NF_ANON_NULLIFIER),
			isNonFungible:         true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			testCallbacks := &domain.MockDomainCallbacks{}
			z := New(testCallbacks)
			z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{
				DomainContracts: &types.DomainConfigContracts{
					Implementations: []*types.DomainContract{
						{
							Name:     tc.tokenName,
							Circuits: tc.circuits,
						},
					},
				},
			})

			req := &pb.PrepareDeployRequest{
				Transaction: &pb.DeployTransactionSpecification{
					TransactionId:         "0x1234",
					ConstructorParamsJson: tc.constructorParamsJson,
				},
				ResolvedVerifiers: []*pb.ResolvedVerifier{
					{
						Verifier: "Alice",
					},
				},
			}

			res, err := z.PrepareDeploy(t.Context(), req)

			if tc.errorMsg == "" {
				require.NoError(t, err)
				assert.Contains(t, res.Transaction.ParamsJson, fmt.Sprintf("\"tokenName\":\"%s\"", tc.tokenName))
				assert.Contains(t, res.Transaction.ParamsJson, fmt.Sprintf("\"isNonFungible\":%t", tc.isNonFungible))
			} else {
				assert.EqualError(t, err, tc.errorMsg)
			}
		})
	}
}

func resolveTestVariants(t *testing.T, config *types.DomainFactoryConfig) *types.DomainVariants {
	dv, err := config.ResolveVariants(t.Context())
	require.NoError(t, err)
	return dv
}

func TestPrepareDeployVariants(t *testing.T) {
	circuits := func(transfer string) *zetosignerapi.Circuits {
		return &zetosignerapi.Circuits{
			"deposit":        &zetosignerapi.Circuit{Name: "deposit"},
			"withdraw":       &zetosignerapi.Circuit{Name: "withdraw"},
			"transfer":       &zetosignerapi.Circuit{Name: transfer},
			"transferLocked": &zetosignerapi.Circuit{Name: "transfer-locked"},
		}
	}
	z := New(&domain.MockDomainCallbacks{})
	z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{
		Variants: map[string]*types.VariantConfig{
			"V0": {Implementations: []*types.DomainContract{
				{Name: constants.TOKEN_ANON, Circuits: circuits("transfer-v0")},
			}},
			"V1": {Implementations: []*types.DomainContract{
				{Name: constants.TOKEN_ANON, RegisteredName: "Zeto_Anon_V1", Circuits: circuits("transfer-v1")},
			}},
		},
		DefaultVariant: "V1",
	})
	prepareDeploy := func(constructorParamsJson string) (*types.DeployParams, *types.DomainInstanceConfig, error) {
		res, err := z.PrepareDeploy(t.Context(), &pb.PrepareDeployRequest{
			Transaction: &pb.DeployTransactionSpecification{
				TransactionId:         "0x1234",
				ConstructorParamsJson: constructorParamsJson,
			},
			ResolvedVerifiers: []*pb.ResolvedVerifier{{Verifier: "0x74e71b05854ee819cb9397be01c82570a178d019"}},
		})
		if err != nil {
			return nil, nil, err
		}
		var params types.DeployParams
		require.NoError(t, json.Unmarshal([]byte(res.Transaction.ParamsJson), &params))
		instanceConfig, err := types.DecodeDomainInstanceConfig(t.Context(), params.Data)
		require.NoError(t, err)
		return &params, instanceConfig, nil
	}

	params, instanceConfig, err := prepareDeploy(`{"tokenName":"Zeto_Anon"}`)
	require.NoError(t, err)
	assert.Equal(t, "Zeto_Anon_V1", params.TokenName)
	assert.Equal(t, constants.TOKEN_ANON, params.Name)
	assert.Equal(t, types.ZetoVariant_V1, instanceConfig.Variant)
	assert.Equal(t, constants.TOKEN_ANON, instanceConfig.TokenName)
	assert.Equal(t, "transfer-v1", (*instanceConfig.Circuits)["transfer"].Name)

	// uint256 constructor inputs reach the plugin as decimal strings
	params, instanceConfig, err = prepareDeploy(`{"tokenName":"Zeto_Anon","variant":"0"}`)
	require.NoError(t, err)
	assert.Equal(t, constants.TOKEN_ANON, params.TokenName)
	assert.Equal(t, types.ZetoVariant_V0, instanceConfig.Variant)
	assert.Equal(t, "transfer-v0", (*instanceConfig.Circuits)["transfer"].Name)

	_, _, err = prepareDeploy(`{"tokenName":"Zeto_Anon","variant":"5"}`)
	assert.Regexp(t, "PD210007.*PD210145.*V5", err)

	_, _, err = prepareDeploy(`{"tokenName":"Zeto_AnonNullifier","variant":1}`)
	assert.Regexp(t, "PD210007.*PD210146.*Zeto_AnonNullifier.*V1", err)

	z.variants.DefaultVariant = nil
	_, _, err = prepareDeploy(`{"tokenName":"Zeto_Anon"}`)
	assert.Regexp(t, "PD210160", err)
	params, _, err = prepareDeploy(`{"tokenName":"Zeto_Anon","variant":1}`)
	require.NoError(t, err)
	assert.Equal(t, "Zeto_Anon_V1", params.TokenName)
}

func TestInitContract(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	req := &pb.InitContractRequest{
		ContractConfig: []byte("bad config"),
	}
	res, err := z.InitContract(t.Context(), req)
	assert.NoError(t, err) // so we don't block the indexing
	require.False(t, res.Valid)

	conf := types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit":        &zetosignerapi.Circuit{Name: "circuit-deposit"},
			"withdraw":       &zetosignerapi.Circuit{Name: "circuit-withdraw"},
			"transfer":       &zetosignerapi.Circuit{Name: "circuit-transfer"},
			"transferLocked": &zetosignerapi.Circuit{Name: "circuit-transfer-locked"},
		},
		TokenName: "testToken1",
	}
	configJSON, _ := json.Marshal(conf)
	encoded, err := types.DomainInstanceConfigABI.EncodeABIDataJSON(configJSON)
	assert.NoError(t, err)
	req.ContractConfig = encoded
	res, err = z.InitContract(t.Context(), req)
	assert.NoError(t, err)
	require.True(t, res.Valid)
	require.JSONEq(t, `{
		"circuits": {
			"deposit": { "name": "circuit-deposit", "type": "", "usesEncryption": false, "usesKyc":false, "usesNullifiers": false },
			"withdraw": { "name": "circuit-withdraw", "type": "", "usesEncryption": false, "usesKyc":false, "usesNullifiers": false },
			"transfer": { "name": "circuit-transfer", "type": "", "usesEncryption": false, "usesKyc":false, "usesNullifiers": false },
			"transferLocked": { "name": "circuit-transfer-locked", "type": "", "usesEncryption": false, "usesKyc":false, "usesNullifiers": false }
		},
		"tokenName": "testToken1",
		"variant": 0
	}`, res.ContractConfig.ContractConfigJson)

	encoded, err = types.EncodeDomainInstanceConfig(t.Context(), &types.DomainInstanceConfig{
		Circuits:  conf.Circuits,
		TokenName: "testToken1",
		Variant:   types.ZetoVariant_V1,
	})
	require.NoError(t, err)
	req.ContractConfig = encoded
	res, err = z.InitContract(t.Context(), req)
	require.NoError(t, err)
	require.True(t, res.Valid)
	assert.Contains(t, res.ContractConfig.ContractConfigJson, `"variant":1`)

	// A variant this build does not support
	encoded, err = types.EncodeDomainInstanceConfig(t.Context(), &types.DomainInstanceConfig{
		Circuits:  conf.Circuits,
		TokenName: "testToken1",
		Variant:   types.ZetoVariant(9),
	})
	require.NoError(t, err)
	req.ContractConfig = encoded
	res, err = z.InitContract(t.Context(), req)
	require.NoError(t, err)
	require.False(t, res.Valid)
}

func TestInitTransaction(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{})
	req := &pb.InitTransactionRequest{
		Transaction: &pb.TransactionSpecification{
			TransactionId:      "0x1234",
			FunctionAbiJson:    "bad json",
			FunctionParamsJson: "bad json",
			ContractInfo: &pb.ContractInfo{
				ContractConfigJson: `{!!! bad`,
			},
		},
	}
	_, err := z.InitTransaction(t.Context(), req)
	assert.ErrorContains(t, err, "PD210008")

	req.Transaction.FunctionAbiJson = "{\"type\":\"function\",\"name\":\"test\"}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.ErrorContains(t, err, "PD210008")

	req.Transaction.FunctionAbiJson = "{\"type\":\"function\",\"name\":\"test\"}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.ErrorContains(t, err, "PD210008")

	conf := types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit": &zetosignerapi.Circuit{Name: "circuit-deposit"},
		},
		TokenName: "testToken1",
	}
	configJSON, err := json.Marshal(conf)
	assert.NoError(t, err)
	req.Transaction.ContractInfo.ContractConfigJson = string(configJSON)
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210014: Unknown function: test")

	req.Transaction.FunctionAbiJson = "{\"type\":\"function\",\"name\":\"mint\"}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210015: Failed to validate function params. invalid character 'b' looking for beginning of value")

	req.Transaction.FunctionParamsJson = "{}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210015: Failed to validate function params. PD210024: No transfer parameters provided")

	req.Transaction.FunctionParamsJson = "{\"mints\":[{}]}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210015: Failed to validate function params. PD210025: Parameter 'to' is required (index=0)")

	req.Transaction.FunctionParamsJson = "{\"mints\":[{\"to\":\"Alice\"}]}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210015: Failed to validate function params. PD210026: Parameter 'amount' is required (index=0)")

	req.Transaction.FunctionParamsJson = "{\"mints\":[{\"to\":\"Alice\",\"amount\":\"0\"}]}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210015: Failed to validate function params. PD210027: Parameter 'amount' must be in the range (0, 2^100) (index=0)")

	req.Transaction.FunctionParamsJson = "{\"mints\":[{\"to\":\"Alice\",\"amount\":\"10\"}]}"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210016: Unexpected signature for function 'mint': expected='function mint(TransferParam[] memory mints) external { }; struct TransferParam { string to; uint256 amount; bytes data; }', actual=''")

	req.Transaction.FunctionSignature = "function mint(TransferParam[] memory mints) external { }; struct TransferParam { string to; uint256 amount; bytes data; }"
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210017: Failed to decode contract address. bad address - must be 20 bytes (len=0)")

	req.Transaction.ContractInfo.ContractAddress = "0x1234567890123456789012345678901234567890"
	res, err := z.InitTransaction(t.Context(), req)
	assert.NoError(t, err)
	assert.Equal(t, "Alice", res.RequiredVerifiers[0].Lookup)

	conf.Variant = types.ZetoVariant_V1
	configJSON, err = json.Marshal(conf)
	require.NoError(t, err)
	req.Transaction.ContractInfo.ContractConfigJson = string(configJSON)
	_, err = z.InitTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210008: Failed to validate init transaction spec. PD210145: Zeto variant V1 is not configured on this node")
}

func TestAssembleTransaction(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{})
	z.name = "z1"
	z.coinSchema = &pb.StateSchema{
		Id: "coin",
	}
	z.dataSchema = &pb.StateSchema{
		Id: "data",
	}

	assert.Equal(t, "z1", z.Name())
	assert.Equal(t, "coin", z.CoinSchemaID())

	req := &pb.AssembleTransactionRequest{
		Transaction: &pb.TransactionSpecification{
			TransactionId:      "0x1234",
			FunctionAbiJson:    "{\"type\":\"function\",\"name\":\"mint\"}",
			FunctionParamsJson: "{\"mints\":[{\"to\":\"Alice\",\"amount\":\"10\"}]}",
			ContractInfo: &pb.ContractInfo{
				ContractAddress: "0x1234567890123456789012345678901234567890",
			},
		},
		ResolvedVerifiers: []*pb.ResolvedVerifier{
			{
				Lookup:       "Alice",
				Verifier:     "0x7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025",
				Algorithm:    z.getAlgoZetoSnarkBJJ(),
				VerifierType: zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
			},
		},
	}
	_, err := z.AssembleTransaction(t.Context(), req)
	assert.ErrorContains(t, err, "PD210009")

	req.Transaction.FunctionSignature = "function mint(TransferParam[] memory mints) external { }; struct TransferParam { string to; uint256 amount; bytes data; }"
	conf := types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit": &zetosignerapi.Circuit{Name: "circuit-deposit"},
		},
		TokenName: "testToken1",
	}
	req.Transaction.ContractInfo.ContractConfigJson = pldtypes.JSONString(conf).Pretty()
	_, err = z.AssembleTransaction(t.Context(), req)
	assert.NoError(t, err)
}

func TestEndorseTransaction(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{})
	req := &pb.EndorseTransactionRequest{
		Transaction: &pb.TransactionSpecification{
			TransactionId:      "0x1234",
			FunctionParamsJson: "{\"mints\":[{\"to\":\"Alice\",\"amount\":\"10\"}]}",
			ContractInfo: &pb.ContractInfo{
				ContractAddress: "0x1234567890123456789012345678901234567890",
			},
		},
	}
	_, err := z.EndorseTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210010: Failed to validate endorse transaction spec. PD210012: Failed to unmarshal function abi json. unexpected end of JSON input")

	req.Transaction.FunctionAbiJson = "{\"type\":\"function\",\"name\":\"mint\"}"
	req.Transaction.FunctionSignature = "function mint(TransferParam[] memory mints) external { }; struct TransferParam { string to; uint256 amount; bytes data; }"
	conf := types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit": &zetosignerapi.Circuit{Name: "circuit-deposit"},
		},
		TokenName: "testToken1",
	}
	req.Transaction.ContractInfo.ContractConfigJson = pldtypes.JSONString(conf).Pretty()
	_, err = z.EndorseTransaction(t.Context(), req)
	assert.NoError(t, err)
}

func TestPrepareTransaction(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.variants = resolveTestVariants(t, &types.DomainFactoryConfig{
		DomainContracts: &types.DomainConfigContracts{
			Implementations: []*types.DomainContract{
				{
					Name: "testToken1",
					Circuits: &zetosignerapi.Circuits{
						"deposit": &zetosignerapi.Circuit{Name: "circuit-deposit"},
					},
				},
			},
		},
	})
	req := &pb.PrepareTransactionRequest{
		Transaction: &pb.TransactionSpecification{
			TransactionId:      pldtypes.RandBytes32().String(),
			FunctionParamsJson: "{\"mints\":[{\"to\":\"Alice\",\"amount\":\"10\"}]}",
			ContractInfo: &pb.ContractInfo{
				ContractAddress: "0x1234567890123456789012345678901234567890",
			},
		},
		OutputStates: []*pb.EndorsableState{
			{
				StateDataJson: "{\"salt\":\"0x042fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec\",\"owner\":\"0x7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025\",\"amount\":\"0x0f\",\"hash\":\"0x303eb034d22aacc5dff09647928d757017a35e64e696d48609a250a6505e5d5f\"}",
			},
		},
	}
	_, err := z.PrepareTransaction(t.Context(), req)
	assert.EqualError(t, err, "PD210011: Failed to validate prepare transaction spec. PD210012: Failed to unmarshal function abi json. unexpected end of JSON input")

	req.Transaction.FunctionAbiJson = "{\"type\":\"function\",\"name\":\"mint\"}"
	req.Transaction.FunctionSignature = "function mint(TransferParam[] memory mints) external { }; struct TransferParam { string to; uint256 amount; bytes data; }"
	conf := types.DomainInstanceConfig{
		Circuits: &zetosignerapi.Circuits{
			"deposit": &zetosignerapi.Circuit{Name: "circuit-deposit"},
		},
		TokenName: "testToken1",
	}
	req.Transaction.ContractInfo.ContractConfigJson = pldtypes.JSONString(conf).Pretty()
	_, err = z.PrepareTransaction(t.Context(), req)
	assert.NoError(t, err)
}

func newTestZeto() (*Zeto, *domain.MockDomainCallbacks) {
	testCallbacks := &domain.MockDomainCallbacks{
		MockFindAvailableStates: func(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
			return &pb.FindAvailableStatesResponse{}, nil
		},
	}
	z := New(testCallbacks)
	z.name = "z1"
	z.coinSchema = &pb.StateSchema{
		Id: "coin",
	}
	z.merkleTreeRootSchema = &pb.StateSchema{
		Id: "merkle_tree_root",
	}
	z.merkleTreeNodeSchema = &pb.StateSchema{
		Id: "merkle_tree_node",
	}
	z.dataSchema = &pb.StateSchema{
		Id: "data",
	}
	z.nftSchema = &pb.StateSchema{
		Id: "nft",
	}
	return z, testCallbacks
}

// zetoEventSignature returns the signature of an event the domain handles.
func zetoEventSignature(kind zetoEvent) string {
	for sig, k := range zetoEventsBySignature {
		if k == kind {
			return sig
		}
	}
	panic(fmt.Sprintf("no signature for event kind %d", kind))
}

// Every event the domain handles has a single signature across the supported variants' ABIs. This is a tripwire for
// new variants: if one changes a handled event's parameters, its handler decodes a fixed struct and could misread the
// new shape without an error, so the change needs a decision (see zetoEventsBySignature) before this test is updated.
func TestZetoEventsBySignature(t *testing.T) {
	signatures := map[zetoEvent][]string{}
	for sig, kind := range zetoEventsBySignature {
		assert.NotEmpty(t, sig)
		signatures[kind] = append(signatures[kind], sig)
	}
	for name, kind := range zetoEventsByName {
		assert.Len(t, signatures[kind], 1, "%s has several signatures across the supported Zeto variants: check that its "+
			"handler decodes each of them correctly, or add a kind and handler for the new one, before relaxing this test. "+
			"Signatures: %v", name, signatures[kind])
	}
	assert.Len(t, signatures, len(zetoEventsByName))

	// the map covers every supported variant, so a handled event declared by any of them is dispatched
	for _, variant := range types.SupportedZetoVariants {
		for _, entry := range zetoEventABISet(variant) {
			if _, handled := zetoEventsByName[entry.Name]; handled && entry.Type == abi.Event {
				assert.Contains(t, zetoEventsBySignature, entry.SolString(), "%s of variant %s", entry.Name, variant)
			}
		}
	}

	// events the domain does not handle are not mapped, so they fall through HandleEventBatch's switch
	var burnSignature string
	for _, entry := range zetoEventABISet(types.ZetoVariant_V1) {
		if entry.Type == abi.Event && entry.Name == "UTXOBurn" {
			burnSignature = entry.SolString()
		}
	}
	require.NotEmpty(t, burnSignature)
	assert.Equal(t, zetoEventUnknown, zetoEventsBySignature[burnSignature])
}

func TestHandleEventBatch(t *testing.T) {
	z, testCallbacks := newTestZeto()
	testCallbacks.MockFindAvailableStates = func(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
		return nil, errors.New("find merkle tree root error")
	}
	ctx := context.Background()
	req := &pb.HandleEventBatchRequest{
		Events: []*pb.OnChainEvent{
			{
				DataJson:          "bad data",
				SoliditySignature: zetoEventSignature(zetoEventMint),
			},
		},
		ContractInfo: &pb.ContractInfo{
			ContractConfigJson: `{!!! bad config`,
		},
	}
	_, err := z.HandleEventBatch(ctx, req)
	assert.ErrorContains(t, err, "PD210018")

	req.ContractInfo.ContractConfigJson = pldtypes.JSONString(map[string]interface{}{
		"circuitId": "anon_nullifier",
		"tokenName": "Zeto_AnonNullifier",
	}).Pretty()
	req.ContractInfo.ContractAddress = "0x1234"
	_, err = z.HandleEventBatch(ctx, req)
	assert.ErrorContains(t, err, "PD210017: Failed to decode contract address. bad address - must be 20 bytes (len=2)")

	req.ContractInfo.ContractAddress = "0x1234567890123456789012345678901234567890"
	_, err = z.HandleEventBatch(ctx, req)
	assert.EqualError(t, err, "PD210019: Failed to create Merkle tree spec for smt_Zeto_AnonNullifier_0x1234567890123456789012345678901234567890: find merkle tree root error")

	testCallbacks.MockFindAvailableStates = func(ctx context.Context, req *pb.FindAvailableStatesRequest) (*pb.FindAvailableStatesResponse, error) {
		return &pb.FindAvailableStatesResponse{}, nil
	}
	res1, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res1.TransactionsComplete, 0)

	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventTransfer)
	res2, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res2.TransactionsComplete, 0)

	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventTransferWithEnc)
	res3, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res3.TransactionsComplete, 0)

	encodedData, err := zetocommon.EncodeTransactionData(ctx, &prototk.TransactionSpecification{
		TransactionId: "0x30e43028afbb41d6887444f4c2b4ed6d00000000000000000000000000000000",
	}, nil)
	require.NoError(t, err)

	data, _ := json.Marshal(map[string]any{
		"data":      encodedData,
		"outputs":   []string{"0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"},
		"submitter": "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	req.Events[0].DataJson = string(data)
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventMint)
	_, err = z.HandleEventBatch(ctx, req)
	assert.ErrorContains(t, err, "PD210020: Failed to handle events (failures=1). [0]PD210061: Failed to update merkle tree for the UTXOMint event. PD021205: Failed to create new node index from hash. 0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")

	data, _ = json.Marshal(map[string]any{
		"data":      encodedData,
		"outputs":   []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"submitter": "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	req.Events[0].DataJson = string(data)
	res4, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res4.TransactionsComplete, 1)
	assert.Len(t, res4.NewStates, 2)

	data, _ = json.Marshal(map[string]any{
		"data":      encodedData,
		"outputs":   []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"submitter": "0x74e71b05854ee819cb9397be01c82570a178d019",
	})
	req.Events[0].DataJson = string(data)
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventWithdraw)
	_, err = z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)

	lockData, _ := json.Marshal(map[string]any{
		"data":          encodedData,
		"inputs":        []string{"100"},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"lockedOutputs": []string{"200"},
	})
	req.Events[0].DataJson = string(lockData)
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventLocked)
	res5, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res5.TransactionsComplete, 1)
	assert.NotEmpty(t, res5.NewStates)

	req.ContractInfo.ContractConfigJson = pldtypes.JSONString(map[string]interface{}{
		"circuitId": "anon_nullifier_kyc_transfer",
		"tokenName": "Zeto_AnonNullifierKyc",
	}).Pretty()
	identityData, _ := json.Marshal(map[string]any{
		"data":      encodedData,
		"publicKey": []string{"7980718117603030807695495350922077879582656644717071592146865497574198464252", "7980718117603030807695495350922077879582656644717071592146865497574198464251"},
	})
	req.Events[0].DataJson = string(identityData)
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventIdentityRegistered)
	res6, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res6.TransactionsComplete, 0)

	z.lockInfoSchema = &pb.StateSchema{Id: "lock_info"}
	lockID := pldtypes.MustParseBytes32("0xccdd000000000000000000000000000000000000000000000000000000000002")
	lockCreated, _ := json.Marshal(map[string]any{
		"txId":          "0xaabb000000000000000000000000000000000000000000000000000000000001",
		"lockId":        lockID.HexString0xPrefix(),
		"owner":         "0x74e71b05854ee819cb9397be01c82570a178d019",
		"inputs":        []string{"100"},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"lockedOutputs": []string{"200"},
		"proof":         "0x",
		"data":          encodedData,
	})
	req.Events = []*pb.OnChainEvent{{
		DataJson: string(lockCreated), SoliditySignature: zetoEventSignature(zetoEventLockCreated),
	}}
	res7, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res7.SpentStates, 1)
	assert.Len(t, res7.ConfirmedStates, 3)

	lockSpent, _ := json.Marshal(map[string]any{
		"txId":          "0xaabb000000000000000000000000000000000000000000000000000000000001",
		"lockId":        lockID.HexString0xPrefix(),
		"spender":       "0x74e71b05854ee819cb9397be01c82570a178d019",
		"lockedInputs":  []string{"300"},
		"lockedOutputs": []string{},
		"outputs":       []string{"7980718117603030807695495350922077879582656644717071592146865497574198464253"},
		"proof":         "0x",
		"data":          encodedData,
	})
	req.Events[0].DataJson = string(lockSpent)
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventLockSpent)
	res8, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res8.TransactionsComplete, 1)

	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventLockCancelled)
	res9, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res9.TransactionsComplete, 1)

	req.Events[0].DataJson = "not json"
	req.Events[0].SoliditySignature = zetoEventSignature(zetoEventLockCreated)
	res10, err := z.HandleEventBatch(ctx, req)
	assert.NoError(t, err)
	assert.Empty(t, res10.SpentStates)
}

func TestGetVerifier(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.name = "z1"
	z.coinSchema = &pb.StateSchema{
		Id: "coin",
	}
	snarkProver, err := zetosigner.NewSnarkProver(&zetosignerapi.SnarkProverConfig{})
	assert.NoError(t, err)
	z.snarkProver = snarkProver
	req := &pb.GetVerifierRequest{
		Algorithm: "bad algo",
	}
	_, err = z.GetVerifier(context.Background(), req)
	assert.ErrorContains(t, err, "Failed to get verifier. PD210088: 'bad algo' does not match supported algorithm")

	bytes, err := hex.DecodeString("7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025")
	assert.NoError(t, err)
	req = &pb.GetVerifierRequest{
		Algorithm:    z.getAlgoZetoSnarkBJJ(),
		VerifierType: zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
		PrivateKey:   bytes,
	}
	res, err := z.GetVerifier(context.Background(), req)
	assert.NoError(t, err)
	assert.Equal(t, "0x7045538ed4083e2cffffca1e98783aa97103226d1c44f3a54e11455822469e20", res.Verifier)
}

func TestSign(t *testing.T) {
	testCallbacks := &domain.MockDomainCallbacks{}
	z := New(testCallbacks)
	z.name = "z1"
	z.coinSchema = &pb.StateSchema{
		Id: "coin",
	}
	snarkProver := signer.NewTestProver(t)
	z.snarkProver = snarkProver

	req := &pb.SignRequest{
		PayloadType: "bad payload",
	}
	_, err := z.Sign(context.Background(), req)
	assert.ErrorContains(t, err, "PD210103: Sign payload type 'bad payload' not recognized")

	req = &pb.SignRequest{
		PayloadType: "domain:zeto:snark",
		Algorithm:   "bad algo",
	}
	_, err = z.Sign(context.Background(), req)
	assert.ErrorContains(t, err, "PD210023: Failed to sign. PD210088: 'bad algo' does not match supported algorithm")

	alice := signercommon.NewTestKeypair()
	bob := signercommon.NewTestKeypair()

	inputValues := []*big.Int{big.NewInt(30), big.NewInt(40)}
	outputValues := []*big.Int{big.NewInt(32), big.NewInt(38)}

	salt1 := crypto.NewSalt()
	input1, _ := poseidon.Hash([]*big.Int{inputValues[0], salt1, alice.PublicKey.X, alice.PublicKey.Y})
	salt2 := crypto.NewSalt()
	input2, _ := poseidon.Hash([]*big.Int{inputValues[1], salt2, alice.PublicKey.X, alice.PublicKey.Y})
	inputCommitments := []string{input1.Text(16), input2.Text(16)}

	inputValueInts := []string{inputValues[0].Text(10), inputValues[1].Text(10)}
	inputSalts := []string{salt1.Text(16), salt2.Text(16)}
	outputValueInts := []string{outputValues[0].Text(10), outputValues[1].Text(10)}

	alicePubKey := zetosigner.EncodeBabyJubJubPublicKey(alice.PublicKey)
	bobPubKey := zetosigner.EncodeBabyJubJubPublicKey(bob.PublicKey)
	s := protoz.TokenSecrets_Fungible{
		InputValues:  inputValueInts,
		OutputValues: outputValueInts,
	}
	bytes, err := json.Marshal(&s)
	require.NoError(t, err)

	provingReq := protoz.ProvingRequest{
		Circuit: &protoz.Circuit{
			Name:           "anon",
			Type:           "transfer",
			UsesNullifiers: false,
			UsesEncryption: false,
		},
		Common: &protoz.ProvingRequestCommon{
			InputCommitments: inputCommitments,
			InputSalts:       inputSalts,
			InputOwner:       "alice/key0",
			OutputSalts:      []string{crypto.NewSalt().Text(16), crypto.NewSalt().Text(16)},
			OutputOwners:     []string{bobPubKey, alicePubKey},
			TokenType:        protoz.TokenType_fungible,
			TokenSecrets:     bytes,
		},
	}
	payload, err := proto.Marshal(&provingReq)
	require.NoError(t, err)
	req = &pb.SignRequest{
		Algorithm:   z.getAlgoZetoSnarkBJJ(),
		PayloadType: "domain:zeto:snark",
		PrivateKey:  bytes,
		Payload:     payload,
	}
	res, err := z.Sign(context.Background(), req)
	require.NoError(t, err)
	assert.Len(t, res.Payload, 36)

	// Test with nullifiers
	salt := crypto.NewSalt()
	fakeCoin := types.ZetoCoin{
		Salt:   (*pldtypes.HexUint256)(salt),
		Owner:  pldtypes.MustParseHexBytes(alicePubKey),
		Amount: pldtypes.Int64ToInt256(12345),
	}
	req = &pb.SignRequest{
		Algorithm:   z.getAlgoZetoSnarkBJJ(),
		PayloadType: "domain:zeto:nullifier",
		PrivateKey:  bytes,
		Payload:     pldtypes.JSONString(fakeCoin),
	}
	res, err = z.Sign(context.Background(), req)
	assert.NoError(t, err)
	assert.Len(t, res.Payload, 32)
}

func TestCalculateStateNullifier(t *testing.T) {
	ctx := context.Background()
	sk := big.NewInt(123456789)
	salt := crypto.NewSalt()

	coin := types.ZetoCoin{Salt: (*pldtypes.HexUint256)(salt), Amount: pldtypes.Int64ToInt256(12345)}
	n, err := calculateStateNullifier(ctx, []byte(pldtypes.JSONString(coin)), sk)
	require.NoError(t, err)
	expected, err := signercommon.CalculateNullifier(big.NewInt(12345), salt, sk)
	require.NoError(t, err)
	assert.Equal(t, expected, n)

	// a non-fungible token is hashed with its token ID and URI, as the nf_anon_nullifier circuits check
	nft := types.ZetoNFToken{Salt: (*pldtypes.HexUint256)(salt), URI: "https://example.com/1", TokenID: pldtypes.MustParseHexUint256("0x42")}
	n, err = calculateStateNullifier(ctx, []byte(pldtypes.JSONString(nft)), sk)
	require.NoError(t, err)
	uriHash, err := utxo.HashTokenUri(nft.URI)
	require.NoError(t, err)
	expected, err = signercommon.CalculateNonFungibleNullifier(big.NewInt(0x42), uriHash, salt, sk)
	require.NoError(t, err)
	assert.Equal(t, expected, n)

	_, err = calculateStateNullifier(ctx, []byte(`{"tokenID":"0x42"}`), sk)
	assert.ErrorContains(t, err, "PD210170")

	_, err = calculateStateNullifier(ctx, []byte(`not json`), sk)
	assert.Error(t, err)
}

func TestValidateStateHashes(t *testing.T) {
	z, _ := newTestZeto()
	ctx := context.Background()
	req := &pb.ValidateStateHashesRequest{
		States: []*pb.EndorsableState{
			{
				SchemaId:      "coin",
				StateDataJson: "bad json",
			},
		},
	}
	_, err := z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210087: Failed to unmarshal state data. invalid character 'b' looking for beginning of value")

	req.States[0].StateDataJson = "{\"salt\":\"0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff\",\"owner\":\"0x7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025\",\"amount\":\"0x0f\"}"
	_, err = z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210048: Failed to create Poseidon hash for an output coin. inputs values not inside Finite Field")

	req.States[0].StateDataJson = "{\"salt\":\"0x042fac32983b19d76425cc54dd80e8a198f5d477c6a327cb286eb81a0c2b95ec\",\"owner\":\"0x7cdd539f3ed6c283494f47d8481f84308a6d7043087fb6711c9f1df04e2b8025\",\"amount\":\"0x0f\"}"
	res, err := z.ValidateStateHashes(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res.StateIds, 1)

	req.States[0].Id = "0x1234"
	_, err = z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210086: State hash mismatch (hashed vs. received): 0x303eb034d22aacc5dff09647928d757017a35e64e696d48609a250a6505e5d5f != 0x1234")

	req.States[0].Id = "0x303eb034d22aacc5dff09647928d757017a35e64e696d48609a250a6505e5d5f"
	res, err = z.ValidateStateHashes(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res.StateIds, 1)
}

func TestValidateStateHashesDataState(t *testing.T) {
	z, _ := newTestZeto()
	ctx := context.Background()

	req := &pb.ValidateStateHashesRequest{
		States: []*pb.EndorsableState{
			{
				SchemaId:      z.DataSchemaID(),
				StateDataJson: "bad json",
			},
		},
	}
	_, err := z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210087: Failed to unmarshal state data. invalid character 'b' looking for beginning of value")

	// Test case: Valid data state with no ID
	req.States[0].StateDataJson = `{
		"salt": "0x1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef",
		"data": "0xabcdef"
	}`
	res, err := z.ValidateStateHashes(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res.StateIds, 1)

	// Test case: State hash mismatch
	req.States[0].Id = "0x1234"
	_, err = z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210086: State hash mismatch (hashed vs. received)")

	// Test case: Matching state hash
	req.States[0].Id = "0x90a5df696783c409e262a20766584d6c90faf92c2851eed119d8b56704b90335"
	res, err = z.ValidateStateHashes(ctx, req)
	assert.NoError(t, err)
	assert.Len(t, res.StateIds, 1)
}

func TestValidateStateHashesNFTState(t *testing.T) {
	z, _ := newTestZeto()
	ctx := t.Context()

	req := &pb.ValidateStateHashesRequest{
		States: []*pb.EndorsableState{
			{
				SchemaId:      z.NFTSchemaID(),
				StateDataJson: "bad json",
			},
		},
	}
	_, err := z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210087")

	privateKey := babyjub.NewRandPrivKey()
	token := types.NewZetoNFToken((*pldtypes.HexUint256)(big.NewInt(456)), "https://example.com", privateKey.Public(), big.NewInt(123))
	tokenJSON, err := json.Marshal(token)
	require.NoError(t, err)
	hash, err := token.Hash(ctx)
	require.NoError(t, err)
	expectedID := "0x" + zetocommon.HexUint256To32ByteHexString(hash)

	req.States[0].StateDataJson = string(tokenJSON)
	res, err := z.ValidateStateHashes(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, []string{expectedID}, res.StateIds)

	req.States[0].Id = "0x1234"
	_, err = z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210086")

	req.States[0].Id = expectedID
	res, err = z.ValidateStateHashes(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, []string{expectedID}, res.StateIds)

	req.States[0].Id = ""
	req.States[0].StateDataJson = `{"tokenID":"0x01"}`
	_, err = z.ValidateStateHashes(ctx, req)
	assert.ErrorContains(t, err, "PD210112")
}

func TestGetHandler(t *testing.T) {
	z := &Zeto{
		name: "test1",
	}

	tests := []struct {
		name        string
		action      string
		tokenName   string
		variant     types.ZetoVariant
		expectedNil bool
	}{
		// Tests for TOKEN_ANON
		{"Valid mint handler for TOKEN_ANON", "mint", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Valid transfer handler for TOKEN_ANON", "transfer", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Valid transferLocked handler for TOKEN_ANON", "transferLocked", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Valid lock handler for TOKEN_ANON", "lock", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Valid deposit handler for TOKEN_ANON", "deposit", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Valid withdraw handler for TOKEN_ANON", "withdraw", constants.TOKEN_ANON, types.ZetoVariant_V0, false},
		{"Invalid handler for TOKEN_ANON", "bad", constants.TOKEN_ANON, types.ZetoVariant_V0, true},
		{"V1 createTransferLock handler for TOKEN_ANON", types.METHOD_CREATE_TRANSFER_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V1, false},
		{"V1 spendLock handler for TOKEN_ANON", types.METHOD_SPEND_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V1, false},
		{"V1 cancelLock handler for TOKEN_ANON", types.METHOD_CANCEL_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V1, false},
		{"V0 createTransferLock nil for TOKEN_ANON", types.METHOD_CREATE_TRANSFER_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V0, true},
		{"V0 spendLock nil for TOKEN_ANON", types.METHOD_SPEND_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V0, true},
		{"V0 cancelLock nil for TOKEN_ANON", types.METHOD_CANCEL_LOCK, constants.TOKEN_ANON, types.ZetoVariant_V0, true},
		{"V1 lock nil for TOKEN_ANON", "lock", constants.TOKEN_ANON, types.ZetoVariant_V1, true},
		{"V1 transferLocked nil for TOKEN_ANON", "transferLocked", constants.TOKEN_ANON, types.ZetoVariant_V1, true},

		// Tests for TOKEN_NF_ANON
		{"Valid mint handler for TOKEN_NF_ANON", "mint", constants.TOKEN_NF_ANON, types.ZetoVariant_V0, false},
		{"Valid transfer handler for TOKEN_NF_ANON", "transfer", constants.TOKEN_NF_ANON, types.ZetoVariant_V0, false},
		{"Invalid handler for TOKEN_NF_ANON", "bad", constants.TOKEN_NF_ANON, types.ZetoVariant_V0, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := z.GetHandler(tt.action, tt.tokenName, tt.variant)
			if tt.expectedNil {
				assert.Nil(t, handler)
			} else {
				assert.NotNil(t, handler)
			}
		})
	}
}

func TestGetCallHandler(t *testing.T) {
	z := &Zeto{
		name: "test1",
	}

	tests := []struct {
		name        string
		action      string
		tokenName   string
		expectedNil bool
	}{
		{"Valid call handler for TOKEN_ANON", "balanceOf", constants.TOKEN_ANON, false},
		{"Invalid call handler for TOKEN_ANON", "bad", constants.TOKEN_ANON, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := z.GetCallHandler(tt.action, tt.tokenName)
			if tt.expectedNil {
				assert.Nil(t, handler)
			} else {
				assert.NotNil(t, handler)
			}
		})
	}
}

func TestIsBaseLedgerRevertRetryable(t *testing.T) {
	z := &Zeto{}
	res, err := z.IsBaseLedgerRevertRetryable(context.Background(), nil)
	assert.NoError(t, err)
	assert.True(t, res.Retryable)
}

func TestUnimplementedMethods(t *testing.T) {
	z := &Zeto{}
	_, err := z.ConfigurePrivacyGroup(context.Background(), nil)
	assert.ErrorContains(t, err, "PD210085: Not implemented")
	_, err = z.InitPrivacyGroup(context.Background(), nil)
	assert.ErrorContains(t, err, "PD210085: Not implemented")
	_, err = z.WrapPrivacyGroupEVMTX(context.Background(), nil)
	assert.ErrorContains(t, err, "PD210085: Not implemented")
	_, err = z.InvokeRPC(context.Background(), nil)
	assert.ErrorContains(t, err, "PD210085: Not implemented")
}

func TestGetStateSchemas(t *testing.T) {
	schemas, err := types.GetStateSchemas()
	assert.NoError(t, err)
	assert.Len(t, schemas, 6)
}
