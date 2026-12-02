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

package fungible

import (
	"context"
	"encoding/json"
	"math/big"
	"slices"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/pldmsgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	zetosmt "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/smt"
	corepb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/plugintk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/smt"
	utxocore "github.com/LFDT-Paladin/smt/pkg/utxo/core"

	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/core"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/node"
	"github.com/iden3/go-iden3-crypto/poseidon"
	"google.golang.org/protobuf/proto"
)

// due to the ZKP circuit needing to check if the amount is positive,
// the maximum transfer amount is (2^100 - 1)
// Reference: https://github.com/hyperledger-labs/zeto/blob/main/zkp/circuits/lib/check-positive.circom
var MAX_TRANSFER_AMOUNT = big.NewInt(0).Exp(big.NewInt(2), big.NewInt(100), nil)

type baseHandler struct {
	name         string
	stateSchemas *common.StateSchemas
}

func (h *baseHandler) getAlgoZetoSnarkBJJ() string {
	return getAlgoZetoSnarkBJJ(h.name)
}

func validateTransferParams(ctx context.Context, params []*types.FungibleTransferParamEntry) error {
	if len(params) == 0 {
		return i18n.NewError(ctx, msgs.MsgNoTransferParams)
	}
	total := big.NewInt(0)
	for i, param := range params {
		if param.To == "" {
			return i18n.NewError(ctx, msgs.MsgNoParamTo, i)
		}
		if err := validateAmountParam(ctx, param.Amount, i); err != nil {
			return err
		}
		total.Add(total, param.Amount.Int())
	}
	if total.Cmp(MAX_TRANSFER_AMOUNT) >= 0 {
		return i18n.NewError(ctx, msgs.MsgParamTotalAmountInRange)
	}

	return nil
}

func validateBalanceOfParams(ctx context.Context, param *types.FungibleBalanceOfParam) error {
	if param.Account == "" {
		return i18n.NewError(ctx, msgs.MsgNoParamAccount)
	}
	return nil
}

func validateAmountParam(ctx context.Context, amount *pldtypes.HexUint256, i int) error {
	if amount == nil {
		return i18n.NewError(ctx, msgs.MsgNoParamAmount, i)
	}
	if amount.Int().Sign() != 1 || amount.Int().Cmp(MAX_TRANSFER_AMOUNT) >= 0 {
		return i18n.NewError(ctx, msgs.MsgParamAmountInRange, i)
	}
	return nil
}

func utxosFromInputStates(ctx context.Context, states []*prototk.EndorsableState, desiredSize int) ([]string, error) {
	return utxosFromStates(ctx, states, desiredSize, true)
}

func utxosFromOutputStates(ctx context.Context, states []*prototk.EndorsableState, desiredSize int) ([]string, error) {
	return utxosFromStates(ctx, states, desiredSize, false)
}

// utxosFromCoins builds on-chain output commitment strings from coin rows (e.g. createLock spend-pinned outputs).
func utxosFromCoins(ctx context.Context, coins []*types.ZetoCoin, desiredSize int) ([]string, error) {
	utxos := make([]string, desiredSize)
	for i := 0; i < desiredSize; i++ {
		if i < len(coins) {
			hash, err := coins[i].Hash(ctx)
			if err != nil {
				return nil, i18n.NewError(ctx, msgs.MsgErrorParseOutputStates, err)
			}
			utxos[i] = hash.String()
		} else {
			utxos[i] = "0"
		}
	}
	return utxos, nil
}

func coinHashes(ctx context.Context, coins []*types.ZetoCoin) ([]pldtypes.HexUint256, error) {
	hashes := make([]pldtypes.HexUint256, len(coins))
	for i, coin := range coins {
		hash, err := coin.Hash(ctx)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorParseOutputStates, err)
		}
		hashes[i] = *hash
	}
	return hashes, nil
}

