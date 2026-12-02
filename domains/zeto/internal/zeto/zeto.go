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
	_ "embed"
	"encoding/json"
	"math/big"
	"reflect"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/pldmsgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/fungible"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/nonfungible"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer"
	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	zetosmt "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/smt"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/solutils"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/algorithms"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/plugintk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/signerapi"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/smt"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/verifiers"
	"github.com/LFDT-Paladin/smt/pkg/utxo"
	"github.com/LFDT-Paladin/smt/pkg/utxo/core"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	"github.com/hyperledger-firefly/signer/pkg/ethtypes"
	"github.com/iden3/go-iden3-crypto/babyjub"
)

var _ plugintk.DomainAPI = &Zeto{}

// A single Paladin factory wrapper ABI serves every factory. solidity/contracts/domains/zeto/ZetoFactory_V1.sol is
// built against zeto-contracts 0.5.1, whose factory is selector- and behaviour-identical to 0.2.2's, so the same ABI
// encodes valid calls against factories deployed from either release, including non-upgradeable ZetoFactory_V0
// deployments.
//
//go:embed factoryabis/ZetoFactory_V1.json
var zetoFactoryArtifact []byte

var zetoFactoryBuild = solutils.MustLoadBuild(zetoFactoryArtifact)

// zetoEvent is the kind of a Zeto event the domain handles, whichever variant's ABI declares it.
type zetoEvent int

const (
	zetoEventUnknown zetoEvent = iota
	zetoEventMint
	zetoEventTransfer
	zetoEventTransferWithEnc
	zetoEventWithdraw
	zetoEventLocked // V0 lock
	zetoEventLockCreated
	zetoEventLockSpent
	zetoEventLockCancelled
	zetoEventIdentityRegistered
)

// zetoEventsByName maps the event names the domain handles to their kind.
var zetoEventsByName = map[string]zetoEvent{
	"UTXOMint":                        zetoEventMint,
	"UTXOTransfer":                    zetoEventTransfer,
	"UTXOTransferWithEncryptedValues": zetoEventTransferWithEnc,
	"UTXOWithdraw":                    zetoEventWithdraw,
	"UTXOsLocked":                     zetoEventLocked,
	"ZetoLockCreated":                 zetoEventLockCreated,
	"ZetoLockSpent":                   zetoEventLockSpent,
	"ZetoLockCancelled":               zetoEventLockCancelled,
	"IdentityRegistered":              zetoEventIdentityRegistered,
}

// zetoEventsBySignature maps the signature of every event the domain handles, from the ABIs of every supported variant,
// to its kind. An event declared by several variants has, so far, the same signature in each, and an event declared by
// one variant only is absent from the others' ABIs.
//
// A future variant may change an event's parameters, and so its signature. Kinds are keyed by event name, so the new
// signature would map to the same kind, and so to the same handler, which decodes the event into a fixed struct: a
// payload of a different shape could then be decoded wrongly without an error. TestZetoEventsBySignature therefore
// fails when any handled event has more than one signature across the supported variants, so that whoever adds the
// variant decides between keeping the handler (if it decodes both shapes correctly) and adding a kind and handler for
// the new shape.
var zetoEventsBySignature = buildZetoEventsBySignature(types.SupportedZetoVariants)

func buildZetoEventsBySignature(variants []types.ZetoVariant) map[string]zetoEvent {
	bySignature := map[string]zetoEvent{}
	for _, variant := range variants {
		for _, entry := range zetoEventABISet(variant) {
			if kind, ok := zetoEventsByName[entry.Name]; ok && entry.Type == abi.Event {
				bySignature[entry.SolString()] = kind
			}
		}
	}
	return bySignature
}

type Zeto struct {
	Callbacks plugintk.DomainCallbacks

	name                 string
	variants             *types.DomainVariants
	chainID              int64
	coinSchema           *prototk.StateSchema
	nftSchema            *prototk.StateSchema
	merkleTreeRootSchema *prototk.StateSchema
	merkleTreeNodeSchema *prototk.StateSchema
	dataSchema           *prototk.StateSchema
	lockInfoSchema       *prototk.StateSchema
	snarkProver          signerapi.InMemorySigner
	hasher               core.Hasher
}

type MintEvent struct {
	Outputs []pldtypes.HexUint256 `json:"outputs"`
	Data    pldtypes.HexBytes     `json:"data"`
}

type TransferEvent struct {
	Inputs  []pldtypes.HexUint256 `json:"inputs"`
	Outputs []pldtypes.HexUint256 `json:"outputs"`
	Data    pldtypes.HexBytes     `json:"data"`
}

type TransferWithEncryptedValuesEvent struct {
	Inputs          []pldtypes.HexUint256 `json:"inputs"`
	Outputs         []pldtypes.HexUint256 `json:"outputs"`
	Data            pldtypes.HexBytes     `json:"data"`
	EncryptionNonce pldtypes.HexUint256   `json:"encryptionNonce"`
	EncryptedValues []pldtypes.HexUint256 `json:"encryptedValues"`
}

