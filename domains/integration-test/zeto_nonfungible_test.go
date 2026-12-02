package integrationtest

import (
	"context"
	"testing"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/domains/integration-test/helpers"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/rpcclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestNonFungibleZetoSuite(t *testing.T) {
	if !helpers.ZetoZKArtifactsPresent(types.ZetoVariant_V0) {
		t.Skip("ZKP artifacts missing for V0 (extract with Gradle :domains:zeto:extractZetoZkpVariants)")
	}
	suite.Run(t, &nonFungibleTestSuiteHelper{
		zetoDomainTestSuite: zetoDomainTestSuite{
			variant:       types.ZetoVariant_V0,
			contractsFile: "./zeto/config-for-deploy-non-fungible.yaml",
		},
	})
}

// TestNonFungibleZetoV1Suite runs the same scenarios against the zeto-contracts ~v0.5.x tokens, on a domain configured
// with variants. The private ABI is IZetoNonFungible_V0 for every variant; the variant changes the on-chain transfer
// calldata (packed `bytes proof` instead of the discrete proof tuple and public inputs).
func TestNonFungibleZetoV1Suite(t *testing.T) {
	if !helpers.ZetoZKArtifactsPresent(types.ZetoVariant_V1) {
		t.Skip("ZKP artifacts missing for V1 (extract with Gradle :domains:zeto:extractZetoZkpVariants)")
	}
	suite.Run(t, &nonFungibleTestSuiteHelper{
		zetoDomainTestSuite: zetoDomainTestSuite{
			variant:       types.ZetoVariant_V1,
			contractsFile: "./zeto/config-for-deploy-non-fungible-v1.yaml",
		},
	})
}

type nonFungibleTestSuiteHelper struct {
	zetoDomainTestSuite
}

func (s *nonFungibleTestSuiteHelper) Test_Zeto_NfAnon() {
	s.testZeto(s.T(), constants.TOKEN_NF_ANON, false)
}

func (s *nonFungibleTestSuiteHelper) Test_Zeto_NfAnonNullifier() {
	s.testZeto(s.T(), constants.TOKEN_NF_ANON_NULLIFIER, true)
}