func utxosFromStates(ctx context.Context, states []*prototk.EndorsableState, desiredSize int, isInputs bool) ([]string, error) {
	utxos := make([]string, desiredSize)
	for i := 0; i < desiredSize; i++ {
		if i < len(states) {
			msgTemplate := msgs.MsgErrorParseInputStates
			if !isInputs {
				msgTemplate = msgs.MsgErrorParseOutputStates
			}
			state := states[i]
			coin, err := makeCoin(state.StateDataJson)
			if err != nil {
				return nil, i18n.NewError(ctx, msgTemplate, err)
			}
			hash, err := coin.Hash(ctx)
			if err != nil {
				return nil, i18n.NewError(ctx, msgTemplate, err)
			}
			utxos[i] = hash.String()
		} else {
			utxos[i] = "0"
		}
	}
	return utxos, nil
}

func generateMerkleProofs(ctx context.Context, smtSpec *common.MerkleTreeSpec, indexes []*big.Int, targetSize int) (*corepb.MerkleProofObject, error) {
	// verify that the input UTXOs have been indexed by the Merkle tree DB
	// and generate a merkle proof for each
	mtRoot := smtSpec.Tree.Root()
	proofs, _, err := smtSpec.Tree.GenerateProofs(ctx, indexes, mtRoot)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateMTP, err)
	}
	var mps []*corepb.MerkleProof
	var enabled []bool
	for i, proof := range proofs {
		cp, err := proof.ToCircomVerifierProof(indexes[i], indexes[i], mtRoot, smtSpec.Levels)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorConvertToCircomProof, err)
		}
		proofSiblings := make([]string, len(cp.Siblings)-1)
		for i, s := range cp.Siblings[0 : len(cp.Siblings)-1] {
			proofSiblings[i] = s.BigInt().Text(16)
		}
		p := corepb.MerkleProof{
			Nodes: proofSiblings,
		}
		mps = append(mps, &p)
		enabled = append(enabled, true)
	}
	// if the proofs are less than the target size, we need to fill the rest with empty proofs
	size := len(mps)
	for i := size; i < targetSize; i++ {
		mps = append(mps, smtSpec.EmptyProof)
		enabled = append(enabled, false)
	}
	smtProof := &corepb.MerkleProofObject{
		Root:         mtRoot.BigInt().Text(16),
		MerkleProofs: mps,
		Enabled:      enabled,
	}

	return smtProof, nil
}

func makeLeafIndexesFromCoins(ctx context.Context, inputCoins []*types.ZetoCoin, mt core.SparseMerkleTree, hasher utxocore.Hasher) ([]*big.Int, error) {
	var indexes []*big.Int
	for _, coin := range inputCoins {
		pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(coin.Owner.String())
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorLoadOwnerPubKey, err)
		}
		// Create a new fungible node for the coin, to check existence
		// in the Merkle tree. The index is calculated from the coin's
		// amount, owner and salt.
		idx := node.NewFungible(coin.Amount.Int(), pubKey, coin.Salt.Int(), hasher)
		leaf, err := node.NewLeafNode(idx, nil)
		if err != nil {
			return nil, i18n.NewError(ctx, pldmsgs.MsgErrorNewLeafNode, err)
		}
		// Check if the leaf exists in the Merkle tree
		n, err := mt.GetNode(ctx, leaf.Ref())
		if err != nil {
			// TODO: deal with when the node is not found in the DB tables for the tree
			// e.g because the transaction event hasn't been processed yet
			return nil, i18n.NewError(ctx, pldmsgs.MsgErrorQueryLeafNode, leaf.Ref().Hex(), err)
		}
		// Check if the index of the node returned from the merkle tree
		// matches the expected index calculated from the coin's amount, owner and salt.
		hash, err := coin.Hash(ctx)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorHashInputState, err)
		}
		if n.Index().BigInt().Cmp(hash.Int()) != 0 {
			expectedIndex, err := node.NewNodeIndexFromBigInt(hash.Int(), hasher)
			if err != nil {
				return nil, i18n.NewError(ctx, pldmsgs.MsgErrorNewNodeIndex, err)
			}
			// we have found a node in the tree based on its primary key (ref),
			// but the node's index doesn't match the expected index based on
			// the coin's amount, owner and salt. This is an error situation
			return nil, i18n.NewError(ctx, msgs.MsgErrorHashMismatch, leaf.Ref().Hex(), n.Index().BigInt().Text(16), n.Index().Hex(), hash.HexString0xPrefix(), expectedIndex.Hex())
		}
		indexes = append(indexes, n.Index().BigInt())
	}
	return indexes, nil
}

