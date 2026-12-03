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

package nonfungible

import (
	"context"
	"encoding/json"
	"math/big"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/pldmsgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	zetosmt "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/smt"
	corepb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/plugintk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	pb "github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/smt"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/node"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	"google.golang.org/protobuf/proto"
)

var _ types.DomainHandler = &transferHandler{}

type transferHandler struct {
	baseHandler
	callbacks            plugintk.DomainCallbacks
	nftSchema            *pb.StateSchema
	merkleTreeRootSchema *prototk.StateSchema
	merkleTreeNodeSchema *prototk.StateSchema
}

var transferABI = &abi.Entry{
	Type: abi.Function,
	Name: types.METHOD_TRANSFER,
	Inputs: abi.ParameterArray{
		{Name: "input", Type: "uint256"},
		{Name: "output", Type: "uint256"},
		{Name: "proof", Type: "tuple", InternalType: "struct Commonlib.Proof", Components: common.ProofComponents},
		{Name: "data", Type: "bytes"},
	},
}

// transferOnchainPackedABI is the transfer shape of zeto-contracts ~v0.5.x (V1 variant onwards), where the
// Groth16 proof is passed as a single ABI-encoded `bytes proof` instead of the discrete Commonlib.Proof tuple.
var transferOnchainPackedABI = &abi.Entry{
	Type: abi.Function,
	Name: types.METHOD_TRANSFER,
	Inputs: abi.ParameterArray{
		{Name: "input", Type: "uint256"},
		{Name: "output", Type: "uint256"},
		{Name: "proof", Type: "bytes"},
		{Name: "data", Type: "bytes"},
	},
}

// transferABINullifiers is the transfer shape of the zeto-contracts ~v0.2.x nullifier token (V0 variant), which
// spends the token by its nullifier and carries the Merkle root and proof tuple as discrete parameters.
var transferABINullifiers = &abi.Entry{
	Type: abi.Function,
	Name: types.METHOD_TRANSFER,
	Inputs: abi.ParameterArray{
		{Name: "nullifier", Type: "uint256"},
		{Name: "output", Type: "uint256"},
		{Name: "root", Type: "uint256"},
		{Name: "proof", Type: "tuple", InternalType: "struct Commonlib.Proof", Components: common.ProofComponents},
		{Name: "data", Type: "bytes"},
	},
}

func NewTransferHandler(name string, callbacks plugintk.DomainCallbacks, nftSchema, merkleTreeRootSchema, merkleTreeNodeSchema *pb.StateSchema) *transferHandler {
	return &transferHandler{
		baseHandler: baseHandler{
			name: name,
		},
		callbacks:            callbacks,
		nftSchema:            nftSchema,
		merkleTreeRootSchema: merkleTreeRootSchema,
		merkleTreeNodeSchema: merkleTreeNodeSchema,
	}
}

func (h *transferHandler) ValidateParams(ctx context.Context, config *types.DomainInstanceConfig, params string) (interface{}, error) {
	var transferParams types.NonFungibleTransferParams
	if err := json.Unmarshal([]byte(params), &transferParams); err != nil {
		return nil, err
	}

	if err := validateTransferParams(ctx, transferParams.Transfers); err != nil {
		return nil, err
	}

	return transferParams.Transfers, nil
}

func (h *transferHandler) Init(ctx context.Context, tx *types.ParsedTransaction, req *pb.InitTransactionRequest) (*pb.InitTransactionResponse, error) {
	params := tx.Params.([]*types.NonFungibleTransferParamEntry)

	res := &pb.InitTransactionResponse{
		RequiredVerifiers: []*pb.ResolveVerifierRequest{
			{
				Lookup:       tx.Transaction.From,
				Algorithm:    h.getAlgoZetoSnarkBJJ(),
				VerifierType: zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
			},
		},
	}
	for _, param := range params {
		res.RequiredVerifiers = append(res.RequiredVerifiers, &pb.ResolveVerifierRequest{
			Lookup:       param.To,
			Algorithm:    h.getAlgoZetoSnarkBJJ(),
			VerifierType: zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
		})
	}

	return res, nil
}