func (s *nonFungibleTestSuiteHelper) testZeto(t *testing.T, tokenName string, isNullifiersToken bool) {
	receipts := subscribeToZetoReceipts(s.T(), s.pldClient, s.domainName)
	defer receipts.close(s.T())

	ctx := context.Background()
	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Deploying an instance of the %s token", tokenName)
	log.L(ctx).Info("*************************************")
	s.setupContractsAbi(t, ctx, tokenName)
	zeto := helpers.DeployZetoNonFungible(ctx, t, s.rpc, s.domainName, controllerName, tokenName)
	zetoAddress := zeto.Address
	log.L(ctx).Infof("Zeto instance deployed to %s", zeto.Address)

	controllerAddr := s.resolveZetoKey(t, ctx, controllerName)
	recipient1Addr := s.resolveZetoKey(t, ctx, recipient1Name)
	recipient2Addr := s.resolveZetoKey(t, ctx, recipient2Name)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Mint two UTXOs to controller")
	log.L(ctx).Info("*************************************")

	uris := []string{
		"https://example.com/token/name1",
		"https://example.com/token/name2",
	}
	mintReceipt := receipts.invokeAndWait(t, zeto.Mint(ctx, []string{controllerName, controllerName}, uris), controllerName)
	assert.Empty(t, mintReceipt.States.Inputs)
	require.Len(t, mintReceipt.States.Outputs, len(uris))
	// Each token is reported individually, identified by its token id rather than an amount
	require.Len(t, mintReceipt.Transfers, len(uris))
	for _, transfer := range mintReceipt.Transfers {
		assert.Empty(t, transfer.From, "a mint has no sender")
		assert.Equal(t, controllerAddr.String(), transfer.To.String())
		assert.NotNil(t, transfer.TokenID)
		assert.Nil(t, transfer.Amount, "a non-fungible transfer has no amount")
	}

	// confirm that the controller has the two UTXOs
	controllerNFTs := findAvailableNFTs(t, ctx, s.rpc, s.domain.Name(), s.domain.NFTSchemaID(), zetoAddress, nil, isNullifiersToken, &controllerAddr)
	controllerNFTs = filterNFTs(controllerNFTs, &controllerAddr)
	require.Len(t, controllerNFTs, len(uris))
	for i := range controllerNFTs {
		assert.Equal(t, controllerAddr.String(), controllerNFTs[i].Data.Owner.String())
		assert.Equal(t, uris[i], controllerNFTs[i].Data.URI)
		assert.False(t, controllerNFTs[i].Data.Salt.NilOrZero())
		assert.False(t, controllerNFTs[i].Data.TokenID.NilOrZero())
		assert.False(t, controllerNFTs[i].ID.NilOrZero())
		assert.False(t, controllerNFTs[i].ContractAddress.IsZero())
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Transfer UTXO from the controller to recipient1")
	log.L(ctx).Info("*************************************")

	// transfer the first UTXO to recipient1
	transferredTokenID := controllerNFTs[0].Data.TokenID
	transferReceipt := receipts.invokeAndWait(t, zeto.Transfer(ctx, recipient1Name, transferredTokenID), controllerName)
	require.Len(t, transferReceipt.States.Inputs, 1)
	require.Len(t, transferReceipt.States.Outputs, 1)
	require.Len(t, transferReceipt.Transfers, 1)
	assert.Equal(t, controllerAddr.String(), transferReceipt.Transfers[0].From.String())
	assert.Equal(t, recipient1Addr.String(), transferReceipt.Transfers[0].To.String())
	// the same token id is spent and recreated under its new owner
	assert.Equal(t, transferredTokenID.String(), transferReceipt.Transfers[0].TokenID.String())

	// confirm that the recipient1 has the UTXO
	recipient1NFTs := findAvailableNFTs(t, ctx, s.rpc, s.domain.Name(), s.domain.NFTSchemaID(), zetoAddress, nil, isNullifiersToken, &recipient1Addr)
	recipient1NFTs = filterNFTs(recipient1NFTs, &recipient1Addr)
	require.Len(t, recipient1NFTs, 1)
	assert.Equal(t, recipient1Addr.String(), recipient1NFTs[0].Data.Owner.String())
	assert.Equal(t, uris[0], recipient1NFTs[0].Data.URI)
	assert.False(t, recipient1NFTs[0].Data.Salt.NilOrZero())
	assert.False(t, recipient1NFTs[0].Data.TokenID.NilOrZero())
	assert.False(t, recipient1NFTs[0].ID.NilOrZero())
	assert.False(t, recipient1NFTs[0].ContractAddress.IsZero())

	// confirm that the controller has the second UTXO
	controllerNFTs = findAvailableNFTs(t, ctx, s.rpc, s.domain.Name(), s.domain.NFTSchemaID(), zetoAddress, nil, isNullifiersToken, &controllerAddr)
	controllerNFTs = filterNFTs(controllerNFTs, &controllerAddr)
	require.Len(t, controllerNFTs, 1)
	assert.Equal(t, controllerAddr.String(), controllerNFTs[0].Data.Owner.String())
	assert.Equal(t, uris[1], controllerNFTs[0].Data.URI)
	assert.False(t, controllerNFTs[0].Data.Salt.NilOrZero())
	assert.False(t, controllerNFTs[0].Data.TokenID.NilOrZero())
	assert.False(t, controllerNFTs[0].ID.NilOrZero())
	assert.False(t, controllerNFTs[0].ContractAddress.IsZero())

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Transfer UTXO from the recipient1 to recipient2")
	log.L(ctx).Info("*************************************")

	// transfer the UTXO from recipient1 to recipient2
	onwardReceipt := receipts.invokeAndWait(t, zeto.Transfer(ctx, recipient2Name, recipient1NFTs[0].Data.TokenID), recipient1Name)
	require.Len(t, onwardReceipt.Transfers, 1)
	assert.Equal(t, recipient1Addr.String(), onwardReceipt.Transfers[0].From.String())
	assert.Equal(t, recipient2Addr.String(), onwardReceipt.Transfers[0].To.String())

	// confirm that the recipient2 has the UTXO
	recipient2NFTs := findAvailableNFTs(t, ctx, s.rpc, s.domain.Name(), s.domain.NFTSchemaID(), zetoAddress, nil, isNullifiersToken, &recipient2Addr)
	recipient2NFTs = filterNFTs(recipient2NFTs, &recipient2Addr)
	require.Len(t, recipient2NFTs, 1)
	assert.Equal(t, recipient2Addr.String(), recipient2NFTs[0].Data.Owner.String())
	assert.Equal(t, uris[0], recipient2NFTs[0].Data.URI)
	assert.False(t, recipient2NFTs[0].Data.Salt.NilOrZero())
	assert.False(t, recipient2NFTs[0].Data.TokenID.NilOrZero())
	assert.False(t, recipient2NFTs[0].ID.NilOrZero())
	assert.False(t, recipient2NFTs[0].ContractAddress.IsZero())

	// confirm that the recipient1 has no UTXOs
	recipient1NFTs = findAvailableNFTs(t, ctx, s.rpc, s.domain.Name(), s.domain.NFTSchemaID(), zetoAddress, nil, isNullifiersToken, &recipient1Addr)
	recipient1NFTs = filterNFTs(recipient1NFTs, &recipient1Addr)
	require.Len(t, recipient1NFTs, 0)
}

func findAvailableNFTs(t *testing.T, ctx context.Context, rpc rpcclient.Client, domainName, domainSchemaId string, address *pldtypes.EthAddress, jq *query.QueryJSON, useNullifiers bool, owner *pldtypes.Bytes32) []*types.ZetoNFTState {
	methodName := "pstate_queryContractStates"
	if useNullifiers {
		methodName = "pstate_queryContractNullifiers"
	}
	nfts := findAvailableCoins(t, ctx, rpc, domainName, domainSchemaId, methodName, address, jq, func(nfts []*types.ZetoNFTState) bool {
		return len(nfts) > 0
	})

	return nfts
}

func filterNFTs(nfts []*types.ZetoNFTState, owner *pldtypes.Bytes32) []*types.ZetoNFTState {
	// Filter out the tokens that are not owned by the owner
	if owner != nil {
		var filteredNfts []*types.ZetoNFTState
		for _, nft := range nfts {
			if nft.Data.Owner.String() == owner.String() {
				filteredNfts = append(filteredNfts, nft)
			}
		}
		return filteredNfts
	}
	return nfts
}