func makeLeafIndexesFromCoinOwners(ctx context.Context, inputOwner string, outputCoins []*types.ZetoCoin) ([]*big.Int, error) {
	indexes := make([]*big.Int, len(outputCoins)+1) // +1 for the input owner
	// the first index is for the input owner
	pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(inputOwner)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorLoadOwnerPubKey, err)
	}
	hash, err := poseidon.Hash([]*big.Int{pubKey.X, pubKey.Y})
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorHashInputState, err)
	}
	indexes[0] = hash
	// the rest of the indexes are for the output coins
	outputIndexes, err := makeLeafIndexesFromOutputOwners(ctx, outputCoins)
	if err != nil {
		return nil, err
	}
	copy(indexes[1:], outputIndexes)
	return indexes, nil
}

// makeLeafIndexesFromOutputOwners returns the identities (KYC) tree leaf index of each output coin's owner.
func makeLeafIndexesFromOutputOwners(ctx context.Context, outputCoins []*types.ZetoCoin) ([]*big.Int, error) {
	indexes := make([]*big.Int, len(outputCoins))
	for i, coin := range outputCoins {
		pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(coin.Owner.String())
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorLoadOwnerPubKey, err)
		}
		hash, err := poseidon.Hash([]*big.Int{pubKey.X, pubKey.Y})
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorHashOutputState, err)
		}
		indexes[i] = hash
	}
	return indexes, nil
}

// merkleTreeContext identifies the Merkle trees of a token contract (the UTXO, locked-UTXO and KYC trees) and how
// to read them from the state store, for building the Merkle proofs that nullifier and KYC circuits need.
type merkleTreeContext struct {
	callbacks            plugintk.DomainCallbacks
	merkleTreeRootSchema *prototk.StateSchema
	merkleTreeNodeSchema *prototk.StateSchema
	stateQueryContext    string
	tokenName            string
	contractAddress      *pldtypes.EthAddress
}

func newMerkleTreeContext(callbacks plugintk.DomainCallbacks, schemas *common.StateSchemas, tokenName, stateQueryContext string, contractAddress *pldtypes.EthAddress) merkleTreeContext {
	return merkleTreeContext{
		callbacks:            callbacks,
		merkleTreeRootSchema: schemas.MerkleTreeRootSchema,
		merkleTreeNodeSchema: schemas.MerkleTreeNodeSchema,
		stateQueryContext:    stateQueryContext,
		tokenName:            tokenName,
		contractAddress:      contractAddress,
	}
}

func (m *merkleTreeContext) treeSpec(ctx context.Context, smtName string, smtType smt.MerkleTreeType) (*common.MerkleTreeSpec, error) {
	return common.NewMerkleTreeSpec(ctx, smtName, smtType, m.callbacks, m.merkleTreeRootSchema.Id, m.merkleTreeNodeSchema.Id, m.stateQueryContext)
}

// statesTree loads the tree of unlocked UTXOs, or of locked UTXOs when forLockedStates is true.
func (m *merkleTreeContext) statesTree(ctx context.Context, forLockedStates bool) (*common.MerkleTreeSpec, error) {
	if forLockedStates {
		return m.treeSpec(ctx, zetosmt.MerkleTreeNameForLockedStates(m.tokenName, m.contractAddress), smt.LockedStatesTree)
	}
	return m.treeSpec(ctx, zetosmt.MerkleTreeName(m.tokenName, m.contractAddress), smt.StatesTree)
}