type WithdrawEvent struct {
	Amount pldtypes.HexUint256   `json:"amount"`
	Inputs []pldtypes.HexUint256 `json:"inputs"`
	Output pldtypes.HexUint256   `json:"output"`
	Data   pldtypes.HexBytes     `json:"data"`
}

type LockedEvent struct {
	Inputs        []pldtypes.HexUint256 `json:"inputs"`
	Outputs       []pldtypes.HexUint256 `json:"outputs"`
	LockedOutputs []pldtypes.HexUint256 `json:"lockedOutputs"`
	Delegate      pldtypes.EthAddress   `json:"delegate"`
	Submitter     pldtypes.EthAddress   `json:"submitter"`
	Data          pldtypes.HexBytes     `json:"data"`
}

type IdentityRegisteredEvent struct {
	PublicKey []pldtypes.HexUint256 `json:"publicKey"`
	Data      pldtypes.HexBytes     `json:"data"`
}

// ZetoLockCreatedEvent matches ILockableCapability v0.5 ZetoLockCreated. ConfirmedStates include coin commitments and the lock-info row (state id = chain lockId); locked coin outputs are not written to the nullifier SMT (unlike legacy UTXOsLocked).
type ZetoLockCreatedEvent struct {
	TxId          pldtypes.Bytes32      `json:"txId"`
	LockId        pldtypes.Bytes32      `json:"lockId"`
	Owner         pldtypes.EthAddress   `json:"owner"`
	Inputs        []pldtypes.HexUint256 `json:"inputs"`
	Outputs       []pldtypes.HexUint256 `json:"outputs"`
	LockedOutputs []pldtypes.HexUint256 `json:"lockedOutputs"`
	Proof         pldtypes.HexBytes     `json:"proof"`
	Data          pldtypes.HexBytes     `json:"data"`
}

// ZetoLockSpentLikeEvent matches ZetoLockSpent and ZetoLockCancelled (same non-indexed payload shape).
type ZetoLockSpentLikeEvent struct {
	TxId          pldtypes.Bytes32      `json:"txId"`
	LockId        pldtypes.Bytes32      `json:"lockId"`
	Spender       pldtypes.EthAddress   `json:"spender"`
	LockedInputs  []pldtypes.HexUint256 `json:"lockedInputs"`
	LockedOutputs []pldtypes.HexUint256 `json:"lockedOutputs"`
	Outputs       []pldtypes.HexUint256 `json:"outputs"`
	Proof         pldtypes.HexBytes     `json:"proof"`
	Data          pldtypes.HexBytes     `json:"data"`
}

func New(callbacks plugintk.DomainCallbacks) *Zeto {
	return &Zeto{
		Callbacks: callbacks,
		hasher:    utxo.NewPoseidonHasher(),
	}
}

func (z *Zeto) Name() string {
	return z.name
}

func (z *Zeto) CoinSchemaID() string {
	return z.coinSchema.Id
}

func (z *Zeto) DataSchemaID() string {
	return z.dataSchema.Id
}

func (z *Zeto) NFTSchemaID() string {
	return z.nftSchema.Id
}
func (z *Zeto) getAlgoZetoSnarkBJJ() string {
	return zetosignerapi.AlgoDomainZetoSnarkBJJ(z.name)
}

func (z *Zeto) ConfigureDomain(ctx context.Context, req *prototk.ConfigureDomainRequest) (*prototk.ConfigureDomainResponse, error) {
	ctx = log.WithComponent(ctx, "zeto")
	var config types.DomainFactoryConfig
	err := json.Unmarshal([]byte(req.ConfigJson), &config)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorParseDomainConfig, err)
	}

	variants, err := config.ResolveVariants(ctx)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorParseDomainConfig, err)
	}

	z.name = req.Name
	z.variants = variants
	z.chainID = req.ChainId

	schemas, err := types.GetStateSchemas()
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorConfigZetoDomain, err)
	}

	events := getAllZetoEventAbis()
	eventsJSON, err := json.Marshal(events)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalZetoEventAbis, err)
	}

	var signingAlgos map[string]int32
	if config.SnarkProver.CircuitsDir != "" {
		// Only build the prover and enable the algorithms for signing if circuits configured
		z.snarkProver, err = signer.NewSnarkProver(&config.SnarkProver, variants.ArtifactsPerVariant)
		if err != nil {
			return nil, err
		}
		signingAlgos = map[string]int32{
			z.getAlgoZetoSnarkBJJ(): 32,
		}
	}

	return &prototk.ConfigureDomainResponse{
		DomainConfig: &prototk.DomainConfig{
			CustomHashFunction:  true,
			AbiStateSchemasJson: schemas,
			AbiEventsJson:       string(eventsJSON),
			SigningAlgorithms:   signingAlgos,
		},
	}, nil
}