func (h *transferHandler) Assemble(ctx context.Context, tx *types.ParsedTransaction, req *pb.AssembleTransactionRequest) (*pb.AssembleTransactionResponse, error) {
	params := tx.Params.([]*types.NonFungibleTransferParamEntry)

	resolvedSender := findVerifierFunc(tx.Transaction.From, h.getAlgoZetoSnarkBJJ(), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X, req.ResolvedVerifiers)
	if resolvedSender == nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorResolveVerifier, tx.Transaction.From)
	}

	useNullifiers := common.IsNullifiersToken(tx.DomainConfig.TokenName)
	inputTokens, inputStates, err := prepareInputsForTransfer(ctx, h.callbacks, h.nftSchema, useNullifiers, req.StateQueryContext, resolvedSender.Verifier, params)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorPrepTxInputs, err)
	}
	outputTokens, outputStates, err := prepareOutputsForTransfer(ctx, useNullifiers, params, req.ResolvedVerifiers, h.nftSchema, h.name)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorPrepTxOutputs, err)
	}

	contractAddress, err := pldtypes.ParseEthAddress(req.Transaction.ContractInfo.ContractAddress)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorDecodeContractAddress, err)
	}
	circuit, err := tx.DomainConfig.Circuit(ctx, types.METHOD_TRANSFER)
	if err != nil {
		return nil, err
	}
	payloadBytes, err := h.formatProvingRequest(ctx, inputTokens, outputTokens, circuit, tx.DomainConfig.TokenName, req.StateQueryContext, contractAddress)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorFormatProvingReq, err)
	}

	return &pb.AssembleTransactionResponse{
		AssemblyResult: pb.AssembleTransactionResponse_OK,
		AssembledTransaction: &pb.AssembledTransaction{
			InputStates:  inputStates,
			OutputStates: outputStates,
		},
		AttestationPlan: []*pb.AttestationRequest{
			{
				Name:            "sender",
				AttestationType: pb.AttestationType_SIGN,
				Algorithm:       h.getAlgoZetoSnarkBJJ(),
				VerifierType:    zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
				PayloadType:     zetosignerapi.PAYLOAD_DOMAIN_ZETO_SNARK,
				Payload:         payloadBytes,
				Parties:         []string{tx.Transaction.From},
			},
		},
	}, nil
}

func (h *transferHandler) Endorse(ctx context.Context, tx *types.ParsedTransaction, req *pb.EndorseTransactionRequest) (*pb.EndorseTransactionResponse, error) {
	return nil, nil
}

func (h *transferHandler) Prepare(ctx context.Context, tx *types.ParsedTransaction, req *pb.PrepareTransactionRequest) (*pb.PrepareTransactionResponse, error) {
	var proofRes corepb.ProvingResponse
	result := findAttestationFunc("sender", req.AttestationResult)
	if result == nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorFindSenderAttestation)
	}
	if err := proto.Unmarshal(result.Payload, &proofRes); err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorUnmarshalProvingRes, err)
	}

	if len(req.InputStates) != 1 {
	}

	// set input
	input, err := prepareState(ctx, req.InputStates[0])
	if err != nil {
		return nil, err
	}

	// set output
	output, err := prepareState(ctx, req.OutputStates[0])
	if err != nil {
		return nil, err
	}

	data, err := encodeTransactionDataFunc(ctx, req.Transaction, req.InfoStates)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorEncodeTxData, err)
	}
	params := map[string]any{
		"input":  input,
		"output": output,
		"data":   data,
	}
	useNullifiers := common.IsNullifiersToken(tx.DomainConfig.TokenName)
	if types.UseZetoOnchainPackedProofCalldata(tx.DomainConfig.Variant) {
		// for the nullifier token, the proof bytes carry the root ahead of the Groth16 tuple
		proofBytes, err := common.EncodeZetoOnchainTransferProofBytes(ctx, tx.DomainConfig.TokenName, proofRes.Proof, proofRes.PublicInputs, false)
		if err != nil {
			return nil, i18n.WrapError(ctx, err, msgs.MsgErrorMarshalPrepedParams)
		}
		params["proof"] = pldtypes.HexBytes(proofBytes).HexString0xPrefix()
		if useNullifiers {
			// the spent token is identified on-chain by its nullifier rather than its commitment
			params["input"] = proofRes.PublicInputs["nullifier"]
		}
	} else {
		params["proof"] = encodeProofFunc(proofRes.Proof)
		if useNullifiers {
			delete(params, "input")
			params["nullifier"] = proofRes.PublicInputs["nullifier"]
			params["root"] = proofRes.PublicInputs["root"]
		}
	}
	transferFunction := getTransferABI(tx.DomainConfig.Variant, useNullifiers)
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalPrepedParams, err)
	}
	functionJSON, err := json.Marshal(transferFunction)
	if err != nil {
		return nil, err
	}

	return &pb.PrepareTransactionResponse{
		Transaction: &pb.PreparedTransaction{
			FunctionAbiJson: string(functionJSON),
			ParamsJson:      string(paramsJSON),
		},
	}, nil
}

