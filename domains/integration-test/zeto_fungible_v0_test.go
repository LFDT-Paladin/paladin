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

package integrationtest

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/LFDT-Paladin/paladin/common/go/pkg/log"
	"github.com/LFDT-Paladin/paladin/domains/integration-test/helpers"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/constants"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/types"
	"github.com/LFDT-Paladin/paladin/domains/zeto/pkg/zetosigner"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/pldtypes"
	"github.com/LFDT-Paladin/paladin/sdk/go/pkg/query"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/algorithms"
	"github.com/LFDT-Paladin/paladin/toolkit/pkg/verifiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestFungibleZetoSuite(t *testing.T) {
	if !helpers.ZetoZKArtifactsPresent(types.ZetoVariant_V0) {
		t.Skip("ZKP artifacts missing for V0 (extract with Gradle :domains:zeto:extractZetoZkpVariants)")
	}
	suite.Run(t, &fungibleTestSuiteHelper{
		zetoDomainTestSuite: zetoDomainTestSuite{
			variant:       types.ZetoVariant_V0,
			contractsFile: "./zeto/config-for-deploy-fungible.yaml",
		},
	})
}

type fungibleTestSuiteHelper struct {
	zetoDomainTestSuite
}

func (s *fungibleTestSuiteHelper) Test_Zeto_Anon() {
	s.testZeto(s.T(), constants.TOKEN_ANON, false, false)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonBatch() {
	s.testZeto(s.T(), constants.TOKEN_ANON, true, false)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonEnc() {
	s.testZeto(s.T(), constants.TOKEN_ANON_ENC, false, false)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonEncBatch() {
	s.testZeto(s.T(), constants.TOKEN_ANON_ENC, true, false)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonNullifier() {
	s.testZeto(s.T(), constants.TOKEN_ANON_NULLIFIER, false, true)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonNullifierBatch() {
	s.testZeto(s.T(), constants.TOKEN_ANON_NULLIFIER, true, true)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonNullifierKyc() {
	s.testZeto(s.T(), constants.TOKEN_ANON_NULLIFIER_KYC, false, true, true)
}

func (s *fungibleTestSuiteHelper) Test_Zeto_AnonNullifierKycBatch() {
	s.testZeto(s.T(), constants.TOKEN_ANON_NULLIFIER_KYC, true, true, true)
}

func (s *fungibleTestSuiteHelper) testZeto(t *testing.T, tokenName string, useBatch bool, isNullifiersToken bool, isKycToken ...bool) {
	receipts := subscribeToZetoReceipts(s.T(), s.pldClient, s.domainName)
	defer receipts.close(s.T())

	ctx := context.Background()
	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Deploying an instance of the %s token", tokenName)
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

	// Zeto receipts identify owners by their Baby Jubjub public key
	controllerAddr := s.resolveZetoKey(t, ctx, controllerName)
	recipient1Addr := s.resolveZetoKey(t, ctx, recipient1Name)
	recipient2Addr := s.resolveZetoKey(t, ctx, recipient2Name)
	recipient3Addr := s.resolveZetoKey(t, ctx, recipient3Name)

	if len(isKycToken) > 0 && isKycToken[0] {
		for name, addr := range map[string]pldtypes.Bytes32{
			controllerName: controllerAddr,
			recipient1Name: recipient1Addr,
			recipient2Name: recipient2Addr,
			recipient3Name: recipient3Addr,
		} {
			log.L(ctx).Infof("Registering participant %s in the KYC registry (pubKey=%s)", name, addr.String())
			pubKey, err := zetosigner.DecodeBabyJubJubPublicKey(addr.HexString())
			require.NoError(t, err)
			zeto.Register(ctx, s.tb, controllerName, []*big.Int{pubKey.X, pubKey.Y})
		}

		time.Sleep(5 * time.Second) // wait for the KYC registry to be updated
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Mint two UTXOs (10, 20) from controller to controller")
	log.L(ctx).Info("*************************************")
	mintReceipt := receipts.invokeAndWait(t, zeto.Mint(ctx, controllerName, []uint64{10, 20}), controllerName)
	assert.Empty(t, mintReceipt.States.Inputs)
	require.Len(t, mintReceipt.States.Outputs, 2)
	assert.Empty(t, mintReceipt.States.LockedInputs)
	assert.Empty(t, mintReceipt.States.LockedOutputs)
	// One transfer is reported per mint entry, in entry order, even though both are to the same owner -
	// each entry carries its own data, so they are not combined
	require.Len(t, mintReceipt.Transfers, 2)
	for i, amount := range []int64{10, 20} {
		assert.Empty(t, mintReceipt.Transfers[i].From, "a mint has no sender")
		assert.Equal(t, controllerAddr.String(), mintReceipt.Transfers[i].To.String())
		assert.Equal(t, amount, mintReceipt.Transfers[i].Amount.Int().Int64())
		assert.Nil(t, mintReceipt.Transfers[i].TokenID, "a fungible transfer has no token id")
	}

	jq := query.NewQueryBuilder().Limit(100).Equal("locked", false).Query()
	methodName := "pstate_queryContractStates"
	if isNullifiersToken {
		methodName = "pstate_queryContractNullifiers"
	}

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
	// for testing the batch circuits, we mint the 3rd UTXO
	if useBatch {
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Mint 30 from controller to controller")
		log.L(ctx).Info("*************************************")
		batchMintReceipt := receipts.invokeAndWait(t, zeto.Mint(ctx, controllerName, []uint64{30}), controllerName)
		assert.Empty(t, batchMintReceipt.States.Inputs)
		require.Len(t, batchMintReceipt.States.Outputs, 1)
		require.Len(t, batchMintReceipt.Transfers, 1)
		assert.Equal(t, controllerAddr.String(), batchMintReceipt.Transfers[0].To.String())
		assert.Equal(t, int64(30), batchMintReceipt.Transfers[0].Amount.Int().Int64())

		balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
		assert.Equal(t, "60", balanceOfResult["totalBalance"].(string), "Balance of controller should be 60")
	}

	if useBatch {
		// for testing the batch circuits, we transfer 55 which would require 3 UTXOs (>2)
		amount1 := 15
		amount2 := 40
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Transfer %d from controller to recipient1 (%d) and recipient2 (%d)", amount1+amount2, amount1, amount2)
		log.L(ctx).Info("*************************************")
		transferReceipt := receipts.invokeAndWait(t, zeto.Transfer(ctx, []string{recipient1Name, recipient2Name}, []uint64{uint64(amount1), uint64(amount2)}), controllerName)
		// all three coins (10, 20, 30) are spent to produce 15, 40 and 5 of change
		require.Len(t, transferReceipt.States.Inputs, 3)
		require.Len(t, transferReceipt.States.Outputs, 3)
		require.Len(t, transferReceipt.Transfers, 2, "the change back to the sender is not a transfer")
		requireTransferTo(t, transferReceipt.Transfers, controllerAddr, recipient1Addr, int64(amount1))
		requireTransferTo(t, transferReceipt.Transfers, controllerAddr, recipient2Addr, int64(amount2))
	} else {
		amount := 25
		log.L(ctx).Info("*************************************")
		log.L(ctx).Infof("Transfer %d from controller to recipient1", amount)
		log.L(ctx).Info("*************************************")
		transferReceipt := receipts.invokeAndWait(t, zeto.Transfer(ctx, []string{recipient1Name}, []uint64{uint64(amount)}), controllerName)
		// both coins (10, 20) are spent to produce 25 and 5 of change
		require.Len(t, transferReceipt.States.Inputs, 2)
		require.Len(t, transferReceipt.States.Outputs, 2)
		require.Len(t, transferReceipt.Transfers, 1, "the change back to the sender is not a transfer")
		requireTransferTo(t, transferReceipt.Transfers, controllerAddr, recipient1Addr, int64(amount))
	}

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "5", balanceOfResult["totalBalance"].(string), "Balance of controller should be 5")

	// check that we now only have one unspent coin, of value 5
	// one for the controller from the successful transaction as change (value=5)
	// one for the recipient (value=25)
	expectedCoins := 2
	if useBatch {
		// one for the controller from the successful transaction as change (value=5)
		// one for the recipient1 (value=15)
		// one for the recipient2 (value=40)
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
		assert.Equal(t, int64(15), coins[0].Data.Amount.Int().Int64()) // state for recipient1
		assert.Equal(t, int64(40), coins[1].Data.Amount.Int().Int64()) // state for recipient2
		assert.Equal(t, int64(5), coins[2].Data.Amount.Int().Int64())  // change for controller
		assert.Equal(t, controllerAddr.String(), coins[2].Data.Owner.String())
	} else {
		assert.Equal(t, int64(25), coins[0].Data.Amount.Int().Int64()) // state for recipient1
		assert.Equal(t, int64(5), coins[1].Data.Amount.Int().Int64())  // change for controller
		assert.Equal(t, controllerAddr.String(), coins[1].Data.Owner.String())
	}

	log.L(ctx).Infof("Mint 100 in ERC20 to controller")
	zeto.MintERC20(ctx, s.tb, *erc20Address, 100, controllerName, controllerEthAddr)

	log.L(ctx).Infof("Approve Zeto (%s) to spend from the controller account (%s)", zetoAddress.String(), controllerEthAddr)
	zeto.ApproveERC20(ctx, s.tb, *erc20Address, 100, controllerName)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Deposit from ERC20 balance to Zeto")
	log.L(ctx).Info("*************************************")
	depositReceipt := receipts.invokeAndWait(t, zeto.Deposit(ctx, 100), controllerName)
	assert.Empty(t, depositReceipt.States.Inputs)
	// the deposit call produces two output UTXOs, one bearing the amount and one of zero value
	require.Len(t, depositReceipt.States.Outputs, 2)
	// only the coin bearing the amount is a transfer - the zero-value padding coin is not reported
	require.Len(t, depositReceipt.Transfers, 1)
	// deposit takes no data parameter and records no info state, so the transfer carries no data
	assert.Empty(t, depositReceipt.Transfers[0].Data)
	assert.Empty(t, depositReceipt.Transfers[0].From, "value entering the token has no sender")
	assert.Equal(t, controllerAddr.String(), depositReceipt.Transfers[0].To.String())
	assert.Equal(t, int64(100), depositReceipt.Transfers[0].Amount.Int().Int64())

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "105", balanceOfResult["totalBalance"].(string), "Balance of controller should be 105")

	expectedCoins += 2 // the deposit call produces 2 output UTXOs for the receiver
	coins = findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
		return len(coins) >= expectedCoins
	})
	require.Len(t, coins, expectedCoins)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Withdraw back to ERC20 balance from Zeto")
	log.L(ctx).Info("*************************************")
	withdrawReceipt := receipts.invokeAndWait(t, zeto.Withdraw(ctx, 100), controllerName)
	assert.NotEmpty(t, withdrawReceipt.States.Inputs)
	require.Len(t, withdrawReceipt.States.Outputs, 1, "withdrawing returns the remainder as a single coin")
	// withdrawing takes value out of the token, so it is reported as a burn with no recipient
	require.Len(t, withdrawReceipt.Transfers, 1)
	assert.Equal(t, controllerAddr.String(), withdrawReceipt.Transfers[0].From.String())
	assert.Empty(t, withdrawReceipt.Transfers[0].To, "value leaving the token has no recipient")
	assert.Equal(t, int64(100), withdrawReceipt.Transfers[0].Amount.Int().Int64())

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "5", balanceOfResult["totalBalance"].(string), "Balance of controller should be 5")

	if tokenName != constants.TOKEN_ANON && tokenName != constants.TOKEN_ANON_NULLIFIER {
		// for now the lock and transferLocked flow is only covered for the ANON and ANON_NULLIFIER tokens
		return
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Lock some UTXOs and delegate the lock to recipient1")
	log.L(ctx).Info("*************************************")
	// the delegate being recipient1 is just for testing purposes, in a real scenario the delegate would be
	// a smart contract (such as playing the role of a trade orchestrator or escrow)
	var recipient1EthAddrStr string
	rpcerr = s.rpc.CallRPC(ctx, &recipient1EthAddrStr, "ptx_resolveVerifier", recipient1Name, algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.Nil(t, rpcerr)
	recipient1EthAddr := pldtypes.MustEthAddress(recipient1EthAddrStr)
	for i := range 2 {
		lockReceipt := receipts.invokeAndWait(t, zeto.Lock(ctx, recipient1EthAddr, 1), controllerName)
		// Locking replaces unlocked value with locked value belonging to the same party, so the locked
		// coin is reported separately and nothing is reported as having moved
		assert.NotEmpty(t, lockReceipt.States.Inputs, "lock %d", i)
		assert.Empty(t, lockReceipt.States.LockedInputs, "lock %d", i)
		require.Len(t, lockReceipt.States.LockedOutputs, 1, "lock %d", i)
		assert.Empty(t, lockReceipt.Transfers, "lock %d moves no value", i)
	}

	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "3", balanceOfResult["totalBalance"].(string), "Balance of controller should be 3")

	jq = query.NewQueryBuilder().Limit(100).Equal("locked", true).Query()
	coins = findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), "pstate_queryContractStates", zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
		return len(coins) >= 2
	})
	require.Len(t, coins, 2)
	if isNullifiersToken {
		// On a V0 pool transferLocked spends a locked coin with its nullifier (anon_nullifier_transferLocked), and
		// finds it with a nullifier-backed query, so lock must register a nullifier for every locked output.
		lockedWithNullifiers := findAvailableCoins[types.ZetoCoinState](t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq)
		require.Len(t, lockedWithNullifiers, 2, "the V0 locked outputs must have nullifiers, because transferLocked spends them with one")
	}
	locked1, _ := coins[0].Data.Hash(ctx)
	locked2, _ := coins[1].Data.Hash(ctx)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Recipient1 unlocks one of the locked UTXOs %s", locked2.String())
	log.L(ctx).Info("*************************************")
	// unlocking by calling transferlocked()
	unlockReceipt := receipts.invokeAndWait(t, zeto.TransferLocked(ctx, locked2, recipient1Name, controllerName, 1), controllerName)
	assert.Empty(t, unlockReceipt.States.Inputs)
	require.Len(t, unlockReceipt.States.LockedInputs, 1, "the locked coin is spent")
	require.Len(t, unlockReceipt.States.Outputs, 1, "and replaced with an unlocked coin")
	assert.Empty(t, unlockReceipt.States.LockedOutputs)
	// the coin was unlocked back to its own owner, so no value changed hands
	assert.Empty(t, unlockReceipt.Transfers)

	// the unlocked coin counts towards the controller's balance again, which for a nullifier token needs its nullifier
	balanceOfResult = zeto.BalanceOf(ctx, controllerName).SignAndCall(controllerName).Wait()
	assert.Equal(t, "4", balanceOfResult["totalBalance"].(string), "Balance of controller should be 4 after unlocking 1")
	if isNullifiersToken {
		// and the spent locked coin is retired from the nullifier-backed view, leaving only locked1
		findAvailableCoins(t, ctx, s.rpc, s.domain.Name(), s.domain.CoinSchemaID(), methodName, zetoAddress, jq, func(coins []*types.ZetoCoinState) bool {
			return len(coins) == 1
		})
	}

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Recipient1 delegates the lock to recipient2")
	log.L(ctx).Info("*************************************")
	var recipient2EthAddrStr string
	rpcerr = s.rpc.CallRPC(ctx, &recipient2EthAddrStr, "ptx_resolveVerifier", recipient2Name, algorithms.ECDSA_SECP256K1, verifiers.ETH_ADDRESS)
	require.Nil(t, rpcerr)

	recipient2EthAddr := pldtypes.MustEthAddress(recipient2EthAddrStr)
	zeto.DelegateLock(ctx, s.tb, locked1, recipient2EthAddr, recipient1Name)

	log.L(ctx).Info("*************************************")
	log.L(ctx).Infof("Transfer locked UTXO %s to recipient3", locked1.String())
	log.L(ctx).Info("*************************************")
	// the owner of the locked UTXO is the controller, who needs to generate the proof for the transfer.
	result := zeto.TransferLocked(ctx, locked1, recipient2Name, recipient3Name, 1).Prepare(controllerName)

	// testbed_prepare builds the domain receipt from the states it just assembled, which is the only
	// place we can see the receipt for a transfer the delegate submits on the owner's behalf
	require.NotNil(t, result.DomainReceipt)
	var preparedReceipt types.ZetoDomainReceipt
	require.NoError(t, json.Unmarshal(result.DomainReceipt, &preparedReceipt))
	require.Len(t, preparedReceipt.States.LockedInputs, 1)
	assert.Empty(t, preparedReceipt.States.Inputs)
	require.Len(t, preparedReceipt.States.Outputs, 1)
	require.Len(t, preparedReceipt.Transfers, 1)
	// the locked coin belongs to the controller, so that is who the value moves from
	requireTransferTo(t, preparedReceipt.Transfers, controllerAddr, recipient3Addr, 1)

	// the delegate of the locked UTXO is recipient2, who needs to send the prepared transaction
	zeto.SendTransferLocked(ctx, s.tb, recipient2Name, result)
}

func (s *zetoDomainTestSuite) setupContractsAbi(t *testing.T, ctx context.Context, tokenName string) {
	var result pldtypes.HexBytes

	contractAbi, ok := s.deployedContracts.DeployedContractAbis[tokenName]
	require.True(t, ok, "Missing ABI for contract %s", tokenName)
	rpcerr := s.rpc.CallRPC(ctx, &result, "ptx_storeABI", contractAbi)
	if rpcerr != nil {
		require.NoError(t, rpcerr.RPCError())
	}
}
