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

package signer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/config/pkg/confutil"
	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	wtns "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/witness"
	pb "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/proto"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/cache"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/signerapi"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/core"
	"github.com/hyperledger-labs/zeto/go-sdk/pkg/key-manager/key"
	"github.com/iden3/go-rapidsnark/prover"
	"github.com/iden3/go-rapidsnark/types"
	"github.com/iden3/go-rapidsnark/witness/v2"
	"google.golang.org/protobuf/proto"
)

var defaultSnarkProverConfig = zetosignerapi.SnarkProverConfig{
	MaxProverPerCircuit: confutil.P(10),
}
var getWitnessInputs func(tokeType pb.TokenType, circuit *zetosignerapi.Circuit, extras interface{}) (witnessInputs, error) = newWitnessInputs

// snarkProver encapsulates the logic for generating SNARK proofs
type snarkProver struct {
	zkpProverConfig               *zetosignerapi.SnarkProverConfig
	circuitsCache                 cache.Cache[string, witness.Calculator]
	provingKeysCache              cache.Cache[string, []byte]
	proverCacheRWLock             sync.RWMutex
	workerPerCircuit              int
	circuitsWorkerIndexChanRWLock sync.RWMutex
	circuitsWorkerIndexChan       map[string]chan *int
	artifactsPerVariant           bool
	circuitLoader                 func(ctx context.Context, variantDir string, circuitID string, config *zetosignerapi.SnarkProverConfig) (witness.Calculator, []byte, error)
	proofGenerator                func(ctx context.Context, witness []byte, provingKey []byte) (*types.ZKProof, error)
}

// NewSnarkProver reads each variant's artifacts from a V<n>/ subdirectory of the configured directories when
// artifactsPerVariant is set, and directly from the configured directories otherwise.
func NewSnarkProver(conf *zetosignerapi.SnarkProverConfig, artifactsPerVariant bool) (signerapi.InMemorySigner, error) {
	return newSnarkProver(conf, artifactsPerVariant)
}

func newSnarkProver(conf *zetosignerapi.SnarkProverConfig, artifactsPerVariant bool) (*snarkProver, error) {
	cacheConfig := pldconf.CacheConfig{
		Capacity: confutil.P(50),
	}
	return &snarkProver{
		zkpProverConfig:         conf,
		artifactsPerVariant:     artifactsPerVariant,
		circuitsCache:           cache.NewCache[string, witness.Calculator](&cacheConfig, &cacheConfig),
		provingKeysCache:        cache.NewCache[string, []byte](&cacheConfig, &cacheConfig),
		circuitLoader:           loadCircuit,
		proofGenerator:          generateProof,
		workerPerCircuit:        confutil.Int(conf.MaxProverPerCircuit, *defaultSnarkProverConfig.MaxProverPerCircuit),
		circuitsWorkerIndexChan: make(map[string]chan *int),
	}, nil
}

func (sp *snarkProver) GetVerifier(ctx context.Context, algorithm, verifierType string, privateKey []byte) (string, error) {
	if !zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP.MatchString(algorithm) {
		return "", i18n.NewError(ctx, msgs.MsgErrorSignAlgoMismatch, algorithm, zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP)
	}
	if err := checkVerifierType(ctx, verifierType); err != nil {
		return "", err
	}
	pk, err := common.NewBabyJubJubPrivateKey(privateKey)
	if err != nil {
		return "", i18n.NewError(ctx, msgs.MsgErrorDecodePrivateKey, err)
	}
	pubKey := pk.Public()
	if verifierType == zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X {
		compressedPubkey := common.EncodeBabyJubJubPublicKey(pubKey)
		return compressedPubkey, nil
	} else {
		pubKeyComp := pubKey.Compress()
		uncompressedPubkey, err := pubKeyComp.Decompress()
		if err != nil {
			return "", i18n.NewError(ctx, msgs.MsgErrorDecodePublicKeyFromHex, err)
		}
		return strings.Join([]string{"0x" + uncompressedPubkey.X.Text(16), "0x" + uncompressedPubkey.Y.Text(16)}, ","), nil
	}
}

func (sp *snarkProver) GetMinimumKeyLen(ctx context.Context, algorithm string) (int, error) {
	if !zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP.MatchString(algorithm) {
		return -1, i18n.NewError(ctx, msgs.MsgErrorSignAlgoMismatch, algorithm, zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP)
	}
	return 32, nil
}

