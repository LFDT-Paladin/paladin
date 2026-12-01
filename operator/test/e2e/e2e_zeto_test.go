/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"time"

	_ "embed"

	"github.com/google/uuid"
	"github.com/hyperledger-firefly/signer/pkg/abi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	zetotypes "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldclient"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/solutils"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/algorithms"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/verifiers"
)

//go:embed abis/zeto/Zeto_Anon.json
var zetoAnonBuildJSON []byte

// Pools here are deployed at the domain's default variant, V1, against zeto-contracts v0.5.1 implementations, so this is
// the variant carrying createLock/spendLock (V0's lock/transferLocked no longer exist). See ZetoVariant in
// domains/zeto/pkg/types/versions.go.
var zetoFungibleABI = zetotypes.ZetoFungibleABIForVariant(zetotypes.ZetoVariant_V1)

// zetoLockInfoStateResult mirrors zetotypes.ZetoCoinState for the lock-info schema, which is where createLock
// persists the lock id this suite needs for delegateLock / spendLock.
type zetoLockInfoStateResult struct {
	ID              pldtypes.HexUint256         `json:"id"`
	ContractAddress pldtypes.EthAddress         `json:"contractAddress"`
	Data            zetotypes.ZetoLockInfoState `json:"data"`
}

// zetoDelegateLockArgsABI matches IZetoLockableCapability.ZetoDelegateLockArgs — the ABI-encoded delegateArgs
// argument of delegateLock(bytes32,bytes,address,bytes) on zeto-contracts ~v0.5.x.
var zetoDelegateLockArgsABI = abi.ParameterArray{
	{
		Type:         "tuple",
		InternalType: "struct ZetoDelegateLockArgs",
		Components: abi.ParameterArray{
			{Name: "txId", Type: "bytes32"},
		},
	},
}

// The V1 fungible tokens the operator registers (see config/samples/core_v1alpha1_transactioninvoke_zeto_register_*),
// each run through the same transfer and lock flows. Nullifier tokens hold their spendable coins behind nullifiers,
// and the KYC token also needs every party registered in its identities tree before they can transact.
var zetoTokenCases = []struct {
	tokenName   string
	isNullifier bool
	isKyc       bool
}{
	{tokenName: "Zeto_Anon"},
	{tokenName: "Zeto_AnonNullifier", isNullifier: true},
	{tokenName: "Zeto_AnonNullifierKyc", isNullifier: true, isKyc: true},
}

// zetoTxTimeout bounds how long each Zeto transaction may take to complete (or to be prepared). Most of them generate a
// zero-knowledge proof, which takes several seconds for the nullifier and KYC circuits, and longer when a node first
// loads a circuit's proving key. Waits return as soon as the transaction is done, so this only bounds slow runs.
const zetoTxTimeout = 60 * time.Second

var zetoConstructorABI = &abi.Entry{
	Type: abi.Constructor, Inputs: abi.ParameterArray{
		{Name: "tokenName", Type: "string"},
	},
}

// zetoRegisterABI is the KYC token's register(uint256[2] publicKey, bytes data), callable by the pool owner (the deployer).
var zetoRegisterABI = &abi.Entry{
	Type: abi.Function,
	Name: "register",
	Inputs: abi.ParameterArray{
		{Name: "publicKey", Type: "uint256[2]"},
		{Name: "data", Type: "bytes"},
	},
}

var _ = func() bool {
	for _, tc := range zetoTokenCases {
		describeZetoToken(tc.tokenName, tc.isNullifier, tc.isKyc)
	}
	return true
}()