// kycStatesTree loads the tree of KYC-registered owner public keys.
func (m *merkleTreeContext) kycStatesTree(ctx context.Context) (*common.MerkleTreeSpec, error) {
	return m.treeSpec(ctx, zetosmt.MerkleTreeNameForKycStates(m.tokenName, m.contractAddress), smt.KycStatesTree)
}

// transferProvingRequest holds the inputs to formatTransferProvingRequest.
type transferProvingRequest struct {
	merkleTreeContext
	hasher utxocore.Hasher

	inputCoins  []*types.ZetoCoin
	outputCoins []*types.ZetoCoin
	// the domain circuit for the operation (e.g. transfer vs transferLocked)
	circuit *zetosignerapi.Circuit
	// selects the SMT used for nullifier Merkle proofs when circuit.UsesNullifiers is true:
	// false = unlocked UTXO tree (transfer, createLock, legacy lock, v0.5 spendLock), true = locked-output tree
	// (transferLocked with nullifier-based locked inputs)
	smtFromLockedStatesTree bool
	// when non-empty, sets lockDelegate in the nullifier extras; set it only when the target circuit expects it
	// (not anon_nullifier_transfer createLock — see zeto_anon_nullifier.ts)
	delegate string
}

// formatTransferProvingRequest formats the proving request for a fungible transfer, lock (legacy), createLock,
// transferLocked, or spendLock.
func formatTransferProvingRequest(ctx context.Context, r *transferProvingRequest) ([]byte, error) {
	inputSize := common.GetCircuitSize(len(r.inputCoins), len(r.outputCoins))
	inputCommitments := make([]string, inputSize)
	inputValues := make([]string, inputSize)
	inputSalts := make([]string, inputSize)
	inputOwner := r.inputCoins[0].Owner.String()
	for i := 0; i < inputSize; i++ {
		if i < len(r.inputCoins) {
			coin := r.inputCoins[i]
			hash, err := coin.Hash(ctx)
			if err != nil {
				return nil, i18n.NewError(ctx, msgs.MsgErrorHashInputState, err)
			}
			inputCommitments[i] = hash.Int().Text(16)
			inputValues[i] = coin.Amount.Int().Text(10)
			inputSalts[i] = coin.Salt.Int().Text(16)
		} else {
			inputCommitments[i] = "0"
			inputValues[i] = "0"
			inputSalts[i] = "0"
		}
	}

	outputValues := make([]string, inputSize)
	outputSalts := make([]string, inputSize)
	outputOwners := make([]string, inputSize)
	for i := 0; i < inputSize; i++ {
		if i < len(r.outputCoins) {
			coin := r.outputCoins[i]
			outputValues[i] = coin.Amount.Int().Text(10)
			outputSalts[i] = coin.Salt.Int().Text(16)
			outputOwners[i] = coin.Owner.String()
		} else {
			outputValues[i] = "0"
			outputSalts[i] = "0"
			// Match zeto-js prepareProof + inflateOwners: padded output slots reuse the first
			// output owner's BabyJub key (not an empty string), so the witness matches on-chain padding.
			outputOwners[i] = outputOwners[0]
		}
	}

	var extras []byte
	if r.circuit.UsesNullifiers {
		smtProof, err := r.smtProofForInputs(ctx, r.hasher, r.inputCoins, r.smtFromLockedStatesTree, inputSize)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateMTP, err)
		}

		var extrasObj proto.Message
		if !r.circuit.UsesKyc {
			extrasObj = &corepb.ProvingRequestExtras_Nullifiers{
				SmtProof: smtProof,
			}
			if r.delegate != "" {
				extrasObj.(*corepb.ProvingRequestExtras_Nullifiers).Delegate = r.delegate
			}
		} else {
			// for KYC, we need the additional proof for the KYC states
			smtProofKyc, err := r.smtProofForOwners(ctx, inputOwner, r.outputCoins, inputSize+1)
			if err != nil {
				return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateMTP, err)
			}

			extrasObj = &corepb.ProvingRequestExtras_NullifiersKyc{
				SmtUtxoProof: smtProof,
				SmtKycProof:  smtProofKyc,
			}
			if r.delegate != "" {
				extrasObj.(*corepb.ProvingRequestExtras_NullifiersKyc).Delegate = r.delegate
			}
		}
		protoExtras, err := proto.Marshal(extrasObj)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalExtraObj, err)
		}
		extras = protoExtras
	} else if r.circuit.UsesKyc && !r.circuit.UsesNullifiers {
		// KYC without nullifiers (the KYC tokens' transferLocked circuit): the circuit has no UTXO tree inputs, so only
		// the identities (KYC) tree proof is sent
		smtProofKyc, err := r.smtProofForOwners(ctx, inputOwner, r.outputCoins, inputSize+1)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateMTP, err)
		}
		extrasObj := &corepb.ProvingRequestExtras_NullifiersKyc{
			SmtKycProof: smtProofKyc,
		}
		if r.delegate != "" {
			extrasObj.Delegate = r.delegate
		}
		protoExtras, err := proto.Marshal(extrasObj)
		if err != nil {
			return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalExtraObj, err)
		}
		extras = protoExtras
	}
	tokenSecrets, err := marshalTokenSecrets(inputValues, outputValues)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMarshalValuesFungible, err)
	}
	payload := &corepb.ProvingRequest{
		Circuit: r.circuit.ToProto(),
		Common: &corepb.ProvingRequestCommon{
			InputCommitments: inputCommitments,
			InputSalts:       inputSalts,
			InputOwner:       inputOwner,
			OutputSalts:      outputSalts,
			OutputOwners:     outputOwners,
			TokenSecrets:     tokenSecrets,
			TokenType:        corepb.TokenType_fungible,
		},
	}
	if extras != nil {
		payload.Extras = extras
	}
	return proto.Marshal(payload)
}