func (sp *snarkProver) Sign(ctx context.Context, algorithm, payloadType string, privateKey, payload []byte) ([]byte, error) {
	if !zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP.MatchString(algorithm) {
		return nil, i18n.NewError(ctx, msgs.MsgErrorSignAlgoMismatch, algorithm, zetosignerapi.ALGO_DOMAIN_ZETO_SNARK_BJJ_REGEXP)
	}
	if payloadType != zetosignerapi.PAYLOAD_DOMAIN_ZETO_SNARK {
		return nil, i18n.NewError(ctx, msgs.MsgErrorPayloadTypeMismatch, payloadType, zetosignerapi.PAYLOAD_DOMAIN_ZETO_SNARK)
	}

	keyBytes := [32]byte{}
	copy(keyBytes[:], privateKey)
	keyEntry := key.NewKeyEntryFromPrivateKeyBytes(keyBytes)

	inputs, extras, err := decodeProvingRequest(ctx, payload)
	if err != nil {
		return nil, err
	}
	// Perform proof generation
	if inputs.Circuit.Name == "" {
		return nil, i18n.NewError(ctx, msgs.MsgErrorMissingCircuitID)
	}

	circuit := getCircuit(inputs)

	// obtain a slot for the proof generation for this specific circuit
	// check whether this is a controlling channel
	sp.circuitsWorkerIndexChanRWLock.RLock()
	// Circuit names are not unique across variants, so every cache and worker-pool key is scoped by the pool's
	// variant. Without this a V1 pool could be served a V0 proving key that happens to share a name.
	variant := inputs.Circuit.GetVariant()
	circuitId := circuit.Name
	circuitKey := fmt.Sprintf("%s/%s", variantDirName(variant), circuitId)
	ccChan, chanelFound := sp.circuitsWorkerIndexChan[circuitKey]
	sp.circuitsWorkerIndexChanRWLock.RUnlock()
	if !chanelFound {
		// if not found, obtain the W&R lock and check again before initializing
		sp.circuitsWorkerIndexChanRWLock.Lock()
		ccChan, chanelFound = sp.circuitsWorkerIndexChan[circuitKey]
		if !chanelFound {
			ccChan = make(chan *int, sp.workerPerCircuit) // init token channel
			sp.circuitsWorkerIndexChan[circuitKey] = ccChan
			for i := 0; i < sp.workerPerCircuit; i++ {
				ccChan <- confutil.P(i) // add all tokens
			}
		}
		sp.circuitsWorkerIndexChanRWLock.Unlock()
	}

	var workerIndex *int
	select {
	case workerIndex = <-ccChan: // wait till there is a worker available
		defer func() {
			// put the worker index back into the queue upon function exit
			ccChan <- workerIndex
		}()
	case <-ctx.Done():
		return nil, errors.New("context cancelled")
	}

	workerID := fmt.Sprintf("%s-%d", circuitKey, workerIndex)
	// Perform proof generation
	// Read lock to check the cache
	sp.proverCacheRWLock.RLock()
	witnessCalculator, _ := sp.circuitsCache.Get(workerID)
	provingKey, _ := sp.provingKeysCache.Get(workerID)
	sp.proverCacheRWLock.RUnlock() // release the lock, happy path, 1 lock is good enough
	if witnessCalculator == nil || provingKey == nil {
		sp.proverCacheRWLock.Lock()
		// obtain the W&R lock and check again
		witnessCalculator, _ = sp.circuitsCache.Get(workerID)
		provingKey, _ = sp.provingKeysCache.Get(workerID)
		if witnessCalculator == nil || provingKey == nil {
			// the generated WASM instance can only generate one proof at a time, circuitsWorkerIndexChan is used to ensure only 1 proof request
			// is served per WASM instance at any given time
			variantDir := ""
			if sp.artifactsPerVariant {
				variantDir = variantDirName(variant)
			}
			c, p, err := sp.circuitLoader(ctx, variantDir, circuitId, sp.zkpProverConfig)
			if err != nil {
				sp.proverCacheRWLock.Unlock()
				return nil, i18n.WrapError(ctx, err, msgs.MsgErrorLoadCircuit, circuitId, variantDirName(variant))
			}
			sp.circuitsCache.Set(workerID, c)
			sp.provingKeysCache.Set(workerID, p)
			witnessCalculator = c
			provingKey = p
		}
		sp.proverCacheRWLock.Unlock()
	}

	wtns, err := calculateWitness(ctx, circuit, inputs.Common, extras, keyEntry, witnessCalculator)
	if err != nil {
		return nil, err
	}

	proof, err := sp.proofGenerator(ctx, wtns, provingKey)
	if err != nil {
		return nil, err
	}

	proofBytes, err := serializeProofResponse(circuit, inputs.Common.TokenType, proof)
	if err != nil {
		return nil, err
	}

	return proofBytes, nil
}

