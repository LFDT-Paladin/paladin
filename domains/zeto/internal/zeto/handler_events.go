// Event indexing (HandleEventBatch): legacy zeto-contracts ~v0.2.x pools emit UTXOsLocked and UTXOTransferWithEncryptedValues.
// v0.5-style pools emit ZetoLockCreated / ZetoLockSpent / ZetoLockCancelled. UTXOTransferWithMlkemEncryptedValues is omitted until Paladin ships a token that uses ML-KEM transfers (see IZeto_V1 ABI).
//
// Nullifier (SMT) semantics: legacy UTXOsLocked records unlocked outputs in the main state SMT and locked outputs in the locked SMT.
// For v0.5 ZetoLock* events, only unlocked outputs feed the nullifier SMT; locked outputs are tracked as locked UTXOs off-tree (v0.5 spendLock does not use nullifier proofs over locked inputs). Locked inputs on spend/cancel events are not inserted into either SMT here.
//
// Spent and confirmed state IDs are derived from uint256 UTXO roots in events plus Paladin ZetoTransactionData_V0 in the data payload.
// Generic LockCreated (bytes32 lockId) registry events are not UTXO state events and are ignored here.
//
// Token implementations exercised in CI-style integration coverage are listed in domains/integration-test/zeto_fungible_test.go
// (Zeto_Anon, Zeto_AnonEnc, Zeto_AnonNullifier, Zeto_AnonNullifierKyc and batch variants) and domains/integration-test/zeto_nonfungible_test.go (Zeto_NfAnon).

package zeto

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/i18n"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/common/go/pkg/pldmsgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/msgs"
	"github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/common"
	signercommon "github.com/LFDT-Paladin/paladin/domains/zeto/internal/zeto/signer/common"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/prototk"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/smt"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/core"
	"github.com/LFDT-Paladin/smt/pkg/sparse-merkle-tree/node"
	"github.com/iden3/go-iden3-crypto/poseidon"
)

func (z *Zeto) recordTransactionInfo(ev *prototk.OnChainEvent, txData *types.ZetoTransactionData_V0, res *prototk.HandleEventBatchResponse) {
	res.TransactionsComplete = append(res.TransactionsComplete, &prototk.CompletedTransaction{
		TransactionId: txData.TransactionID.String(),
		Location:      ev.Location,
	})
	for _, state := range txData.InfoStates {
		res.InfoStates = append(res.InfoStates, &prototk.StateUpdate{
			Id:            state.String(),
			TransactionId: txData.TransactionID.String(),
		})
	}
}

// eventTransactionData returns the Paladin transaction data envelope carried in an event's `data`, or nil when the
// event was not emitted by a Paladin transaction: the pools are ordinary public contracts, so anyone can call them
// directly (deposit in particular is open to any account) with whatever `data` they like.
//
// A nil return only means there is no Paladin transaction to complete and no states to confirm against one. The caller
// must still apply the event's effect on the pool's merkle tree (see smtTransactionID): the contract has already
// inserted the outputs into its own tree, and a local tree that misses any of them never reproduces an on-chain root
// again, which fails every later nullifier proof for the pool on this node.
func eventTransactionData(ctx context.Context, eventName string, ev *prototk.OnChainEvent, data pldtypes.HexBytes) *types.ZetoTransactionData_V0 {
	txData, err := decodeTransactionData(ctx, data)
	if err != nil {
		log.L(ctx).Warnf("%s event at %s has invalid Paladin transaction data (%s): %s. Treating as a non-Paladin transaction", eventName, ev.Location, data, err)
		return nil
	}
	if txData == nil {
		log.L(ctx).Infof("%s event at %s has no Paladin transaction data. Treating as a non-Paladin transaction", eventName, ev.Location)
	}
	return txData
}

// smtTransactionID is the transaction ID that the merkle tree nodes added for an event are attributed to. Events from
// non-Paladin transactions have none, so their nodes use the zero ID (as handleIdentityRegisteredEvent does).
func smtTransactionID(txData *types.ZetoTransactionData_V0) pldtypes.Bytes32 {
	if txData == nil {
		return pldtypes.Bytes32{}
	}
	return txData.TransactionID
}