// smtProofForInputs generates the Merkle proofs that the input coins are in the unlocked (or, with forLockedStates,
// the locked) UTXO tree, padded to targetSize.
func (m *merkleTreeContext) smtProofForInputs(ctx context.Context, hasher utxocore.Hasher, inputCoins []*types.ZetoCoin, forLockedStates bool, targetSize int) (*corepb.MerkleProofObject, error) {
	mt, err := m.statesTree(ctx, forLockedStates)
	if err != nil {
		return nil, err
	}
	indexes, err := makeLeafIndexesFromCoins(ctx, inputCoins, mt.Tree, hasher)
	if err != nil {
		return nil, err
	}
	return generateMerkleProofs(ctx, mt, indexes, targetSize)
}

// smtProofForOwners generates the Merkle proofs that the input owner and the output coin owners are in the KYC tree,
// padded to targetSize.
func (m *merkleTreeContext) smtProofForOwners(ctx context.Context, inputOwner string, outputCoins []*types.ZetoCoin, targetSize int) (*corepb.MerkleProofObject, error) {
	mt, err := m.kycStatesTree(ctx)
	if err != nil {
		return nil, err
	}
	indexes, err := makeLeafIndexesFromCoinOwners(ctx, inputOwner, outputCoins)
	if err != nil {
		return nil, err
	}
	return generateMerkleProofs(ctx, mt, indexes, targetSize)
}

// smtProofForOutputOwners generates the Merkle proofs that the output coin owners are in the KYC tree, padded to
// targetSize. Deposit has no input owner, unlike smtProofForOwners.
func (m *merkleTreeContext) smtProofForOutputOwners(ctx context.Context, outputCoins []*types.ZetoCoin, targetSize int) (*corepb.MerkleProofObject, error) {
	mt, err := m.kycStatesTree(ctx)
	if err != nil {
		return nil, err
	}
	indexes, err := makeLeafIndexesFromOutputOwners(ctx, outputCoins)
	if err != nil {
		return nil, err
	}
	return generateMerkleProofs(ctx, mt, indexes, targetSize)
}