func (z *Zeto) InitDomain(ctx context.Context, req *prototk.InitDomainRequest) (*prototk.InitDomainResponse, error) {
	z.coinSchema = req.AbiStateSchemas[0]
	z.nftSchema = req.AbiStateSchemas[1]
	z.merkleTreeRootSchema = req.AbiStateSchemas[2]
	z.merkleTreeNodeSchema = req.AbiStateSchemas[3]
	z.dataSchema = req.AbiStateSchemas[4]
	z.lockInfoSchema = nil
	if len(req.AbiStateSchemas) > 5 {
		z.lockInfoSchema = req.AbiStateSchemas[5]
	}

	return &prototk.InitDomainResponse{}, nil
}

func (z *Zeto) InitDeploy(ctx context.Context, req *prototk.InitDeployRequest) (*prototk.InitDeployResponse, error) {
	ctx, _, err := z.validateDeployAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateInitDeployParams, err)
	}
	return &prototk.InitDeployResponse{
		RequiredVerifiers: []*prototk.ResolveVerifierRequest{
			{
				Lookup:       req.Transaction.From,
				Algorithm:    algorithms.ECDSA_SECP256K1,
				VerifierType: verifiers.ETH_ADDRESS,
			},
		},
	}, nil
}

func (z *Zeto) PrepareDeploy(ctx context.Context, req *prototk.PrepareDeployRequest) (*prototk.PrepareDeployResponse, error) {
	ctx, initParams, err := z.validateDeployAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidatePrepDeployParams, err)
	}
	factoryABI := zetoFactoryBuild.ABI
	deployFn, err := pickZetoFactoryDeploy7Arg(factoryABI)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidatePrepDeployParams, err.Error())
	}

	variant := initParams.Variant
	if variant == nil {
		variant = z.variants.DefaultVariant
	}
	if variant == nil {
		return nil, i18n.NewError(ctx, msgs.MsgZetoVariantRequired)
	}
	implementation, err := z.variants.GetImplementation(ctx, *variant, initParams.TokenName)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorFindCircuitId, err)
	}

	// The variant is recorded on chain because every node uses it to choose the pool's handlers, event ABIs and proving
	// artifacts.
	encoded, err := types.EncodeDomainInstanceConfig(ctx, &types.DomainInstanceConfig{
		TokenName: initParams.TokenName,
		Circuits:  implementation.Circuits,
		Variant:   *variant,
	})
	if err != nil {
		return nil, err
	}

	deployParams := &types.DeployParams{
		TransactionID: req.Transaction.TransactionId,
		Data:          encoded,
		TokenName:     implementation.RegisteredName,
		Name:          initParams.TokenName,
		Symbol:        initParams.TokenName,
		InitialOwner:  req.ResolvedVerifiers[0].Verifier, // TODO: allow the initial owner to be specified by the deploy request
		IsNonFungible: common.IsNonFungibleToken(initParams.TokenName),
	}
	paramsJSON, err := json.Marshal(deployParams)
	if err != nil {
		return nil, err
	}
	functionJSON, err := json.Marshal(deployFn)
	if err != nil {
		return nil, err
	}

	from := req.Transaction.From
	return &prototk.PrepareDeployResponse{
		Transaction: &prototk.PreparedTransaction{
			FunctionAbiJson: string(functionJSON),
			ParamsJson:      string(paramsJSON),
		},
		Signer: &from,
	}, nil
}

func (z *Zeto) InitContract(ctx context.Context, req *prototk.InitContractRequest) (*prototk.InitContractResponse, error) {
	ctx = log.WithComponent(ctx, "zeto")
	var zetoContractConfigJSON []byte
	domainConfig, err := z.decodeDomainConfig(ctx, req.ContractConfig)
	if err == nil {
		err = types.ValidateZetoVariant(ctx, domainConfig.Variant)
	}
	if err == nil {
		zetoContractConfigJSON, err = json.Marshal(domainConfig)
	}
	if err != nil {
		// This on-chain contract has invalid configuration - not an error in our process
		return &prototk.InitContractResponse{Valid: false}, nil
	}

	return &prototk.InitContractResponse{
		Valid: true,
		ContractConfig: &prototk.ContractConfig{
			ContractConfigJson:   string(zetoContractConfigJSON),
			CoordinatorSelection: prototk.ContractConfig_COORDINATOR_SENDER,
			SubmitterSelection:   prototk.ContractConfig_SUBMITTER_SENDER,
		},
	}, nil
}

func (z *Zeto) InitTransaction(ctx context.Context, req *prototk.InitTransactionRequest) (*prototk.InitTransactionResponse, error) {
	ctx, tx, handler, err := z.validateTransactionAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateInitTxSpec, err)
	}
	return handler.Init(ctx, tx, req)
}