func (z *Zeto) handleMintEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var mint MintEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &mint); err == nil {
		txData := eventTransactionData(ctx, "UTXOMint", ev, mint.Data)
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, nil, mint.Outputs); err != nil {
				return err
			}
		}
		if common.IsNullifiersToken(tokenName) {
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), mint.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOMint", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal mint event: %s", err)
	}
	return nil
}

func (z *Zeto) handleTransferEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var transfer TransferEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &transfer); err == nil {
		txData := eventTransactionData(ctx, "UTXOTransfer", ev, transfer.Data)
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, transfer.Inputs, transfer.Outputs); err != nil {
				return err
			}
		}
		if common.IsNullifiersToken(tokenName) {
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), transfer.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOTransfer", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal transfer event: %s", err)
	}
	return nil
}

func (z *Zeto) handleTransferWithEncryptionEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var transfer TransferWithEncryptedValuesEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &transfer); err == nil {
		txData := eventTransactionData(ctx, "UTXOTransferWithEncryptedValues", ev, transfer.Data)
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, transfer.Inputs, transfer.Outputs); err != nil {
				return err
			}
		}
		if common.IsNullifiersToken(tokenName) {
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), transfer.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOTransferWithEncryptedValues", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal transfer event: %s", err)
	}
	return nil
}

func (z *Zeto) handleWithdrawEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var withdraw WithdrawEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &withdraw); err == nil {
		txData := eventTransactionData(ctx, "UTXOWithdraw", ev, withdraw.Data)
		outputs := []pldtypes.HexUint256{withdraw.Output}
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, withdraw.Inputs, outputs); err != nil {
				return err
			}
		}
		if common.IsNullifiersToken(tokenName) {
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOWithdraw", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal withdraw event: %s", err)
	}
	return nil
}

// handleLockedEvent indexes legacy UTXOsLocked (~v0.2.x): nullifier tokens write unlocked outputs to the main SMT and locked outputs to the locked SMT.
func (z *Zeto) handleLockedEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, smtTreeForLocked *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var lock LockedEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &lock); err == nil {
		txData := eventTransactionData(ctx, "UTXOsLocked", ev, lock.Data)
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, lock.Inputs, slices.Concat(lock.Outputs, lock.LockedOutputs)); err != nil {
				return err
			}
		}
		if common.IsNullifiersToken(tokenName) {
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), lock.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOsLocked", err)
			}
			err = z.updateMerkleTree(ctx, smtTreeForLocked.Tree, smtTreeForLocked.Storage, smtTransactionID(txData), lock.LockedOutputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "UTXOsLocked", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal lock event: %s", err)
	}
	return nil
}

// handleZetoLockCreatedEvent indexes ILockableCapability v0.5 lock creation.
// Unlocked outputs participate in the nullifier SMT for nullifier tokens; locked outputs do not (they are locked UTXOs, not SMT leaves).
func (z *Zeto) handleZetoLockCreatedEvent(ctx context.Context, stateQueryContext string, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var lock ZetoLockCreatedEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &lock); err == nil {
		txData := eventTransactionData(ctx, "ZetoLockCreated", ev, lock.Data)
		if txData != nil {
			z.recordTransactionInfo(ev, txData, res)
			if err := appendEventStates(ctx, res, txData.TransactionID, lock.Inputs, slices.Concat(lock.Outputs, lock.LockedOutputs)); err != nil {
				return err
			}
			res.ConfirmedStates = append(res.ConfirmedStates, parseStateUpdatesFromBytes32(txData.TransactionID, []pldtypes.Bytes32{lock.LockId})...)
		}
		if common.IsNullifiersToken(tokenName) {
			// the locked outputs are not added to the nullifier SMT, because they are not spent with nullifiers
			// but spent directly with their commitment IDs
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, smtTransactionID(txData), lock.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "ZetoLockCreated", err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal ZetoLockCreated event: %s", err)
	}
	return nil
}

// spendLockInfoState marks the lock-info state spent when a lock is spent or cancelled (Noto OldLockState).
//
// The lock-info state's ID is the lock ID (see fungible.makeNewLockInfoState), so the spend is recorded straight from
// the event, without looking the state up. A lookup would only see the state if it is confirmed and unspent in the DB,
// which misses two cases: a lock created earlier in the same event batch (its confirm record from
// handleZetoLockCreatedEvent is not written until the batch completes), and nodes that do not hold the lock-info
// private data. As with the confirm record, every node records the spend, and core applies it to the state's
// availability whenever the data arrives.
func spendLockInfoState(lockID, txID pldtypes.Bytes32, res *prototk.HandleEventBatchResponse) {
	if lockID.IsZero() {
		return
	}
	res.SpentStates = append(res.SpentStates, parseStateUpdatesFromBytes32(txID, []pldtypes.Bytes32{lockID})...)
}

