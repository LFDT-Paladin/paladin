/*
Copyright 2026.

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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/hyperledger-firefly/signer/pkg/abi"

	"github.com/LFDT-Paladin/paladin/config/pkg/pldconf"
	zetotypes "github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldclient"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
)

// The V1 non-fungible tokens the operator registers (see config/samples/core_v1alpha1_transactioninvoke_zeto_register_nf_*).
// The nullifier token holds its spendable tokens behind nullifiers, and proves each spend against its Merkle tree.
var zetoNFTokenCases = []struct {
	tokenName   string
	isNullifier bool
}{
	{tokenName: "Zeto_NfAnon"},
	{tokenName: "Zeto_NfAnonNullifier", isNullifier: true},
}

// Every non-fungible variant shares the one private ABI (mint / transfer).
var zetoNonFungibleABI = zetotypes.ZetoNonFungibleABI_V0

var _ = func() bool {
	for _, tc := range zetoNFTokenCases {
		describeZetoNFToken(tc.tokenName, tc.isNullifier)
	}
	return true
}()

func describeZetoNFToken(tokenType string, isNullifier bool) {
	Describe(fmt.Sprintf("zeto - %s", tokenType), Ordered, func() {
		ctx := context.Background()
		rpc := map[string]pldclient.PaladinClient{}
		node1, node2, node3 := paladinPrefix+"1", paladinPrefix+"2", paladinPrefix+"3"
		operator := fmt.Sprintf("zeto.operator@%s", node1)
		bobID := fmt.Sprintf("bob@%s", node1)
		sallyID := fmt.Sprintf("sally@%s", node2)
		fredID := fmt.Sprintf("fred@%s", node3)
		const uri = "https://example.com/artwork/1"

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

		var zetoNFTSchemaID *pldtypes.Bytes32
		It("gets the NFT schema", func() {
			var schemas []*pldapi.Schema
			err := rpc[node1].CallRPC(ctx, &schemas, "pstate_listSchemas", "zeto")
			Expect(err).To(BeNil())
			for _, s := range schemas {
				if strings.HasPrefix(s.Signature, "type=ZetoNFToken(") {
					zetoNFTSchemaID = &s.ID
				}
			}
			Expect(zetoNFTSchemaID).ToNot(BeNil())
		})

		bjjKey := func(identity, node string) pldtypes.HexBytes {
			var key pldtypes.HexBytes
			err := rpc[node].CallRPC(ctx, &key, "ptx_resolveVerifier", identity, "domain:zeto:snark:babyjubjub", "iden3_pubkey_babyjubjub_compressed_0x")
			Expect(err).To(BeNil())
			return key
		}

		// ownedNFTs returns the identity's unspent tokens, as its own node sees them. The nullifier token holds its
		// spendable tokens behind nullifiers, so they are queried through those.
		ownedNFTs := func(identity, node string) []*zetotypes.ZetoNFTState {
			method := "pstate_queryContractStates"
			if isNullifier {
				method = "pstate_queryContractNullifiers"
			}
			var nfts []*zetotypes.ZetoNFTState
			err := rpc[node].CallRPC(ctx, &nfts, method, "zeto", zetoContract, zetoNFTSchemaID,
				query.NewQueryBuilder().Equal("owner", bjjKey(identity, node)).Limit(100).Query(),
				"confirmed")
			Expect(err).To(BeNil())
			return nfts
		}
		// expectOwned waits for the identity's node to have indexed the transactions that left it holding the expected
		// tokens, identified by token ID.
		expectOwned := func(identity, node string, tokenIDs ...string) {
			Eventually(func() []string {
				ids := []string{}
				for _, nft := range ownedNFTs(identity, node) {
					Expect(nft.Data.URI).To(Equal(uri))
					ids = append(ids, nft.Data.TokenID.String())
				}
				return ids
			}, "30s", "1s").Should(ConsistOf(tokenIDs), "tokens held by %s", identity)
		}

		transfer := func(from, fromNode, to string, tokenID *pldtypes.HexUint256) {
			txn := rpc[fromNode].ForABI(ctx, zetoNonFungibleABI).
				Private().
				Domain("zeto").
				Function("transfer").
				To(zetoContract).
				From(from).
				Inputs(&zetotypes.NonFungibleTransferParams{
					Transfers: []*zetotypes.NonFungibleTransferParamEntry{{To: to, TokenID: tokenID}},
				}).
				Send().
				Wait(zetoTxTimeout)
			testLog("Zeto NFT transfer transaction %s", txn.ID())
			Expect(txn.Error()).To(BeNil())
		}

		var tokenID *pldtypes.HexUint256
		It("mints an NFT to bob on node1", func() {
			txn := rpc[node1].ForABI(ctx, zetoNonFungibleABI).
				Private().
				Domain("zeto").
				Function("mint").
				To(zetoContract).
				From(operator).
				Inputs(&zetotypes.NonFungibleMintParams{
					Mints: []*zetotypes.NonFungibleTransferParamEntry{{To: bobID, URI: uri}},
				}).
				Send().
				Wait(zetoTxTimeout)
			testLog("Zeto NFT mint transaction %s", txn.ID())
			Expect(txn.Error()).To(BeNil())

			Eventually(func() int {
				return len(ownedNFTs("bob", node1))
			}, "30s", "1s").Should(Equal(1))
			tokenID = ownedNFTs("bob", node1)[0].Data.TokenID
			testLog("bob@%s holds NFT %s", node1, tokenID)
		})

		It("bob on node1 sends the NFT to sally on node2", func() {
			transfer(bobID, node1, sallyID, tokenID)
			expectOwned("bob", node1)
			expectOwned("sally", node2, tokenID.String())
		})

		It("sally on node2 sends the NFT on to fred on node3", func() {
			transfer(sallyID, node2, fredID, tokenID)
			expectOwned("sally", node2)
			expectOwned("fred", node3, tokenID.String())
			testLog("done testing %s", tokenType)
		})
	})
}