func (z *Zeto) AssembleTransaction(ctx context.Context, req *prototk.AssembleTransactionRequest) (*prototk.AssembleTransactionResponse, error) {
	ctx, tx, handler, err := z.validateTransactionAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateAssembleTxSpec, err)
	}
	return handler.Assemble(ctx, tx, req)
}

func (z *Zeto) EndorseTransaction(ctx context.Context, req *prototk.EndorseTransactionRequest) (*prototk.EndorseTransactionResponse, error) {
	ctx, tx, handler, err := z.validateTransactionAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateEndorseTxParams, err)
	}
	return handler.Endorse(ctx, tx, req)
}

func (z *Zeto) PrepareTransaction(ctx context.Context, req *prototk.PrepareTransactionRequest) (*prototk.PrepareTransactionResponse, error) {
	ctx, tx, handler, err := z.validateTransactionAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidatePrepTxSpec, err)
	}
	return handler.Prepare(ctx, tx, req)
}

func (z *Zeto) GetHandler(method, tokenName string, variant types.ZetoVariant) types.DomainHandler {
	isV0 := variant == types.ZetoVariant_V0
	if common.IsNonFungibleToken(tokenName) {
		switch method {
		case types.METHOD_MINT:
			return nonfungible.NewMintHandler(z.name, z.nftSchema)
		case types.METHOD_TRANSFER:
			return nonfungible.NewTransferHandler(z.name, z.Callbacks, z.nftSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema)
		default:
			return nil
		}
	}
	switch method {
	case types.METHOD_MINT:
		return fungible.NewMintHandler(z.name, z.coinSchema, z.dataSchema)
	case types.METHOD_TRANSFER:
		return fungible.NewTransferHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema, z.dataSchema)
	case types.METHOD_TRANSFER_LOCKED:
		// V0 locking flow (lock + transferLocked): nullifier tokens are not supported, use V1 for locking with nullifiers
		if !isV0 {
			return nil
		}
		return fungible.NewTransferLockedHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema, z.dataSchema)
	case types.METHOD_LOCK:
		if !isV0 {
			return nil
		}
		return fungible.NewLockHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema)
	case types.METHOD_CREATE_TRANSFER_LOCK:
		if isV0 {
			return nil
		}
		return fungible.NewCreateLockHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema, z.dataSchema, z.lockInfoSchema)
	case types.METHOD_SPEND_LOCK:
		if isV0 {
			return nil
		}
		return fungible.NewSpendLockHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema, z.dataSchema, z.lockInfoSchema)
	case types.METHOD_CANCEL_LOCK:
		if isV0 {
			return nil
		}
		return fungible.NewCancelLockHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema, z.dataSchema, z.lockInfoSchema)
	case types.METHOD_DEPOSIT:
		return fungible.NewDepositHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema)
	case types.METHOD_WITHDRAW:
		return fungible.NewWithdrawHandler(z.name, z.Callbacks, z.coinSchema, z.merkleTreeRootSchema, z.merkleTreeNodeSchema)
	default:
		return nil
	}
}

func (z *Zeto) GetCallHandler(method, tokenName string) types.DomainCallHandler {
	switch method {
	case types.METHOD_BALANCE_OF:
		return fungible.NewBalanceOfHandler(z.name, z.Callbacks, z.coinSchema)
	default:
		return nil
	}
}

func (z *Zeto) decodeDomainConfig(ctx context.Context, domainConfig []byte) (*types.DomainInstanceConfig, error) {
	return types.DecodeDomainInstanceConfig(ctx, domainConfig)
}

func (z *Zeto) validateDeploy(tx *prototk.DeployTransactionSpecification) (*types.InitializerParams, error) {
	var params types.InitializerParams
	err := json.Unmarshal([]byte(tx.ConstructorParamsJson), &params)
	return &params, err
}

func (z *Zeto) validateDeployAndGetLogContext(ctx context.Context, txSpec *prototk.DeployTransactionSpecification) (context.Context, *types.InitializerParams, error) {
	ctx = log.WithComponent(ctx, "zeto")
	ctx = log.WithLogField(ctx, "tx", txSpec.TransactionId)

	params, err := z.validateDeploy(txSpec)
	if err != nil {
		return ctx, nil, err
	}
	return ctx, params, nil
}

