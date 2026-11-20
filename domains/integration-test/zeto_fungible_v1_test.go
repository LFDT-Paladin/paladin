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

package integrationtest

import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/domains/integration-test/helpers"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner/zetosignerapi"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/rpcclient"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/algorithms"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/verifiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// TestFungibleZetoV1Suite mirrors zeto_fungible_test.go at variant V1 (IZetoFungible_V1, createLock instead of legacy
// lock), on a domain configured with variants. Locking runs for every fungible token implementation. The V0 suite keeps
// transferLocked/delegateLock coverage on TOKEN_ANON only; V1 pools do not expose those legacy entrypoints on-chain.
func TestFungibleZetoV1Suite(t *testing.T) {
	if !helpers.ZetoZKArtifactsPresent(types.ZetoVariant_V1) {
		t.Skip("ZKP artifacts missing for V1 (extract with Gradle :domains:zeto:extractZetoZkpVariants)")
	}
	suite.Run(t, &fungibleV1TestSuiteHelper{
		zetoDomainTestSuite: zetoDomainTestSuite{
			variant:       types.ZetoVariant_V1,
			contractsFile: "./zeto/config-for-deploy-fungible-v1.yaml",
		},
	})
}

type fungibleV1TestSuiteHelper struct {
	zetoDomainTestSuite
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_Anon() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON, false, false)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonBatch() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON, true, false)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonEnc() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_ENC, false, false)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonEncBatch() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_ENC, true, false)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonNullifier() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_NULLIFIER, false, true)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonNullifierBatch() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_NULLIFIER, true, true)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonNullifierKyc() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_NULLIFIER_KYC, false, true, true)
}

func (s *fungibleV1TestSuiteHelper) Test_ZetoV1_AnonNullifierKycBatch() {
	s.testZetoV1(s.T(), constants.TOKEN_ANON_NULLIFIER_KYC, true, true, true)
}