func describeZetoToken(tokenType string, isNullifier, isKyc bool) {
	Describe(fmt.Sprintf("zeto - %s", tokenType), Ordered, func() {
		ctx := context.Background()
		rpc := map[string]pldclient.PaladinClient{}
		node1, node2, node3 := paladinPrefix+"1", paladinPrefix+"2", paladinPrefix+"3"
		operator := fmt.Sprintf("zeto.operator@%s", node1)
		bobID := fmt.Sprintf("bob@%s", node1)
		sallyID := fmt.Sprintf("sally@%s", node2)
		fredID := fmt.Sprintf("fred@%s", node3)

		connectNode := func(url, name string) {
			Eventually(func() bool {
				return withTimeout(func(ctx context.Context) bool {
					pld, err := pldclient.New().HTTP(ctx, &pldconf.HTTPClientConfig{URL: url})
					if err == nil {
						queriedName, err := pld.Transport().NodeName(ctx)
						Expect(err).To(BeNil())
						Expect(queriedName).To(Equal(name))
						rpc[name] = pld
					}
					return err == nil
				})
			}).Should(BeTrue())
		}

		It("waits to connect to all three nodes", func() {
			connectNode(node1HttpURL, node1)
			connectNode(node2HttpURL, node2)
			connectNode(node3HttpURL, node3)
		})

		It("checks nodes can talk to each other", func() {
			for src := range rpc {
				for dest := range rpc {
					Eventually(func() bool {
						return withTimeout(func(ctx context.Context) bool {
							verifier, err := rpc[src].PTX().ResolveVerifier(ctx, fmt.Sprintf("test@%s", dest),
								algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
							if err == nil {
								addr, err := pldtypes.ParseEthAddress(verifier)
								Expect(err).To(BeNil())
								Expect(addr).ToNot(BeNil())
							}
							return err == nil
						})
					}).Should(BeTrue())
				}
			}
		})

		var zetoContract *pldtypes.EthAddress
		It("deploys a zeto", func() {
			deploy := rpc[node1].ForABI(ctx, abi.ABI{zetoConstructorABI}).
				Private().
				Domain("zeto").
				Constructor().
				From(operator).
				Inputs(&zetotypes.InitializerParams{
					TokenName: tokenType,
				}).
				Send().
				Wait(zetoTxTimeout)
			Expect(deploy.Error()).To(BeNil())
			Expect(deploy.Receipt().ContractAddress).ToNot(BeNil())
			zetoContract = deploy.Receipt().ContractAddress
			testLog("Zeto (%s) contract %s deployed by TX %s", tokenType, zetoContract, deploy.ID())
		})

		bjjKey := func(identity, node string) pldtypes.HexBytes {
			var key pldtypes.HexBytes
			err := rpc[node].CallRPC(ctx, &key, "ptx_resolveVerifier", identity, "domain:zeto:snark:babyjubjub", "iden3_pubkey_babyjubjub_compressed_0x")
			Expect(err).To(BeNil())
			return key
		}

		if isKyc {
			It("registers the parties in the KYC identities tree", func() {
				for _, party := range []struct{ id, node string }{{bobID, node1}, {sallyID, node2}, {fredID, node3}} {
					pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(bjjKey(party.id, party.node).HexString())
					Expect(err).To(BeNil())
					register := rpc[node1].ForABI(ctx, abi.ABI{zetoRegisterABI}).
						Public().
						Function("register").
						To(zetoContract).
						From(operator).
						Inputs(map[string]any{
							"publicKey": []string{pubKey.X.String(), pubKey.Y.String()},
							"data":      "0x",
						}).
						Send().
						Wait(zetoTxTimeout)
					Expect(register.Error()).To(BeNil())
					testLog("Registered %s in the KYC identities tree (TX %s)", party.id, register.ID())
				}
			})
		}

		var zetoLockInfoSchemaID *pldtypes.Bytes32
		var zetoCoinSchemaID *pldtypes.Bytes32
		It("gets the coin and lock-info schemas", func() {
			var schemas []*pldapi.Schema
			err := rpc[node1].CallRPC(ctx, &schemas, "pstate_listSchemas", "zeto")
			Expect(err).To(BeNil())
			for _, s := range schemas {
				if s.Signature == "type=ZetoCoin(uint256 salt,bytes32 owner,uint256 amount,bool locked),labels=[owner,locked]" {
					zetoCoinSchemaID = &s.ID
				}
				// Matched on the type prefix rather than the full signature: the lock-info schema carries a dozen
				// components and pinning all of them here would break on any upstream field addition.
				if strings.HasPrefix(s.Signature, "type=ZetoLockInfoState(") {
					zetoLockInfoSchemaID = &s.ID
				}
			}
			Expect(zetoCoinSchemaID).ToNot(BeNil())
			Expect(zetoLockInfoSchemaID).ToNot(BeNil())
		})

		// spendableCoins returns the identity's unlocked coins, as its own node sees them. Nullifier tokens hold their
		// spendable coins behind nullifiers, so they are queried through those.
		spendableCoins := func(identity, node string) []*zetotypes.ZetoCoinState {
			method := "pstate_queryContractStates"
			if isNullifier {
				method = "pstate_queryContractNullifiers"
			}
			var coins []*zetotypes.ZetoCoinState
			err := rpc[node].CallRPC(ctx, &coins, method, "zeto", zetoContract, zetoCoinSchemaID,
				query.NewQueryBuilder().Equal("owner", bjjKey(identity, node)).Equal("locked", false).Limit(100).Query(),
				"confirmed")
			Expect(err).To(BeNil())
			return coins
		}
		spendableBalance := func(identity, node string) *big.Int {
			balance := big.NewInt(0)
			for _, c := range spendableCoins(identity, node) {
				balance.Add(balance, c.Data.Amount.Int())
			}
			return balance
		}
		// expectBalance waits for the identity's node to have indexed the transactions that brought its spendable
		// balance to the expected value.
		expectBalance := func(identity, node string, expected int64) {
			Eventually(func() string {
				return spendableBalance(identity, node).String()
			}, "30s", "1s").Should(Equal(with10Decimals(expected).Int().String()), "spendable balance of %s", identity)
		}
		logWallet := func(identity, node string) {
			coins := spendableCoins(identity, node)
			summary := make([]string, len(coins))
			for ic, c := range coins {
				summary[ic] = fmt.Sprintf("%s...[%s]", c.ID.String()[0:8], c.Data.Amount.Int().Text(10))
			}
			testLog("%s@%s balance=%s coins:%v", identity, node, spendableBalance(identity, node), summary)
		}

		mintToBob := func(amounts ...int64) {
			mints := make([]*zetotypes.FungibleTransferParamEntry, len(amounts))
			for i, amount := range amounts {
				mints[i] = &zetotypes.FungibleTransferParamEntry{To: bobID, Amount: with10Decimals(amount)}
			}
			txn := rpc[node1].ForABI(ctx, zetoFungibleABI).
				Private().
				Domain("zeto").
				Function("mint").
				To(zetoContract).
				From(operator).
				Inputs(&zetotypes.FungibleMintParams{Mints: mints}).
				Send().
				Wait(zetoTxTimeout)
			testLog("Zeto mint transaction %s", txn.ID())
			Expect(txn.Error()).To(BeNil())
		}

		transfer := func(from, fromNode, to string, amount int64) {
			txn := rpc[fromNode].ForABI(ctx, zetoFungibleABI).
				Private().
				Domain("zeto").
				Function("transfer").
				To(zetoContract).
				From(from).
				Inputs(&zetotypes.FungibleTransferParams{
					Transfers: []*zetotypes.FungibleTransferParamEntry{{To: to, Amount: with10Decimals(amount)}},
				}).
				Send().
				Wait(zetoTxTimeout)
			testLog("Zeto transfer transaction %s", txn.ID())
			Expect(txn.Error()).To(BeNil())
		}

		It("mints some zetos to bob on node1", func() {
			mintToBob(15, 25, 30, 42)
			expectBalance("bob", node1, 112)
			logWallet("bob", node1)
		})

		It("sends some zetos to sally on node2", func() {
			transfer(bobID, node1, sallyID, 33)
			transfer(bobID, node1, sallyID, 66)
			expectBalance("bob", node1, 13)
			expectBalance("sally", node2, 99)
		})

		It("sally on node2 sends some zetos to fred on node3", func() {
			transfer(sallyID, node2, fredID, 20)
			expectBalance("sally", node2, 79)
			expectBalance("fred", node3, 20)
			testLog("done testing zeto in isolation")
		})

		// ---- V1 locks ------------------------------------------------------------------------------------------------
		// V1 pins the spend and cancel outcomes when the lock is created. The lock is created over bob's coins on
		// node1, and bob's node also proves its spend or cancel: the private transactions are prepared there, and the
		// public legs submitted by whoever must be msg.sender (the lock creator for createLock, the current spender for
		// spendLock / cancelLock).

		// ABI only: MustLoadBuild rejects the v0.5.1 build as unlinked, since Zeto_Anon links ZetoLockableLib. Every
		// lockable pool shares the ILockableCapability createLock / delegateLock / spendLock / cancelLock entrypoints.
		zetoPoolABI := solutils.MustParseBuildABI(zetoAnonBuildJSON)

		// createLock prepares and submits a lock over bob's coins, returning its lock id, which is derived from the pool,
		// the public createLock msg.sender (bob) and the private transaction id.
		createLock := func(recipients ...*zetotypes.FungibleTransferParamEntry) pldtypes.Bytes32 {
			prepared := rpc[node1].ForABI(ctx, zetoFungibleABI).
				Private().
				Domain("zeto").
				Function("createTransferLock").
				To(zetoContract).
				From(bobID).
				Inputs(&zetotypes.CreateLockParams{
					Recipients: recipients,
					Data:       pldtypes.HexBytes{},
				}).
				Prepare().
				Wait(zetoTxTimeout)
			Expect(prepared.Error()).To(BeNil())

			public := rpc[node1].ForABI(ctx, zetoPoolABI).
				Public().
				Function("createLock").
				To(zetoContract).
				From(bobID).
				Inputs(prepared.PreparedTransaction().Transaction.Data).
				Send().
				Wait(zetoTxTimeout)
			Expect(public.Error()).To(BeNil())
			testLog("Zeto createLock transaction %s", public.ID())

			bobEthAddr := getEthAddress(ctx, rpc[node1], "bob", node1)
			lockID := zetotypes.ComputeZetoLockIDV1(*zetoContract, bobEthAddr, pldtypes.Bytes32UUIDFirst16(prepared.ID()))
			// bob's node persists the lock info under that id, confirmed by the ZetoLockCreated event
			var lockInfos []*zetoLockInfoStateResult
			Eventually(func() int {
				err := rpc[node1].CallRPC(ctx, &lockInfos, "pstate_queryContractStates", "zeto", zetoContract,
					zetoLockInfoSchemaID, query.NewQueryBuilder().Equal("lockId", lockID).Limit(1).Query(), "confirmed")
				Expect(err).To(BeNil())
				return len(lockInfos)
			}, "30s", "1s").Should(Equal(1), "lock info for %s", lockID)
			testLog("Zeto lock %s created (spender %s)", lockID, lockInfos[0].Data.Spender)
			return lockID
		}

		// prepareUnlock has bob's node prove the spendLock or cancelLock of a lock over bob's coins.
		prepareUnlock := func(function string, lockID pldtypes.Bytes32) pldclient.PreparedTransactionResult {
			var params any = &zetotypes.SpendLockParams{LockId: lockID, Data: pldtypes.HexBytes{}}
			if function == "cancelLock" {
				params = &zetotypes.CancelLockParams{LockId: lockID, Data: pldtypes.HexBytes{}}
			}
			prepared := rpc[node1].ForABI(ctx, zetoFungibleABI).
				Private().
				Domain("zeto").
				Function(function).
				To(zetoContract).
				From(bobID).
				Inputs(params).
				Prepare().
				Wait(zetoTxTimeout)
			Expect(prepared.Error()).To(BeNil())
			return prepared
		}

		// submitUnlock sends the public leg of a prepared spendLock or cancelLock as the lock's current spender.
		submitUnlock := func(function string, prepared pldclient.PreparedTransactionResult, spender, spenderNode string) {
			public := rpc[spenderNode].ForABI(ctx, zetoPoolABI).
				Public().
				Function(function).
				To(zetoContract).
				From(spender).
				Inputs(prepared.PreparedTransaction().Transaction.Data).
				Send().
				Wait(zetoTxTimeout)
			Expect(public.Error()).To(BeNil())
			testLog("Zeto %s transaction %s", function, public.ID())
		}

		It("mints more zetos to bob for the lock flows", func() {
			mintToBob(40, 60)
			expectBalance("bob", node1, 113)
		})

		It("bob creates a lock to fred, delegates it to sally, and sally spends it", func() {
			lockID := createLock(&zetotypes.FungibleTransferParamEntry{To: fredID, Amount: with10Decimals(10)})
			// the locked value is no longer spendable by bob
			expectBalance("bob", node1, 103)

			// Hand the lock to sally so she — not bob — can spend it. Only the current spender may delegate.
			sallyEthAddr := getEthAddress(ctx, rpc[node2], "sally", node2)
			delegateArgs, err := zetoDelegateLockArgsABI.EncodeABIDataJSONCtx(ctx, []byte(fmt.Sprintf(
				`[{"txId":"%s"}]`, pldtypes.Bytes32UUIDFirst16(uuid.New()).HexString0xPrefix())))
			Expect(err).To(BeNil())
			delegate := rpc[node1].ForABI(ctx, zetoPoolABI).
				Public().
				Function("delegateLock").
				To(zetoContract).
				From(bobID).
				Inputs(map[string]any{
					"lockId":       lockID.HexString0xPrefix(),
					"delegateArgs": pldtypes.HexBytes(delegateArgs).HexString0xPrefix(),
					"newSpender":   sallyEthAddr.String(),
					"data":         "0x",
				}).
				Send().
				Wait(zetoTxTimeout)
			Expect(delegate.Error()).To(BeNil())
			testLog("Zeto delegateLock transaction %s", delegate.ID())

			// bob owns the locked value so he proves the spend; sally submits it as the delegate
			submitUnlock("spendLock", prepareUnlock("spendLock", lockID), sallyID, node2)
			expectBalance("fred", node3, 30)
			expectBalance("bob", node1, 103)
		})

		It("bob creates a lock to fred and cancels it, returning the value to himself", func() {
			lockID := createLock(&zetotypes.FungibleTransferParamEntry{To: fredID, Amount: with10Decimals(7)})
			expectBalance("bob", node1, 96)

			// not delegated, so bob is still the spender and submits the cancel himself
			submitUnlock("cancelLock", prepareUnlock("cancelLock", lockID), bobID, node1)
			expectBalance("bob", node1, 103)
			expectBalance("fred", node3, 30)
		})

		It("bob creates a lock to three recipients and spends it", func() {
			// more than two outputs needs the batch circuits, although the lock has a single locked input
			lockID := createLock(
				&zetotypes.FungibleTransferParamEntry{To: sallyID, Amount: with10Decimals(1)},
				&zetotypes.FungibleTransferParamEntry{To: fredID, Amount: with10Decimals(2)},
				&zetotypes.FungibleTransferParamEntry{To: bobID, Amount: with10Decimals(3)},
			)
			expectBalance("bob", node1, 97)

			submitUnlock("spendLock", prepareUnlock("spendLock", lockID), bobID, node1)
			expectBalance("sally", node2, 80)
			expectBalance("fred", node3, 32)
			expectBalance("bob", node1, 100)
		})

		It("fred spends coins he received from lock spends", func() {
			// fred holds 20 from sally's transfer, and 10 and 2 from the two lock spends: sending 25 needs a lock output
			transfer(fredID, node3, sallyID, 25)
			expectBalance("fred", node3, 7)
			expectBalance("sally", node2, 105)
			logWallet("fred", node3)
			logWallet("sally", node2)
		})
	})
}