func validateTransactionCommon[T any](
	ctx context.Context,
	tx *prototk.TransactionSpecification,
	getHandler func(method, tokenName string, variant types.ZetoVariant) T,
) (*types.ParsedTransaction, T, error) {
	var functionABI abi.Entry
	err := json.Unmarshal([]byte(tx.FunctionAbiJson), &functionABI)
	if err != nil {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgErrorUnmarshalFuncAbi, err)
	}

	var domainConfig *types.DomainInstanceConfig
	err = json.Unmarshal([]byte(tx.ContractInfo.ContractConfigJson), &domainConfig)
	if err != nil {
		var zero T
		return nil, zero, err
	}

	var fnEntry *abi.Entry
	if common.IsNonFungibleToken(domainConfig.TokenName) {
		fnEntry = types.ZetoNonFungibleABI_V0.Functions()[functionABI.Name]
	} else {
		fnEntry = types.ZetoFungibleFunctionForVariant(domainConfig.Variant, functionABI.Name)
	}

	handler := getHandler(functionABI.Name, domainConfig.TokenName, domainConfig.Variant)
	handlerValue := reflect.ValueOf(handler)
	if fnEntry == nil || handlerValue.IsNil() {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgUnknownFunction, functionABI.Name)
	}

	validator, ok := any(handler).(interface {
		ValidateParams(ctx context.Context, domainConfig *types.DomainInstanceConfig, paramsJson string) (any, error)
	})
	if !ok {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgErrorHandlerImplementationNotFound)
	}

	params, err := validator.ValidateParams(ctx, domainConfig, tx.FunctionParamsJson)
	if err != nil {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgErrorValidateFuncParams, err)
	}

	signature := fnEntry.SolString()
	if tx.FunctionSignature != signature {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgUnexpectedFuncSignature, functionABI.Name, signature, tx.FunctionSignature)
	}

	contractAddress, err := ethtypes.NewAddress(tx.ContractInfo.ContractAddress)
	if err != nil {
		var zero T
		return nil, zero, i18n.NewError(ctx, msgs.MsgErrorDecodeContractAddress, err)
	}

	return &types.ParsedTransaction{
		Transaction:     tx,
		FunctionABI:     &functionABI,
		ContractAddress: contractAddress,
		DomainConfig:    domainConfig,
		Params:          params,
	}, handler, nil
}

func (z *Zeto) validateTransaction(ctx context.Context, tx *prototk.TransactionSpecification) (*types.ParsedTransaction, types.DomainHandler, error) {
	parsed, handler, err := validateTransactionCommon(
		ctx,
		tx,
		z.GetHandler,
	)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := z.variants.Implementations[parsed.DomainConfig.Variant]; !ok {
		return nil, nil, i18n.NewError(ctx, msgs.MsgZetoVariantNotConfigured, parsed.DomainConfig.Variant)
	}
	return parsed, handler, nil
}

func (z *Zeto) validateTransactionAndGetLogContext(ctx context.Context, txSpec *prototk.TransactionSpecification) (context.Context, *types.ParsedTransaction, types.DomainHandler, error) {
	ctx = log.WithComponent(ctx, "zeto")
	tx, handler, err := z.validateTransaction(ctx, txSpec)
	if err != nil {
		return ctx, nil, nil, err
	}

	ctx = log.WithLogField(ctx, "tx", tx.Transaction.TransactionId)
	ctx = log.WithLogField(ctx, "contract", tx.Transaction.ContractInfo.ContractAddress)
	return ctx, tx, handler, nil
}

func (z *Zeto) validateCallAndGetLogContext(ctx context.Context, callSpec *prototk.TransactionSpecification) (context.Context, *types.ParsedTransaction, types.DomainCallHandler, error) {
	ctx = log.WithComponent(ctx, "zeto")
	call, handler, err := z.validateCall(ctx, callSpec)
	if err != nil {
		return ctx, nil, nil, err
	}

	ctx = log.WithLogField(ctx, "tx", call.Transaction.TransactionId)
	ctx = log.WithLogField(ctx, "contract", call.Transaction.ContractInfo.ContractAddress)
	return ctx, call, handler, nil
}

func (z *Zeto) validateCall(ctx context.Context, call *prototk.TransactionSpecification) (*types.ParsedTransaction, types.DomainCallHandler, error) {
	return validateTransactionCommon(
		ctx,
		call,
		func(m, tn string, _ types.ZetoVariant) types.DomainCallHandler {
			return z.GetCallHandler(m, tn)
		},
	)
}