func getCircuit(inputs *pb.ProvingRequest) *zetosignerapi.Circuit {
	circuitId := inputs.Circuit.Name
	if len(inputs.Common.InputCommitments) > 2 {
		circuitId = getBatchCircuit(circuitId)
	}
	ret := zetosignerapi.NewCircuitFromProto(inputs.Circuit)
	ret.Name = circuitId
	return ret
}

func serializeProofResponse(circuit *zetosignerapi.Circuit, tokenType pb.TokenType, proof *types.ZKProof) ([]byte, error) {
	snark := pb.SnarkProof{}
	snark.A = proof.Proof.A
	snark.B = make([]*pb.B_Item, 0, len(proof.Proof.B))
	for _, p := range proof.Proof.B {
		bItems := pb.B_Item{}
		bItems.Items = append(bItems.Items, p...)
		snark.B = append(snark.B, &bItems)
	}
	snark.C = proof.Proof.C

	publicInputs := make(map[string]string)
	switch circuit.Type {
	case zetosignerapi.Transfer, zetosignerapi.TransferLocked:
		if tokenType == pb.TokenType_nunFungible {
			fillNonFungibleTransferPublicInputs(publicInputs, circuit, proof)
		} else {
			fillTransferPublicInputs(publicInputs, circuit, proof)
		}
	case zetosignerapi.Withdraw:
		if circuit.UsesNullifiers {
			if !IsBatchCircuit(circuit.Name) {
				publicInputs["nullifiers"] = strings.Join(proof.PubSignals[1:3], ",")
				publicInputs["root"] = proof.PubSignals[3]
			} else {
				publicInputs["nullifiers"] = strings.Join(proof.PubSignals[1:11], ",")
				publicInputs["root"] = proof.PubSignals[11]
			}
		}
	}

	res := pb.ProvingResponse{
		Proof:        &snark,
		PublicInputs: publicInputs,
	}

	return proto.Marshal(&res)
}

// fillNonFungibleTransferPublicInputs extracts the public inputs of a non-fungible transfer circuit. The nullifier
// circuit (nf_anon_nullifier_transfer) spends a single token, and its public signals are ordered as declared:
// [nullifier, root, outputCommitment].
func fillNonFungibleTransferPublicInputs(publicInputs map[string]string, circuit *zetosignerapi.Circuit, proof *types.ZKProof) {
	if circuit.UsesNullifiers {
		publicInputs["nullifier"] = proof.PubSignals[0]
		publicInputs["root"] = proof.PubSignals[1]
	}
}

func fillTransferPublicInputs(publicInputs map[string]string, circuit *zetosignerapi.Circuit, proof *types.ZKProof) {
	if circuit.UsesEncryption {
		if !IsBatchCircuit(circuit.Name) {
			publicInputs["ecdhPublicKey"] = strings.Join(proof.PubSignals[0:2], ",")
			publicInputs["encryptedValues"] = strings.Join(proof.PubSignals[2:10], ",")
			publicInputs["encryptionNonce"] = proof.PubSignals[14]
		} else {
			publicInputs["ecdhPublicKey"] = strings.Join(proof.PubSignals[0:2], ",")
			publicInputs["encryptedValues"] = strings.Join(proof.PubSignals[2:42], ",")
			publicInputs["encryptionNonce"] = proof.PubSignals[62]
		}
		return
	}
	if circuit.UsesNullifiers {
		if !IsBatchCircuit(circuit.Name) {
			publicInputs["nullifiers"] = strings.Join(proof.PubSignals[0:2], ",")
			publicInputs["root"] = proof.PubSignals[2]
		} else {
			publicInputs["nullifiers"] = strings.Join(proof.PubSignals[0:10], ",")
			publicInputs["root"] = proof.PubSignals[10]
		}
	}
}

func calculateWitness(ctx context.Context, circuit *zetosignerapi.Circuit, commonInputs *pb.ProvingRequestCommon, extras interface{}, keyEntry *core.KeyEntry, witnessCalculator witness.Calculator) ([]byte, error) {
	inputs, err := getWitnessInputs(commonInputs.TokenType, circuit, extras)
	if err != nil {
		return nil, err
	}

	// Validate the inputs
	if err := inputs.Validate(ctx, commonInputs); err != nil {
		return nil, err
	}

	// Build the common witness inputs
	if err := inputs.Build(ctx, commonInputs); err != nil {
		return nil, err
	}

	// Assemble the circuit-specific witness inputs
	witnessInputs, err := inputs.Assemble(ctx, keyEntry)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorAssembleInputs, err)
	}

	// Calculate the witness binary
	wtns, err := witnessCalculator.CalculateWTNSBin(witnessInputs, true)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorCalcWitness, err)
	}

	return wtns, nil
}