// handleZetoLockSpentLikeEvent indexes ZetoLockSpent / ZetoLockCancelled.
// Only unlocked outputs are added to the nullifier SMT; locked inputs/outputs use direct locked-UTXO semantics (no locked SMT updates here).
func (z *Zeto) handleZetoLockSpentLikeEvent(ctx context.Context, smtTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse, eventName string) error {
	var payload ZetoLockSpentLikeEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &payload); err == nil {
		txData := eventTransactionData(ctx, eventName, ev, payload.Data)
		// Without the Paladin envelope, the spend is still attributed to the txId in the event, so that prepared
		// states reconcile. With neither there is no transaction to attribute states to, but the unlocked outputs
		// are in the contract's merkle tree all the same, so they are still added below.
		txID := payload.TxId
		if txData != nil {
			txID = txData.TransactionID
			z.recordTransactionInfo(ev, txData, res)
		} else if !txID.IsZero() {
			res.TransactionsComplete = append(res.TransactionsComplete, &prototk.CompletedTransaction{
				TransactionId: txID.String(),
				Location:      ev.Location,
			})
		}
		if !txID.IsZero() {
			if err := appendEventStates(ctx, res, txID, payload.LockedInputs, slices.Concat(payload.Outputs, payload.LockedOutputs)); err != nil {
				return err
			}
			spendLockInfoState(payload.LockId, txID, res)
		}
		if common.IsNullifiersToken(tokenName) {
			// the locked outputs are not added to the nullifier SMT, because they are not spent with nullifiers
			// but spent directly with their commitment IDs
			err := z.updateMerkleTree(ctx, smtTree.Tree, smtTree.Storage, txID, payload.Outputs)
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, eventName, err)
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal %s event: %s", eventName, err)
	}
	return nil
}

func (z *Zeto) handleIdentityRegisteredEvent(ctx context.Context, smtKycTree *common.MerkleTreeSpec, ev *prototk.OnChainEvent, tokenName string, res *prototk.HandleEventBatchResponse) error {
	var registered IdentityRegisteredEvent
	if err := json.Unmarshal([]byte(ev.DataJson), &registered); err == nil {
		txData, err := decodeTransactionData(ctx, registered.Data)
		if err != nil || txData == nil {
			txId := pldtypes.MustParseBytes32("0000000000000000000000000000000000000000000000000000000000000000")
			log.L(ctx).Infof("IdentityRegistered event [publicKey=%+v] has no tx data. Inserting zero tx ID", &registered.PublicKey)
			txData = &types.ZetoTransactionData_V0{
				TransactionID: txId,
				InfoStates:    []pldtypes.Bytes32{},
			}
		}
		if common.IsKycToken(tokenName) {
			// calculate the Poseidon hash of the public key, to use as the leaf node index and value in the SMT
			publicKeyHash, err := poseidon.Hash([]*big.Int{registered.PublicKey[0].Int(), registered.PublicKey[1].Int()})
			if err != nil {
				return i18n.NewError(ctx, msgs.MsgErrorHandleEvents, fmt.Sprintf("IdentityRegistered. %s", err))
			}
			err = z.updateMerkleTree(ctx, smtKycTree.Tree, smtKycTree.Storage, txData.TransactionID, []pldtypes.HexUint256{*pldtypes.MustParseHexUint256("0x" + publicKeyHash.Text(16))})
			if err != nil {
				// Check if this is a "key already exists" error - if so, treat it as success for idempotency
				if strings.Contains(err.Error(), "key already exists") || strings.Contains(err.Error(), "already exists") {
					log.L(ctx).Infof("Identity with publicKey=%+v is already registered in KYC tree - treating as success", &registered.PublicKey)
				} else {
					return i18n.NewError(ctx, msgs.MsgErrorUpdateSMT, "IdentityRegistered", err)
				}
			}
		}
	} else {
		log.L(ctx).Errorf("Failed to unmarshal IdentityRegistered event: %s", err)
	}
	return nil
}