func (z *Zeto) HandleEventBatch(ctx context.Context, req *prototk.HandleEventBatchRequest) (*prototk.HandleEventBatchResponse, error) {
	ctx = log.WithComponent(ctx, "zeto")
	ctx = log.WithLogField(ctx, "contract", req.ContractInfo.ContractAddress)

	var domainConfig *types.DomainInstanceConfig
	err := json.Unmarshal([]byte(req.ContractInfo.ContractConfigJson), &domainConfig)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorAbiDecodeDomainInstanceConfig, err)
	}

	contractAddress, err := pldtypes.ParseEthAddress(req.ContractInfo.ContractAddress)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorDecodeContractAddress, err)
	}

	var res prototk.HandleEventBatchResponse
	var errors []string
	var smtForStates *common.MerkleTreeSpec
	var smtForLockedStates *common.MerkleTreeSpec
	var smtForKyc *common.MerkleTreeSpec
	if common.IsNullifiersToken(domainConfig.TokenName) {
		smtName := zetosmt.MerkleTreeName(domainConfig.TokenName, contractAddress)
		smtForStates, err = common.NewMerkleTreeSpec(ctx, smtName, smt.StatesTree, z.Callbacks, z.merkleTreeRootSchema.Id, z.merkleTreeNodeSchema.Id, req.StateQueryContext)
		if err != nil {
			return nil, err
		}
		smtName = zetosmt.MerkleTreeNameForLockedStates(domainConfig.TokenName, contractAddress)
		smtForLockedStates, err = common.NewMerkleTreeSpec(ctx, smtName, smt.LockedStatesTree, z.Callbacks, z.merkleTreeRootSchema.Id, z.merkleTreeNodeSchema.Id, req.StateQueryContext)
		if err != nil {
			return nil, err
		}
	}
	if common.IsKycToken(domainConfig.TokenName) {
		smtName := zetosmt.MerkleTreeNameForKycStates(domainConfig.TokenName, contractAddress)
		smtForKyc, err = common.NewMerkleTreeSpec(ctx, smtName, smt.KycStatesTree, z.Callbacks, z.merkleTreeRootSchema.Id, z.merkleTreeNodeSchema.Id, req.StateQueryContext)
		if err != nil {
			return nil, err
		}
	}
	for _, ev := range req.Events {
		var err error
		switch zetoEventsBySignature[ev.SoliditySignature] {
		case zetoEventMint:
			err = z.handleMintEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res)
		case zetoEventTransfer:
			err = z.handleTransferEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res)
		case zetoEventTransferWithEnc:
			err = z.handleTransferWithEncryptionEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res)
		case zetoEventWithdraw:
			err = z.handleWithdrawEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res)
		case zetoEventLocked:
			err = z.handleLockedEvent(ctx, smtForStates, smtForLockedStates, ev, domainConfig.TokenName, &res)
		case zetoEventLockCreated:
			err = z.handleZetoLockCreatedEvent(ctx, req.StateQueryContext, smtForStates, ev, domainConfig.TokenName, &res)
		case zetoEventLockSpent:
			err = z.handleZetoLockSpentLikeEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res, "ZetoLockSpent")
		case zetoEventLockCancelled:
			err = z.handleZetoLockSpentLikeEvent(ctx, smtForStates, ev, domainConfig.TokenName, &res, "ZetoLockCancelled")
		case zetoEventIdentityRegistered:
			err = z.handleIdentityRegisteredEvent(ctx, smtForKyc, ev, domainConfig.TokenName, &res)
		}
		if err != nil {
			errors = append(errors, err.Error())
		}
		if err == nil && common.IsNullifiersToken(domainConfig.TokenName) {
			newStatesForSMT, smtErr := smtForStates.Storage.GetNewStates(ctx)
			if smtErr != nil {
				return nil, i18n.NewError(ctx, pldmsgs.MsgErrorGetNewSmtStates, smtForStates.Name, smtErr)
			}
			if len(newStatesForSMT) > 0 {
				res.NewStates = append(res.NewStates, newStatesForSMT...)
			}
			newStatesForSMTForLocked, smtErr := smtForLockedStates.Storage.GetNewStates(ctx)
			if smtErr != nil {
				return nil, i18n.NewError(ctx, pldmsgs.MsgErrorGetNewSmtStates, smtForLockedStates.Name, smtErr)
			}
			if len(newStatesForSMTForLocked) > 0 {
				res.NewStates = append(res.NewStates, newStatesForSMTForLocked...)
			}
			if common.IsKycToken(domainConfig.TokenName) {
				newStatesForSMTForKyc, smtErr := smtForKyc.Storage.GetNewStates(ctx)
				log.L(ctx).Debugf("New KYC states from SMT %s: %+v", smtForKyc.Name, newStatesForSMTForKyc)
				if smtErr != nil {
					return nil, i18n.NewError(ctx, pldmsgs.MsgErrorGetNewSmtStates, smtForKyc.Name, smtErr)
				}
				if len(newStatesForSMTForKyc) > 0 {
					res.NewStates = append(res.NewStates, newStatesForSMTForKyc...)
				}
			}
		}
	}
	if len(errors) > 0 {
		return &res, i18n.NewError(ctx, msgs.MsgErrorHandleEvents, formatErrors(errors))
	}
	return &res, nil
}

func (z *Zeto) GetVerifier(ctx context.Context, req *prototk.GetVerifierRequest) (*prototk.GetVerifierResponse, error) {
	ctx = log.WithComponent(ctx, "zeto")
	verifier, err := z.snarkProver.GetVerifier(ctx, req.Algorithm, req.VerifierType, req.PrivateKey)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorGetVerifier, err)
	}
	return &prototk.GetVerifierResponse{
		Verifier: verifier,
	}, nil
}