func (s *fungibleV1TestSuiteHelper) testZetoV1(t *testing.T, tokenName string, useBatch bool, isNullifiersToken bool, isKycToken ...bool) {
	ctx := context.Background()
	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Deploying an instance of the %s token at variant %s", tokenName, s.variant)
	log.L(ctx).Info("*************************************")
	s.setupContractsAbi(t, ctx, tokenName)

	zeto := helpers.DeployZetoFungible(ctx, t, s.rpc, s.domainName, controllerName, tokenName, s.variant)
	zetoAddress := zeto.Address
	log.L(ctx).Infof("Zeto instance deployed to %s", zetoAddress.String())

	var controllerEthAddr string
	rpcerr := s.rpc.CallRPC(ctx, &controllerEthAddr, "ptx_resolveVerifier", controllerName, algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.Nil(t, rpcerr)

	log.L(ctx).Infof("Deploying the sample ERC20 with initialOwner %s", controllerEthAddr)
	erc20Address, err := helpers.DeployERC20(ctx, s.rpc, controllerName, controllerEthAddr)
	require.NoError(t, err)

	log.L(ctx).Infof("Setting the ERC20 contract (%s) to the Zeto instance", erc20Address)
	zeto.SetERC20(ctx, s.tb, controllerName, erc20Address)

	var controllerAddr pldtypes.Bytes32
	rpcerr = s.rpc.CallRPC(ctx, &controllerAddr, "ptx_resolveVerifier", controllerName, zetosignerapi.AlgoDomainZetoSnarkBJJ(s.domainName), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X)
	require.Nil(t, rpcerr)

	if len(isKycToken) > 0 && isKycToken[0] {
		log.L(ctx).Infof("Registering participant %s in the KYC registry (pubKey=%s)", controllerName, controllerAddr.String())
		pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(controllerAddr.HexString())
		require.NoError(t, err)
		zeto.Register(ctx, s.tb, controllerName, []*big.Int{pubKey.X, pubKey.Y})

		var recipientAddr pldtypes.Bytes32
		rpcerr = s.rpc.CallRPC(ctx, &recipientAddr, "ptx_resolveVerifier", recipient1Name, zetosignerapi.AlgoDomainZetoSnarkBJJ(s.domainName), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X)
		require.Nil(t, rpcerr)
		log.L(ctx).Infof("Registering participant %s in the KYC registry", recipient1Name)
		pubKey, err = zetosigner.DecodeBabyJubJubPublicKey(recipientAddr.HexString())
		require.NoError(t, err)
		zeto.Register(ctx, s.tb, controllerName, []*big.Int{pubKey.X, pubKey.Y})

		rpcerr = s.rpc.CallRPC(ctx, &recipientAddr, "ptx_resolveVerifier", recipient2Name, zetosignerapi.AlgoDomainZetoSnarkBJJ(s.domainName), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X)
		require.Nil(t, rpcerr)
		log.L(ctx).Infof("Registering participant %s in the KYC registry", recipient2Name)
		pubKey, err = zetosigner.DecodeBabyJubJubPublicKey(recipientAddr.HexString())
		require.NoError(t, err)
		zeto.Register(ctx, s.tb, controllerName, []*big.Int{pubKey.X, pubKey.Y})

		rpcerr = s.rpc.CallRPC(ctx, &recipientAddr, "ptx_resolveVerifier", recipient3Name, zetosignerapi.AlgoDomainZetoSnarkBJJ(s.domainName), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X)
		require.Nil(t, rpcerr)
		log.L(ctx).Infof("Registering participant %s in the KYC registry", recipient3Name)
		pubKey, err = zetosigner.DecodeBabyJubJubPublicKey(recipientAddr.HexString())
		require.NoError(t, err)
		zeto.Register(ctx, s.tb, controllerName, []*big.Int{pubKey.X, pubKey.Y})

		time.Sleep(5 * time.Second) // wait for the KYC registry to be updated
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Mint two UTXOs (10, 20) from controller to controller")
	log.L(ctx).Info("*************************************")
	zeto.Mint(ctx, controllerName, []uint64{10, 20}).SignAndSend(controllerName, true).Wait()

	jq := query.NewQueryBuilder().Limit(100).Equal("locked", false).Query()
	methodName := zetoUnlockedCoinQueryMethod(isNullifiersToken)

	coins := findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
		return len(coins) >= 2
	})
	require.Len(t, coins, 2)
	assert.Equal(t, int64(10), coins[0].Data.Amount.Int().Int64())
	assert.Equal(t, controllerAddr.String(), coins[0].Data.Owner.String())
	assert.Equal(t, int64(20), coins[1].Data.Amount.Int().Int64())
	assert.Equal(t, controllerAddr.String(), coins[1].Data.Owner.String())

	balanceOfResult := zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "30", balanceOfResult["totalBalance"].(string), "Balance of controller should be 30")
	if useBatch {
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Mint 30 from controller to controller")
		log.L(ctx).Info("*************************************")
		zeto.Mint(ctx, controllerName, []uint64{30}).SignAndSend(controllerName, true).Wait()
		balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
		assert.Equal(t, "60", balanceOfResult["totalBalance"].(string), "Balance of controller should be 60")
	}

	if useBatch {
		amount1 := 15
		amount2 := 40
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Transfer %d from controller to recipient1 (%d) and recipient2 (%d)", amount1+amount2, amount1, amount2)
		log.L(ctx).Info("*************************************")
		zeto.Transfer(ctx, []string{recipient1Name, recipient2Name}, []uint64{uint64(amount1), uint64(amount2)}).SignAndSend(controllerName, true).Wait()
	} else {
		amount := 25
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Transfer %d from controller to recipient1", amount)
		log.L(ctx).Info("*************************************")
		zeto.Transfer(ctx, []string{recipient1Name}, []uint64{uint64(amount)}).SignAndSend(controllerName, true).Wait()
	}
	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "5", balanceOfResult["totalBalance"].(string), "Balance of controller should be 5")

	expectedCoins := 2
	if useBatch {
		expectedCoins = 3
	}
	coins = findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
		if len(coins) >= expectedCoins {
			if useBatch {
				return coins[0].Data.Amount.Int().Text(10) == "15" && coins[1].Data.Amount.Int().Text(10) == "40" && coins[2].Data.Amount.Int().Text(10) == "5"
			}
			return coins[0].Data.Amount.Int().Text(10) == "25" && coins[1].Data.Amount.Int().Text(10) == "5"
		}
		return false
	})
	if len(coins) != expectedCoins {
		for i, coin := range coins {
			fmt.Printf("==> Coin %d: %+v\n", i, coin)
		}
	}
	require.Len(t, coins, expectedCoins)

	if useBatch {
		assert.Equal(t, int64(15), coins[0].Data.Amount.Int().Int64())
		assert.Equal(t, int64(40), coins[1].Data.Amount.Int().Int64())
		assert.Equal(t, int64(5), coins[2].Data.Amount.Int().Int64())
		assert.Equal(t, controllerAddr.String(), coins[2].Data.Owner.String())
	} else {
		assert.Equal(t, int64(25), coins[0].Data.Amount.Int().Int64())
		assert.Equal(t, int64(5), coins[1].Data.Amount.Int().Int64())
		assert.Equal(t, controllerAddr.String(), coins[1].Data.Owner.String())
	}

	log.L(ctx).Infof("Mint 100 in ERC20 to controller")
	zeto.MintERC20(ctx, s.tb, *erc20Address, 100, controllerName, controllerEthAddr)

	log.L(ctx).Infof("Approve Zeto (%s) to spend from the controller account (%s)", zetoAddress.String(), controllerEthAddr)
	zeto.ApproveERC20(ctx, s.tb, *erc20Address, 100, controllerName)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Deposit from ERC20 balance to Zeto")
	log.L(ctx).Info("*************************************")
	zeto.Deposit(ctx, 100).SignAndSend(controllerName, true).Wait()

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "105", balanceOfResult["totalBalance"].(string), "Balance of controller should be 105")

	expectedCoins += 2
	coins = findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
		return len(coins) >= expectedCoins
	})
	require.Len(t, coins, expectedCoins)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Withdraw back to ERC20 balance from Zeto")
	log.L(ctx).Info("*************************************")
	zeto.Withdraw(ctx, 100).SignAndSend(controllerName, true).Wait()

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "5", balanceOfResult["totalBalance"].(string), "Balance of controller should be 5")

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("createLock (IZetoFungible_V1): lock value 1 three times with delegate recipient1")
	log.L(ctx).Info("*************************************")
	// Batch mode transfers 15 to recipient1 and 40 to recipient2; non-batch sends 25 to recipient1 only.
	var recipient1TransferAmount int64 = 25
	expectedCoinsAfterLock1 := 3
	expectedCoinsAfterLock2 := 4
	expectedCoinsAfterLock3 := 5
	expectedCoinsAfterSpendLock := 5
	if useBatch {
		recipient1TransferAmount = 15
		expectedCoinsAfterLock1 = 4     // recipient1: 15; recipient2: 40; controller: 4 + locked 1
		expectedCoinsAfterLock2 = 5     // recipient1: 15; recipient2: 40; controller: 3 + locked 1 + locked 1
		expectedCoinsAfterLock3 = 6     // recipient1: 15; recipient2: 40; controller: 2 + locked 1 + locked 1 + locked 1
		expectedCoinsAfterSpendLock = 6 // recipient1: 15, 1; recipient2: 40; controller: 2 + locked 1 + locked 1 (lock3)
	}
	var recipient1EthAddrStr string
	rpcerr = s.rpc.CallRPC(ctx, &recipient1EthAddrStr, "ptx_resolveVerifier", recipient1Name, algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.Nil(t, rpcerr)

	waitLock1 := zeto.CreateLock(ctx, controllerName, recipient1Name, 1, nil).SignAndSend(controllerName, true).Wait()
	tr1 := helpers.DecodeTransactionInvokeResult(t, waitLock1)
	require.NotNil(t, tr1.PreparedTransaction)
	require.NotEmpty(t, tr1.PreparedTransaction.From)
	chainLockID1, calculatedLockID1 := helpers.ZetoLockIDsFromCreateLockReceipt(ctx, t, s.rpc, s.tb, &zeto.ZetoHelper, tr1)
	assert.Equal(t, calculatedLockID1, chainLockID1, "createLock #1: on-chain lockId must match keccak256(pool, publicCreateLockMsgSender, txId)")
	lockID1 := chainLockID1

	var recipient1Addr pldtypes.Bytes32
	rpcerr = s.rpc.CallRPC(ctx, &recipient1Addr, "ptx_resolveVerifier", recipient1Name, zetosignerapi.AlgoDomainZetoSnarkBJJ(s.domainName), zetosignerapi.IDEN3_PUBKEY_BABYJUBJUB_COMPRESSED_0X)
	require.Nil(t, rpcerr)

	// inspect all the coins after lock1 createLock
	// non-batch: recipient1 {25}; controller {4}, {1 locked}
	// batch: recipient1 {15}; recipient2 {40}; controller {4}, {1 locked}
	count := 0
	var recipient1Amounts1 []int64
	var recipient1Locked1 []bool
	var controllerAmounts1 []int64
	var controllerLocked1 []bool
	coinsAfterLock1 := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		count++
		time.Sleep(1 * time.Second)
		log.L(ctx).Infof("\n==> Count for lock1 createLock: %d\n", len(coins))
		for i, coin := range coins {
			log.L(ctx).Infof("==> Coin %d: %+v\n", i, coin)
		}
		recipient1Amounts1 = []int64{}
		recipient1Locked1 = []bool{}
		controllerAmounts1 = []int64{}
		controllerLocked1 = []bool{}
		for _, coin := range coins {
			owner := coin.Data.Owner.String()
			amount := coin.Data.Amount.Int().Int64()
			switch owner {
			case recipient1Addr.String():
				recipient1Amounts1 = append(recipient1Amounts1, amount)
				recipient1Locked1 = append(recipient1Locked1, coin.Data.Locked)
			case controllerAddr.String():
				controllerAmounts1 = append(controllerAmounts1, amount)
				controllerLocked1 = append(controllerLocked1, coin.Data.Locked)
			}
		}
		return (len(coins) == expectedCoinsAfterLock1 && len(recipient1Amounts1) == 1 && len(controllerAmounts1) == 2) || count >= 5
	})
	require.Len(t, coinsAfterLock1, expectedCoinsAfterLock1)
	assert.ElementsMatch(t, []int64{recipient1TransferAmount}, recipient1Amounts1, "recipient1 coins after createLock #1")
	assert.ElementsMatch(t, []bool{false}, recipient1Locked1, "recipient1 coins after createLock #1")
	assert.ElementsMatch(t, []int64{4, 1}, controllerAmounts1, "controller coins after createLock #1 (remainder 4 + locked 1)")
	assert.ElementsMatch(t, []bool{false, true}, controllerLocked1, "controller coins after createLock #1 (remainder 4 + locked 1)")

	waitLock2 := zeto.CreateLock(ctx, controllerName, recipient1Name, 1, nil).SignAndSend(controllerName, true).Wait()
	tr2 := helpers.DecodeTransactionInvokeResult(t, waitLock2)
	require.NotNil(t, tr2.PreparedTransaction)
	require.NotEmpty(t, tr2.PreparedTransaction.From)
	chainLockID2, calculatedLockID2 := helpers.ZetoLockIDsFromCreateLockReceipt(ctx, t, s.rpc, s.tb, &zeto.ZetoHelper, tr2)
	assert.Equal(t, calculatedLockID2, chainLockID2, "createLock #2: on-chain lockId must match keccak256(pool, publicCreateLockMsgSender, txId)")
	lockID2 := chainLockID2
	// inspect all the coins after lock2 createLock
	// non-batch: recipient1 {25}; controller {3}, {1 locked}, {1 locked}
	// batch: recipient1 {15}; recipient2 {40}; controller {3}, {1 locked}, {1 locked}
	var recipient1Amounts2 []int64
	var recipient1Locked2 []bool
	var controllerAmounts2 []int64
	var controllerLocked2 []bool
	count = 0
	coinsAfterLock2 := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		count++
		time.Sleep(1 * time.Second)
		log.L(ctx).Infof("\n==> Count for lock2 createLock: %d\n", len(coins))
		for i, coin := range coins {
			log.L(ctx).Infof("==> Coin %d: %+v\n", i, coin)
		}
		recipient1Amounts2 = []int64{}
		recipient1Locked2 = []bool{}
		controllerAmounts2 = []int64{}
		controllerLocked2 = []bool{}
		for _, coin := range coins {
			owner := coin.Data.Owner.String()
			amount := coin.Data.Amount.Int().Int64()
			switch owner {
			case recipient1Addr.String():
				recipient1Amounts2 = append(recipient1Amounts2, amount)
				recipient1Locked2 = append(recipient1Locked2, coin.Data.Locked)
			case controllerAddr.String():
				controllerAmounts2 = append(controllerAmounts2, amount)
				controllerLocked2 = append(controllerLocked2, coin.Data.Locked)
			}
		}
		return (len(coins) == expectedCoinsAfterLock2 && len(recipient1Amounts2) == 1 && len(controllerAmounts2) == 3) || count >= 5
	})
	require.Len(t, coinsAfterLock2, expectedCoinsAfterLock2)
	assert.ElementsMatch(t, []int64{recipient1TransferAmount}, recipient1Amounts2, "recipient1 coins after createLock #2")
	assert.ElementsMatch(t, []bool{false}, recipient1Locked2, "recipient1 coins after createLock #2")
	assert.ElementsMatch(t, []int64{3, 1, 1}, controllerAmounts2, "controller coins after createLock #2 (remainder 3 + locked 1 + locked 1)")
	assert.ElementsMatch(t, []bool{false, true, true}, controllerLocked2, "controller coins after createLock #2 (remainder 3 + locked 1 + locked 1)")

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "3", balanceOfResult["totalBalance"].(string), "Balance of controller should be 3 after createLock #2")

	waitLock3 := zeto.CreateLock(ctx, controllerName, recipient1Name, 1, nil).SignAndSend(controllerName, true).Wait()
	tr3 := helpers.DecodeTransactionInvokeResult(t, waitLock3)
	require.NotNil(t, tr3.PreparedTransaction)
	require.NotEmpty(t, tr3.PreparedTransaction.From)
	chainLockID3, calculatedLockID3 := helpers.ZetoLockIDsFromCreateLockReceipt(ctx, t, s.rpc, s.tb, &zeto.ZetoHelper, tr3)
	assert.Equal(t, calculatedLockID3, chainLockID3, "createLock #3: on-chain lockId must match keccak256(pool, publicCreateLockMsgSender, txId)")
	lockID3 := chainLockID3
	// inspect all the coins after lock3 createLock
	// non-batch: recipient1 {25}; controller {2}, {1 locked}, {1 locked}, {1 locked}
	// batch: recipient1 {15}; recipient2 {40}; controller {2}, {1 locked}, {1 locked}, {1 locked}
	var recipient1Amounts3 []int64
	var recipient1Locked3 []bool
	var controllerAmounts3a []int64
	var controllerLocked3a []bool
	count = 0
	coinsAfterLock3 := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		count++
		time.Sleep(1 * time.Second)
		log.L(ctx).Infof("\n==> Count for lock3 createLock: %d\n", len(coins))
		for i, coin := range coins {
			log.L(ctx).Infof("==> Coin %d: %+v\n", i, coin)
		}
		recipient1Amounts3 = []int64{}
		recipient1Locked3 = []bool{}
		controllerAmounts3a = []int64{}
		controllerLocked3a = []bool{}
		for _, coin := range coins {
			owner := coin.Data.Owner.String()
			amount := coin.Data.Amount.Int().Int64()
			switch owner {
			case recipient1Addr.String():
				recipient1Amounts3 = append(recipient1Amounts3, amount)
				recipient1Locked3 = append(recipient1Locked3, coin.Data.Locked)
			case controllerAddr.String():
				controllerAmounts3a = append(controllerAmounts3a, amount)
				controllerLocked3a = append(controllerLocked3a, coin.Data.Locked)
			}
		}
		return (len(coins) == expectedCoinsAfterLock3 && len(recipient1Amounts3) == 1 && len(controllerAmounts3a) == 4) || count >= 5
	})
	require.Len(t, coinsAfterLock3, expectedCoinsAfterLock3)
	assert.ElementsMatch(t, []int64{recipient1TransferAmount}, recipient1Amounts3, "recipient1 coins after createLock #3")
	assert.ElementsMatch(t, []bool{false}, recipient1Locked3, "recipient1 coins after createLock #3")
	assert.ElementsMatch(t, []int64{2, 1, 1, 1}, controllerAmounts3a, "controller coins after createLock #3 (remainder 2 + locked 1 + locked 1 + locked 1)")
	assert.ElementsMatch(t, []bool{false, true, true, true}, controllerLocked3a, "controller coins after createLock #3 (remainder 2 + locked 1 + locked 1 + locked 1)")
	if isNullifiersToken {
		// V1 locked collateral is spent by its commitment (ZetoLockSpent / ZetoLockCancelled lockedInputs), never with
		// a nullifier, so createLock must not register one for it. Its proposed spend/cancel outputs only get one when
		// spendLock or cancelLock re-emits them.
		requireNoLockedCoinNullifiers(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), zetoAddress)
	}

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "2", balanceOfResult["totalBalance"].(string), "Balance of controller should be 2 after createLock #3")

	pld := helpers.NewPaladinClient(t, ctx, s.tb)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("spendLock (IZetoFungible_V1): unlock second locked position (public spendLock from lock delegate)")
	log.L(ctx).Info("*************************************")
	// ZetoLockable.createLock sets lock.spender = msg.sender of the public createLock (tr2.PreparedTransaction.From),
	// not the Paladin lock delegate (recipient1). Public spendLock must use that same submitter identity.
	unlockTxResult := zeto.PrepareSpendLock(ctx, s.tb, pld, &helpers.SpendLockRequest{
		From: controllerName, LockId: lockID2,
	}).SignAndSend(controllerName).Wait(5 * time.Second)
	require.NoError(t, unlockTxResult.Error())
	require.NotNil(t, unlockTxResult.Receipt())

	// inspect all the coins after first spendLock (lock2 spent; lock1 and lock3 still active)
	// non-batch: recipient1 {25, 1}; controller {2}, {1 locked}, {1 locked}
	// batch: recipient1 {15, 1}; recipient2 {40}; controller {2}, {1 locked}, {1 locked}
	count = 0
	var controllerAmountsAfterSpend2 []int64
	var controllerLockedAfterSpend2 []bool
	var recipient1AmountsAfterSpend2 []int64
	var recipient1LockedAfterSpend2 []bool
	coinsAfterSpendUnlock := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		time.Sleep(1 * time.Second)
		count++
		log.L(ctx).Infof("\n==> Count after spendLock lock2: %d\n", len(coins))
		for i, coin := range coins {
			log.L(ctx).Infof("\t==> Coin %d: %+v\n", i, coin)
		}
		recipient1AmountsAfterSpend2 = []int64{}
		recipient1LockedAfterSpend2 = []bool{}
		controllerAmountsAfterSpend2 = []int64{}
		controllerLockedAfterSpend2 = []bool{}
		for _, coin := range coins {
			owner := coin.Data.Owner.String()
			amount := coin.Data.Amount.Int().Int64()
			switch owner {
			case recipient1Addr.String():
				recipient1AmountsAfterSpend2 = append(recipient1AmountsAfterSpend2, amount)
				recipient1LockedAfterSpend2 = append(recipient1LockedAfterSpend2, coin.Data.Locked)
			case controllerAddr.String():
				controllerAmountsAfterSpend2 = append(controllerAmountsAfterSpend2, amount)
				controllerLockedAfterSpend2 = append(controllerLockedAfterSpend2, coin.Data.Locked)
			}
		}
		return (len(coins) == expectedCoinsAfterSpendLock && len(recipient1AmountsAfterSpend2) == 2 && len(controllerAmountsAfterSpend2) == 3) || count >= 5
	})
	require.Len(t, coinsAfterSpendUnlock, expectedCoinsAfterSpendLock)
	assert.ElementsMatch(t, []int64{2, 1, 1}, controllerAmountsAfterSpend2, "controller coins after spendLock lock2 (remainder 2 + locked lock1 + locked lock3)")
	assert.ElementsMatch(t, []bool{false, true, true}, controllerLockedAfterSpend2, "controller coins after spendLock lock2")
	assert.ElementsMatch(t, []int64{recipient1TransferAmount, 1}, recipient1AmountsAfterSpend2, "recipient1 coins after spendLock lock2")
	assert.ElementsMatch(t, []bool{false, false}, recipient1LockedAfterSpend2, "recipient1 coins after spendLock lock2")

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("delegateLock then spendLock (ILockableCapability): delegate first lock to recipient2, spend using recipients pinned at createLock")
	log.L(ctx).Info("*************************************")
	var recipient2EthAddrStr string
	rpcerr = s.rpc.CallRPC(ctx, &recipient2EthAddrStr, "ptx_resolveVerifier", recipient2Name, algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.Nil(t, rpcerr)
	recipient2EthAddr := pldtypes.MustEthAddress(recipient2EthAddrStr)
	// delegateLock requires msg.sender == current lock spender (same public submitter as createLock for lock1).
	zeto.DelegateLockV1(ctx, s.tb, lockID1, recipient2EthAddr, tr1.PreparedTransaction.From)

	spendTxResult := zeto.PrepareSpendLock(ctx, s.tb, pld, &helpers.SpendLockRequest{
		From: controllerName, LockId: lockID1,
	}).SignAndSend(recipient2Name).Wait(5 * time.Second)
	require.NoError(t, spendTxResult.Error())
	require.NotNil(t, spendTxResult.Receipt())

	// inspect all the coins after second spendLock (lock1 spent; lock3 still active)
	// non-batch: recipient1 {25, 1, 1}; controller {2}, {1 locked}
	// batch: recipient1 {15, 1, 1}; recipient2 {40}; controller {2}, {1 locked}
	count = 0
	var controllerAmounts4 []int64
	var controllerLocked4 []bool
	var recipient1Amounts4 []int64
	var recipient1Locked4 []bool
	coinsAfterSpendToRecipient := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		time.Sleep(1 * time.Second)
		count++
		log.L(ctx).Infof("\n==> Count after spendLock lock1: %d\n", len(coins))
		for i, coin := range coins {
			log.L(ctx).Infof("\t==> Coin %d: %+v\n", i, coin)
		}
		controllerAmounts4 = []int64{}
		controllerLocked4 = []bool{}
		recipient1Amounts4 = []int64{}
		recipient1Locked4 = []bool{}
		for _, coin := range coins {
			owner := coin.Data.Owner.String()
			amount := coin.Data.Amount.Int().Int64()
			switch owner {
			case controllerAddr.String():
				controllerAmounts4 = append(controllerAmounts4, amount)
				controllerLocked4 = append(controllerLocked4, coin.Data.Locked)
			case recipient1Addr.String():
				recipient1Amounts4 = append(recipient1Amounts4, amount)
				recipient1Locked4 = append(recipient1Locked4, coin.Data.Locked)
			}
		}
		return (len(coins) == expectedCoinsAfterSpendLock && len(controllerAmounts4) == 2 && len(recipient1Amounts4) == 3) || count >= 5
	})
	require.Len(t, coinsAfterSpendToRecipient, expectedCoinsAfterSpendLock)
	assert.ElementsMatch(t, []int64{2, 1}, controllerAmounts4, "controller coins after spendLock lock1 (remainder 2 + locked lock3)")
	assert.ElementsMatch(t, []bool{false, true}, controllerLocked4, "controller coins after spendLock lock1")
	assert.ElementsMatch(t, []int64{recipient1TransferAmount, 1, 1}, recipient1Amounts4, "recipient1 coins after spendLock lock1")
	assert.ElementsMatch(t, []bool{false, false, false}, recipient1Locked4, "recipient1 coins after spendLock lock1")

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "2", balanceOfResult["totalBalance"].(string), "Balance of controller should be 2 before cancelLock lock3")

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("cancelLock (ILockableCapability): return lock3 collateral to controller")
	log.L(ctx).Info("*************************************")
	cancelTxResult := zeto.PrepareCancelLock(ctx, s.tb, pld, &helpers.CancelLockRequest{
		From: controllerName, LockId: lockID3,
	}).SignAndSend(controllerName).Wait(5 * time.Second)
	require.NoError(t, cancelTxResult.Error())
	require.NotNil(t, cancelTxResult.Receipt())

	count = 0
	var controllerAmountsAfterCancel []int64
	var controllerLockedAfterCancel []bool
	coinsAfterCancelLock := findAvailableZetoCoinsUnlockedAndLocked(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), isNullifiersToken, zetoAddress, 100, func(coins []*types.ZetoCoinState) bool {
		time.Sleep(1 * time.Second)
		count++
		controllerAmountsAfterCancel = []int64{}
		controllerLockedAfterCancel = []bool{}
		for _, coin := range coins {
			if coin.Data.Owner.String() != controllerAddr.String() {
				continue
			}
			controllerAmountsAfterCancel = append(controllerAmountsAfterCancel, coin.Data.Amount.Int().Int64())
			controllerLockedAfterCancel = append(controllerLockedAfterCancel, coin.Data.Locked)
		}
		var controllerUnlockedTotal int64
		for i, locked := range controllerLockedAfterCancel {
			if locked {
				continue
			}
			controllerUnlockedTotal += controllerAmountsAfterCancel[i]
		}
		// Wait until cancelLock lock3 is reflected (v0.5.1 indexing can lag; do not exit on len>=1 alone).
		hasLocked := false
		for _, locked := range controllerLockedAfterCancel {
			if locked {
				hasLocked = true
				break
			}
		}
		return (controllerUnlockedTotal == 3 && !hasLocked) || count >= 5
	})
	require.NotEmpty(t, coinsAfterCancelLock)
	var controllerUnlockedTotalAfterCancel int64
	for i, locked := range controllerLockedAfterCancel {
		if !locked {
			controllerUnlockedTotalAfterCancel += controllerAmountsAfterCancel[i]
		}
	}
	assert.Equal(t, int64(3), controllerUnlockedTotalAfterCancel, "controller unlocked total after cancelLock lock3")
	assert.NotContains(t, controllerLockedAfterCancel, true, "controller has no locked coins after cancelLock lock3")

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "3", balanceOfResult["totalBalance"].(string), "Balance of controller should be 3 after cancelLock lock3")

	if isNullifiersToken {
		requireNoLockedCoinNullifiers(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), zetoAddress)
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Spend the outputs created by spendLock and cancelLock")
	log.L(ctx).Info("*************************************")
	// recipient1's two 1-value coins are the outputs pinned at createLock and created by spendLock. Spending its whole
	// balance forces them to be selected, which needs their nullifiers (nullifier tokens) and their SMT leaves.
	recipient1Total := recipient1TransferAmount + 2
	zeto.Transfer(ctx, []string{recipient3Name}, []uint64{uint64(recipient1Total)}).SignAndSend(recipient1Name, true).Wait()
	balanceOfResult = zeto.BalanceOf(ctx, recipient1Name).SignAndCall(recipient1Name).Wait()
	assert.Equal(t, "0", balanceOfResult["totalBalance"].(string), "recipient1 spent every coin, including those from spendLock")

	// the controller's 3 is its remainder 2 plus the 1 returned by cancelLock
	zeto.Transfer(ctx, []string{recipient2Name}, []uint64{3}).SignAndSend(controllerName, true).Wait()
	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "0", balanceOfResult["totalBalance"].(string), "the controller spent every coin, including the one from cancelLock")
}

// requireNoLockedCoinNullifiers asserts that no locked coin of a V1 pool has a nullifier.
func requireNoLockedCoinNullifiers(t *testing.T, ctx context.Context, rpc rpcclient.Client, domainName, coinSchemaID string, address *pldtypes.EthAddress) {
	locked := query.NewQueryBuilder().Limit(100).Equal("locked", true).Query()
	withNullifiers := findAvailableCoins[types.ZetoCoinState](t, ctx, rpc, domainName, coinSchemaID, "pstate_queryContractNullifiers", address, locked)
	assert.Empty(t, withNullifiers, "V1 locked collateral is spent by commitment and must not have a nullifier")
}