func (z *Zeto) updateMerkleTree(ctx context.Context, tree core.SparseMerkleTree, storage smt.StatesStorage, txID pldtypes.Bytes32, outputs []pldtypes.HexUint256) error {
	storage.SetTransactionId(txID.HexString0xPrefix())
	for _, out := range outputs {
		if out.NilOrZero() {
			continue
		}
		err := z.addOutputToMerkleTree(ctx, tree, out)
		if err != nil {
			return err
		}
	}
	return nil
}

func (z *Zeto) addOutputToMerkleTree(ctx context.Context, tree core.SparseMerkleTree, output pldtypes.HexUint256) error {
	idx, err := node.NewNodeIndexFromBigInt(output.Int(), signercommon.GetHasher())
	if err != nil {
		return i18n.NewError(ctx, pldmsgs.MsgErrorNewNodeIndex, output.String(), err)
	}
	n := node.NewIndexOnly(idx)
	leaf, err := node.NewLeafNode(n, nil)
	if err != nil {
		return i18n.NewError(ctx, pldmsgs.MsgErrorNewLeafNode, err)
	}
	err = tree.AddLeaf(ctx, leaf)
	if err != nil {
		return i18n.NewError(ctx, pldmsgs.MsgErrorAddLeafNode, err)
	}
	return nil
}

func parseStatesFromEvent(ctx context.Context, txID pldtypes.Bytes32, states []pldtypes.HexUint256) ([]*prototk.StateUpdate, error) {
	refs := make([]*prototk.StateUpdate, 0, len(states))
	for _, state := range states {
		if state.NilOrZero() {
			// The UTXO arrays in the events are padded out to the size the circuit requires, so a zero
			// entry is padding and not a state. Recording it as spent or confirmed leaves the
			// transaction permanently waiting on a state that will never exist, which in turn stops its
			// domain receipt from ever being built.
			continue
		}
		id, err := state.Bytes32(ctx)
		if err != nil {
			return nil, err
		}
		refs = append(refs, &prototk.StateUpdate{
			Id:            id.String(),
			TransactionId: txID.String(),
		})
	}
	return refs, nil
}

func appendEventStates(ctx context.Context, res *prototk.HandleEventBatchResponse, txID pldtypes.Bytes32, spent, confirmed []pldtypes.HexUint256) error {
	spentRefs, err := parseStatesFromEvent(ctx, txID, spent)
	if err != nil {
		return err
	}
	confirmedRefs, err := parseStatesFromEvent(ctx, txID, confirmed)
	if err != nil {
		return err
	}
	res.SpentStates = append(res.SpentStates, spentRefs...)
	res.ConfirmedStates = append(res.ConfirmedStates, confirmedRefs...)
	return nil
}

func parseStateUpdatesFromBytes32(txID pldtypes.Bytes32, states []pldtypes.Bytes32) []*prototk.StateUpdate {
	refs := make([]*prototk.StateUpdate, len(states))
	for i, state := range states {
		refs[i] = &prototk.StateUpdate{
			Id:            state.String(),
			TransactionId: txID.String(),
		}
	}
	return refs
}

func formatErrors(errors []string) string {
	msg := fmt.Sprintf("(failures=%d)", len(errors))
	for i, err := range errors {
		msg = fmt.Sprintf("%s. [%d]%s", msg, i, err)
	}
	return msg
}

// decodeTransactionData decodes the Paladin ZetoTransactionData_V0 envelope that the domain's Prepare puts in the
// outer `data` of every transaction (see common.EncodeTransactionData). The envelope is always the whole of `data`,
// starting with ZetoTransactionDataID_V0, so anything else (for example a transaction not submitted through Paladin)
// is not Paladin transaction data, and returns nil.
func decodeTransactionData(ctx context.Context, data pldtypes.HexBytes) (*types.ZetoTransactionData_V0, error) {
	if !bytes.HasPrefix(data, types.ZetoTransactionDataID_V0) {
		return nil, nil
	}
	payload := data

	var dataValues types.ZetoTransactionData_V0
	dataDecoded, err := types.ZetoTransactionDataABI_V0.DecodeABIDataCtx(ctx, payload, 4)
	if err == nil {
		var dataJSON []byte
		dataJSON, err = dataDecoded.JSON()
		if err == nil {
			err = json.Unmarshal(dataJSON, &dataValues)
		}
	}
	if err != nil {
		return nil, err
	}
	return &dataValues, nil
}