func (z *Zeto) Sign(ctx context.Context, req *prototk.SignRequest) (*prototk.SignResponse, error) {
	ctx = log.WithComponent(ctx, "zeto")
	switch req.PayloadType {
	case zetosignerapi.PAYLOAD_DOMAIN_ZETO_NULLIFIER:
		var hashInt *big.Int
		keyPair, err := signercommon.NewBabyJubJubPrivateKey(req.PrivateKey)
		if err == nil {
			hashInt, err = calculateStateNullifier(ctx, req.Payload, babyjub.SkToBigInt(keyPair))
		}
		var nullifier pldtypes.Bytes32
		if err == nil {
			nullifier, err = (*pldtypes.HexUint256)(hashInt).Bytes32(ctx)
		}
		if err != nil {
			return nil, i18n.WrapError(ctx, err, msgs.MsgNullifierGenerationFailed)
		}
		return &prototk.SignResponse{
			Payload: nullifier.Bytes(),
		}, nil
	case zetosignerapi.PAYLOAD_DOMAIN_ZETO_SNARK:
		proof, err := z.snarkProver.Sign(ctx, req.Algorithm, req.PayloadType, req.PrivateKey, req.Payload)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorSign, err)
		}
		return &prototk.SignResponse{
			Payload: proof,
		}, nil
	default:
		return nil, i18n.NewError(ctx, msgs.MsgUnknownSignPayload, req.PayloadType)
	}
}

// calculateStateNullifier computes the nullifier of a coin or non-fungible token state, matching the nullifier the
// token's circuit checks. A non-fungible token is told apart by its tokenID.
func calculateStateNullifier(ctx context.Context, stateJSON []byte, privateKeyForZkp *big.Int) (*big.Int, error) {
	var probe struct {
		TokenID *pldtypes.HexUint256 `json:"tokenID"`
	}
	if err := json.Unmarshal(stateJSON, &probe); err != nil {
		return nil, err
	}
	if probe.TokenID == nil {
		var coin types.ZetoCoin
		if err := json.Unmarshal(stateJSON, &coin); err != nil {
			return nil, err
		}
		return signercommon.CalculateNullifier(coin.Amount.Int(), coin.Salt.Int(), privateKeyForZkp)
	}
	var nft types.ZetoNFToken
	if err := json.Unmarshal(stateJSON, &nft); err != nil {
		return nil, err
	}
	if nft.Salt == nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorNonFungibleNullifierPayload)
	}
	uriHash, err := utxo.HashTokenUri(nft.URI)
	if err != nil {
		return nil, err
	}
	return signercommon.CalculateNonFungibleNullifier(nft.TokenID.Int(), uriHash, nft.Salt.Int(), privateKeyForZkp)
}

func (z *Zeto) validateCoinState(ctx context.Context, state *prototk.EndorsableState) (string, error) {
	log.L(ctx).Debugf("validating coin state hash: %+v\n", state)
	var coin types.ZetoCoin
	err := json.Unmarshal([]byte(state.StateDataJson), &coin)
	if err != nil {
		log.L(ctx).Errorf("Error unmarshalling coin state data: %s", err)
		return "", i18n.NewError(ctx, msgs.MsgErrorUnmarshalStateData, err)
	}
	hash, err := coin.Hash(ctx)
	if err != nil {
		log.L(ctx).Errorf("Error hashing coin state data: %s", err)
		return "", i18n.NewError(ctx, msgs.MsgErrorHashOutputState, err)
	}
	return z.validateStateHash(ctx, hash, state)
}

func (z *Zeto) validateDataState(ctx context.Context, state *prototk.EndorsableState) (string, error) {
	log.L(ctx).Debugf("validating data state hash: %+v\n", state)
	var info types.TransactionData
	err := json.Unmarshal([]byte(state.StateDataJson), &info)
	if err != nil {
		log.L(ctx).Errorf("Error unmarshalling data state data: %s", err)
		return "", i18n.NewError(ctx, msgs.MsgErrorUnmarshalStateData, err)
	}
	hash, err := info.Hash(ctx)
	if err != nil {
		log.L(ctx).Errorf("Error hashing data state data: %s", err)
		return "", i18n.NewError(ctx, msgs.MsgErrorHashOutputState, err)
	}
	return z.validateStateHash(ctx, hash, state)
}

func (z *Zeto) validateNFTState(ctx context.Context, state *prototk.EndorsableState) (string, error) {
	log.L(ctx).Debugf("validating nft state hash: %+v\n", state)
	var nft types.ZetoNFToken
	err := json.Unmarshal([]byte(state.StateDataJson), &nft)
	if err != nil {
		log.L(ctx).Errorf("Error unmarshalling nft state data: %s", err)
		return "", i18n.NewError(ctx, msgs.MsgErrorUnmarshalStateData, err)
	}
	hash, err := nft.Hash(ctx)
	if err != nil {
		log.L(ctx).Errorf("Error hashing nft state data: %s", err)
		return "", err
	}
	return z.validateStateHash(ctx, hash, state)
}