// trimZeroUtxos drops "0" padding from utxosFromOutputStates slices before on-chain lock/createLock/spendLock calldata.
// The pool re-pads inside checkAndPadCommitments; raw array lengths must not force the batch verifier when the proof is 2×2 anon.
func trimZeroUtxos(utxos []string) []string {
	trimmed := make([]string, 0, len(utxos))
	for _, utxo := range utxos {
		if utxo != "0" {
			trimmed = append(trimmed, utxo)
		}
	}
	return trimmed
}

// lockTransitionOutputCoinsForProof orders change (unlocked) and locked mint outputs to match the on-chain vector passed
// to verifyProof after concatenating lock() / createLock args (see types.LockTransitionVerifierOutputOrderLockedFirst).
func lockTransitionOutputCoinsForProof(variant types.ZetoVariant, unlockedChange, locked []*types.ZetoCoin) []*types.ZetoCoin {
	if types.LockTransitionVerifierOutputOrderLockedFirst(variant) {
		return slices.Concat(locked, unlockedChange)
	}
	return slices.Concat(unlockedChange, locked)
}

func getAlgoZetoSnarkBJJ(name string) string {
	return zetosignerapi.AlgoDomainZetoSnarkBJJ(name)
}

// qualifiedRecipients returns copies of the recipients (skipping nil entries) with each To fully qualified, using the
// sender's node for a recipient given without one. tx.Transaction.From always reaches the domain fully qualified with
// the local node (the TX manager and testbed both qualify it), so this matches how Paladin resolves the bare identity.
func qualifiedRecipients(ctx context.Context, recipients []*types.FungibleTransferParamEntry, txFrom string) ([]*types.FungibleTransferParamEntry, error) {
	senderNode, err := pldtypes.PrivateIdentityLocator(txFrom).Node(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]*types.FungibleTransferParamEntry, 0, len(recipients))
	for _, r := range recipients {
		if r == nil {
			continue
		}
		to, err := pldtypes.PrivateIdentityLocator(r.To).FullyQualified(ctx, senderNode)
		if err != nil {
			return nil, err
		}
		entry := *r
		entry.To = to.String()
		out = append(out, &entry)
	}
	return out, nil
}

// cancelRecipientsForLockInfo returns the single owner return entry for cancelLock (locked collateral total).
func cancelRecipientsForLockInfo(owner string, lockedTotal *pldtypes.HexUint256) []*types.FungibleTransferParamEntry {
	return []*types.FungibleTransferParamEntry{{To: owner, Amount: lockedTotal}}
}

// spendRecipientsForLockInfo returns createLock recipients with Paladin To lookups fully qualified (see
// qualifiedRecipients), so spendLock assemble can resolve BJJ verifiers from Init.
func spendRecipientsForLockInfo(ctx context.Context, params *types.CreateLockParams, txFrom string) ([]*types.FungibleTransferParamEntry, error) {
	if params == nil {
		return []*types.FungibleTransferParamEntry{}, nil
	}
	return qualifiedRecipients(ctx, params.Recipients, txFrom)
}

// marshalTokenSecrets encodes the coin values for the prover. The values are base-10 strings, so that they keep their
// full precision; a padding slot carries "0".
func marshalTokenSecrets(input, output []string) ([]byte, error) {
	return json.Marshal(corepb.TokenSecrets_Fungible{InputValues: input, OutputValues: output})
}

// newRemainderAmount returns the amount of the remainder (change) coin for inputs that total more than is being
// spent. The remainder is an output of the proof, so it has the same upper bound as every other output: the circuits
// only accept output values in [0, 2^100). Inputs can legitimately total more than that (each is below 2^100, and up
// to MAX_INPUT_COUNT are used), so this is checked here rather than left to fail in witness generation.
func newRemainderAmount(ctx context.Context, remainder *big.Int) (*pldtypes.HexUint256, error) {
	if remainder.Cmp(MAX_TRANSFER_AMOUNT) >= 0 {
		return nil, i18n.NewError(ctx, msgs.MsgRemainderAmountInRange, remainder.Text(10))
	}
	return (*pldtypes.HexUint256)(new(big.Int).Set(remainder)), nil
}