func prepareState(ctx context.Context, state *pb.EndorsableState) (string, error) {
	token, err := makeNFToken(state.StateDataJson)
	if err != nil {
		return "", i18n.NewError(ctx, msgs.MsgErrorParseInputStates, err)
	}
	hash, err := token.Hash(ctx)
	if err != nil {
		return "", i18n.NewError(ctx, msgs.MsgErrorHashInputState, err)
	}
	return hash.String(), nil

}

func (h *transferHandler) formatProvingRequest(ctx context.Context, input, output []*types.ZetoNFToken, circuit *zetosignerapi.Circuit, tokenName, stateQueryContext string, contractAddress *pldtypes.EthAddress) ([]byte, error) {

	inputCommitments, inputSalts, tokenURIs, tokenIDs, inputOwners, err := processTokens(ctx, input)
	if err != nil {
		return nil, err
	}

	outputCommitments, outputSalts, _, _, outputOwners, err := processTokens(ctx, output)
	if err != nil {
		return nil, err
	}

	var extras []byte
	if circuit.UsesNullifiers {
		smtProof, err := h.smtProofForInputs(ctx, tokenName, stateQueryContext, contractAddress, input)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateMTP, err)
		}
		extras, err = proto.Marshal(&corepb.ProvingRequestExtras_Nullifiers{SmtProof: smtProof})
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalExtraObj, err)
		}
	}

	tokenSecrets, err := json.Marshal(corepb.TokenSecrets_NonFungible{TokenIds: tokenIDs, TokenUris: tokenURIs})
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalValuesNonFungible, err)
	}

	payload := &corepb.ProvingRequest{
		Circuit: circuit.ToProto(),
		Common: &corepb.ProvingRequestCommon{
			InputCommitments:  inputCommitments,
			InputSalts:        inputSalts,
			InputOwner:        inputOwners[0], // there is only one owner for all inputs
			OutputSalts:       outputSalts,
			OutputOwners:      outputOwners,
			OutputCommitments: outputCommitments,
			TokenType:         corepb.TokenType_nunFungible,
			TokenSecrets:      tokenSecrets,
		},
		Extras: extras,
	}

	return proto.Marshal(payload)
}