func (z *Zeto) validateStateHash(ctx context.Context, hash *pldtypes.HexUint256, state *prototk.EndorsableState) (string, error) {
	if state.Id == "" {
		// if the requested state ID is empty, we simply set it
		id, err := hash.Bytes32(ctx)
		if err != nil {
			return "", err
		}
		return id.String(), nil
	}
	// if the requested state ID is set, we compare it with the calculated hash
	stateId, _ := pldtypes.ParseHexUint256(ctx, state.Id)
	if stateId == nil || hash.Int().Cmp(stateId.Int()) != 0 {
		log.L(ctx).Errorf("State hash mismatch (hashed vs. received): %s != %s", hash.String(), state.Id)
		return "", i18n.NewError(ctx, msgs.MsgErrorStateHashMismatch, hash.String(), state.Id)
	}
	return state.Id, nil
}

func (z *Zeto) ValidateStateHashes(ctx context.Context, req *prototk.ValidateStateHashesRequest) (_ *prototk.ValidateStateHashesResponse, err error) {
	ctx = log.WithComponent(ctx, "zeto")
	var res prototk.ValidateStateHashesResponse
	for _, state := range req.States {
		var id string
		switch state.SchemaId {
		case z.CoinSchemaID():
			if id, err = z.validateCoinState(ctx, state); err != nil {
				return nil, err
			}
		case z.DataSchemaID():
			if id, err = z.validateDataState(ctx, state); err != nil {
				return nil, err
			}
		case z.NFTSchemaID():
			if id, err = z.validateNFTState(ctx, state); err != nil {
				return nil, err
			}
		}
		res.StateIds = append(res.StateIds, id)

	}
	return &res, nil
}

func (z *Zeto) InitCall(ctx context.Context, req *prototk.InitCallRequest) (*prototk.InitCallResponse, error) {
	ctx, ptx, handler, err := z.validateCallAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateInitCallTxSpec, err)
	}
	return handler.InitCall(ctx, ptx, req)
}

func (z *Zeto) ExecCall(ctx context.Context, req *prototk.ExecCallRequest) (*prototk.ExecCallResponse, error) {
	ctx, ptx, handler, err := z.validateCallAndGetLogContext(ctx, req.Transaction)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorValidateExecCallTxSpec, err)
	}
	return handler.ExecCall(ctx, ptx, req)
}

func (z *Zeto) BuildReceipt(ctx context.Context, req *prototk.BuildReceiptRequest) (*prototk.BuildReceiptResponse, error) {
	return z.buildReceipt(ctx, req)
}

func (z *Zeto) ConfigurePrivacyGroup(ctx context.Context, req *prototk.ConfigurePrivacyGroupRequest) (*prototk.ConfigurePrivacyGroupResponse, error) {
	return nil, i18n.NewError(ctx, msgs.MsgNotImplemented)
}

func (z *Zeto) InitPrivacyGroup(ctx context.Context, req *prototk.InitPrivacyGroupRequest) (*prototk.InitPrivacyGroupResponse, error) {
	return nil, i18n.NewError(ctx, msgs.MsgNotImplemented)
}

func (z *Zeto) WrapPrivacyGroupEVMTX(ctx context.Context, req *prototk.WrapPrivacyGroupEVMTXRequest) (*prototk.WrapPrivacyGroupEVMTXResponse, error) {
	return nil, i18n.NewError(ctx, msgs.MsgNotImplemented)
}

func (z *Zeto) CheckStateCompletion(ctx context.Context, req *prototk.CheckStateCompletionRequest) (*prototk.CheckStateCompletionResponse, error) {
	return &prototk.CheckStateCompletionResponse{
		// TODO: Implement manifests similar to noto, to allow receipts to be delivered to listeners reliably with partial state avaialability.
		NextMissingStateId: req.UnavailableStates.FirstUnavailableId,
	}, nil
}

func (z *Zeto) IsBaseLedgerRevertRetryable(_ context.Context, _ *prototk.IsBaseLedgerRevertRetryableRequest) (*prototk.IsBaseLedgerRevertRetryableResponse, error) {
	// TODO: this is just defaulting to the sequencer retry threshold and could be customized by the domain
	return &prototk.IsBaseLedgerRevertRetryableResponse{Retryable: true}, nil
}

func (z *Zeto) InvokeRPC(ctx context.Context, _ *prototk.InvokeRPCRequest) (*prototk.InvokeRPCResponse, error) {
	return nil, i18n.NewError(ctx, msgs.MsgNotImplemented)
}