func newWitnessInputs(tokenType pb.TokenType, circuit *zetosignerapi.Circuit, extras interface{}) (witnessInputs, error) {
	switch circuit.Type {
	case zetosignerapi.Deposit:
		if !circuit.UsesKyc {
			return &wtns.DepositWitnessInputs{}, nil
		}
		kycExtras, err := extrasAs[*pb.ProvingRequestExtras_NullifiersKyc](extras, "deposit kyc")
		if err != nil {
			return nil, err
		}
		return &wtns.DepositKycWitnessInputs{Extras: kycExtras}, nil
	case zetosignerapi.Withdraw:
		if !circuit.UsesNullifiers {
			return &wtns.WithdrawWitnessInputs{}, nil
		}
		nullifierExtras, err := extrasAs[*pb.ProvingRequestExtras_Nullifiers](extras, "anon nullifier")
		if err != nil {
			return nil, err
		}
		return &wtns.WithdrawNullifierWitnessInputs{
			FungibleNullifierWitnessInputs: wtns.FungibleNullifierWitnessInputs{Extras: nullifierExtras},
		}, nil
	case zetosignerapi.Transfer, zetosignerapi.TransferLocked:
		if tokenType != pb.TokenType_fungible {
			if circuit.UsesNullifiers {
				nullifierExtras, err := extrasAs[*pb.ProvingRequestExtras_Nullifiers](extras, "non-fungible nullifier")
				if err != nil {
					return nil, err
				}
				return &wtns.NonFungibleNullifierWitnessInputs{Extras: nullifierExtras}, nil
			}
			return &wtns.NonFungibleWitnessInputs{}, nil
		}
		return newFungibleTransferWitnessInputs(circuit, extras, circuit.Type == zetosignerapi.TransferLocked)
	}

	return nil, fmt.Errorf("unsupported circuit type %s", circuit.Type)
}

// newFungibleTransferWitnessInputs selects the witness inputs for a fungible transfer or transferLocked circuit.
// The two share every variant except one: a transferLocked circuit can use KYC without nullifiers (e.g.
// anon_nullifier_kyc_transferLocked, where the locked inputs are spent by commitment, not nullifier), which has its own
// witness inputs.
func newFungibleTransferWitnessInputs(circuit *zetosignerapi.Circuit, extras interface{}, locked bool) (witnessInputs, error) {
	switch {
	case circuit.UsesEncryption:
		encExtras, err := extrasAs[*pb.ProvingRequestExtras_Encryption](extras, "encryption")
		if err != nil {
			return nil, err
		}
		return &wtns.FungibleEncWitnessInputs{Enc: encExtras}, nil
	case circuit.UsesNullifiers && circuit.UsesKyc:
		kycExtras, err := extrasAs[*pb.ProvingRequestExtras_NullifiersKyc](extras, "anon nullifier kyc")
		if err != nil {
			return nil, err
		}
		return &wtns.FungibleNullifierKycWitnessInputs{Extras: kycExtras}, nil
	case circuit.UsesNullifiers:
		nullifierExtras, err := extrasAs[*pb.ProvingRequestExtras_Nullifiers](extras, "anon nullifier")
		if err != nil {
			return nil, err
		}
		return &wtns.FungibleNullifierWitnessInputs{Extras: nullifierExtras}, nil
	case circuit.UsesKyc && locked:
		kycExtras, err := extrasAs[*pb.ProvingRequestExtras_NullifiersKyc](extras, "anon nullifier kyc transferLocked")
		if err != nil {
			return nil, err
		}
		return &wtns.FungibleLockKycWitnessInputs{Extras: kycExtras}, nil
	default:
		return &wtns.FungibleWitnessInputs{}, nil
	}
}

// extrasAs returns the proving request extras as the type the circuit needs.
func extrasAs[T any](extras interface{}, circuitDescription string) (T, error) {
	typed, ok := extras.(T)
	if !ok {
		var zero T
		return zero, fmt.Errorf("unexpected extras type for %s circuit", circuitDescription)
	}
	return typed, nil
}

func generateProof(ctx context.Context, wtns, provingKey []byte) (*types.ZKProof, error) {
	proof, err := prover.Groth16Prover(provingKey, wtns)
	if err != nil {
		return nil, i18n.NewError(ctx, msgs.MsgErrorGenerateProof, err)
	}
	return proof, nil
}

func checkVerifierType(ctx context.Context, verifierType string) error {
	supportedVerifierTypes := []string{
		zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X,
		zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_UNCOMPRESSED_0X,
	}
	if slices.Contains(supportedVerifierTypes, verifierType) {
		return nil
	}
	return i18n.NewError(ctx, msgs.MsgErrorVerifierTypeMismatch, verifierType, strings.Join(supportedVerifierTypes, ", "))
}