// smtProofForInputs generates the Merkle proofs that the input tokens are in the token's UTXO tree, which the event
// handler maintains for nullifier tokens.
func (h *transferHandler) smtProofForInputs(ctx context.Context, tokenName, stateQueryContext string, contractAddress *pldtypes.EthAddress, tokens []*types.ZetoNFToken) (*corepb.MerkleProofObject, error) {
	mt, err := common.NewMerkleTreeSpec(ctx, zetosmt.MerkleTreeName(tokenName, contractAddress), smt.StatesTree, h.callbacks, h.merkleTreeRootSchema.Id, h.merkleTreeNodeSchema.Id, stateQueryContext)
	if err != nil {
		return nil, err
	}
	indexes := make([]*big.Int, len(tokens))
	for i, token := range tokens {
		hash, err := token.Hash(ctx)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorHashInputState, err)
		}
		idx, err := node.NewNodeIndexFromBigInt(hash.Int(), signercommon.GetHasher())
		if err != nil {
			return nil, i18n.NewError(ctx, pldmsgs.MsgErrorNewNodeIndex, err)
		}
		leaf, err := node.NewLeafNode(node.NewIndexOnly(idx), nil)
		if err != nil {
			return nil, i18n.NewError(ctx, pldmsgs.MsgErrorNewLeafNode, err)
		}
		// fails when the token has not been indexed into the tree yet
		if _, err := mt.Tree.GetNode(ctx, leaf.Ref()); err != nil {
			return nil, i18n.NewError(ctx, pldmsgs.MsgErrorQueryLeafNode, leaf.Ref().Hex(), err)
		}
		indexes[i] = hash.Int()
	}
	return common.GenerateMerkleProofs(ctx, mt, indexes, len(tokens))
}

func getTransferABI(variant types.ZetoVariant, useNullifiers bool) *abi.Entry {
	if types.UseZetoOnchainPackedProofCalldata(variant) {
		return transferOnchainPackedABI
	}
	if useNullifiers {
		return transferABINullifiers
	}
	return transferABI
}

func validateTransferParams(ctx context.Context, params []*types.NonFungibleTransferParamEntry) error {
	if len(params) == 0 {
		return i18n.NewError(ctx, msgs.MsgNoTransferParams)
	}
	for i, param := range params {
		if param.To == "" {
			return i18n.NewError(ctx, msgs.MsgNoParamTo, i)
		}
		if param.TokenID.NilOrZero() {
			return i18n.NewError(ctx, msgs.MsgNoParamTokenID, i)
		}
	}
	return nil
}

func prepareInputsForTransfer(
	ctx context.Context,
	callbacks plugintk.DomainCallbacks,
	stateSchema *pb.StateSchema,
	useNullifiers bool,
	stateQueryContext, senderKey string,
	params []*types.NonFungibleTransferParamEntry,
) ([]*types.ZetoNFToken, []*pb.StateRef, error) {

	var tokens []*types.ZetoNFToken
	var stateRefs []*pb.StateRef

	// Process each transfer parameter
	for _, transferParam := range params {
		// Build a query to fetch the single token matching this ID.
		qb := query.NewQueryBuilder().
			Limit(1).
			Equal("owner", senderKey).
			Equal("tokenID", transferParam.TokenID.String())
		queryStr := qb.Query().String()

		// Retrieve available states for the given query.
		states, err := findAvailableStates(ctx, callbacks, stateSchema, useNullifiers, stateQueryContext, queryStr)
		if err != nil {
			return nil, nil, i18n.NewError(ctx, msgs.MsgErrorQueryAvailCoins, err)
		}
		if len(states) != 1 {
			return nil, nil, i18n.NewError(ctx, msgs.MsgInsufficientFunds)
		}
		foundState := states[0]

		// Unmarshal the state data into a non-fungible token.
		token, err := makeNFToken(foundState.DataJson)
		if err != nil {
			return nil, nil, i18n.NewError(ctx, msgs.MsgInvalidCoin, foundState.Id, err)
		}

		// Create a reference to the found state.
		stateRef := &pb.StateRef{
			SchemaId: foundState.SchemaId,
			Id:       foundState.Id,
		}

		// Append the token and state reference to the result slices.
		tokens = append(tokens, token)
		stateRefs = append(stateRefs, stateRef)

		// Update each transfer parameter that matches this token's TokenID with the token's URI.
		for _, p := range params {
			if p.TokenID.String() == token.TokenID.String() {
				p.URI = token.URI
			}
		}
	}
	return tokens, stateRefs, nil
}
