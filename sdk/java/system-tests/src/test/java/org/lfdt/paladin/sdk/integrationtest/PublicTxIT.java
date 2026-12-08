/*
 * Copyright contributors to Paladin, an LFDT project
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
package org.lfdt.paladin.sdk.integrationtest;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.fasterxml.jackson.databind.JsonNode;
import java.time.Duration;
import java.util.Map;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.lfdt.paladin.sdk.client.PaladinClient;
import org.lfdt.paladin.sdk.core.transaction.TransactionReceipt;
import org.lfdt.paladin.sdk.core.types.EthAddress;
import org.lfdt.paladin.sdk.resources.contracts.CompiledContract;

/** Deploys and updates a public contract on the base ledger. */
@Timeout(180)
class PublicTxIT extends BasePaladinIT {

  private static final Duration RECEIPT_TIMEOUT = Duration.ofSeconds(60);
  private static final String NUMBER_FORMAT = "mode=object&number=string";

  @Test
  void deploysAndUpdatesPublicStorage() {
    final CompiledContract contract = CompiledContract.load("SimpleStorage");
    final String sender = "java.public." + UUID.randomUUID() + "@" + expectedNodeName();
    final PaladinClient node = client();

    final TransactionReceipt deployed =
        node.newTx()
            .publicTx()
            .from(sender)
            .constructor()
            .abi(contract.abi())
            .bytecode(contract.bytecode())
            .inputs(Map.of("x", 7))
            .idempotencyKey("java-public-deploy-" + UUID.randomUUID())
            .receiptTimeout(RECEIPT_TIMEOUT)
            .send()
            .waitForReceipt()
            .join();
    assertTrue(deployed.success(), deployed.failureMessage());
    final EthAddress address = deployed.contractAddress();
    assertNotNull(address, "public deployment receipt has no contract address");
    assertNotNull(deployed.transactionHash(), "public deployment was not finalized on chain");
    assertEquals("7", readStored(node, contract, sender, address));

    final TransactionReceipt updated =
        node.newTx()
            .publicTx()
            .from(sender)
            .to(address)
            .abi(contract.abi())
            .function("set")
            .inputs(Map.of("_x", 11))
            .receiptTimeout(RECEIPT_TIMEOUT)
            .send()
            .waitForReceipt()
            .join();
    assertTrue(updated.success(), updated.failureMessage());
    assertEquals("11", readStored(node, contract, sender, address));
  }

  private static String readStored(
      final PaladinClient node,
      final CompiledContract contract,
      final String sender,
      final EthAddress address) {
    final JsonNode value =
        node.newTx()
            .publicTx()
            .from(sender)
            .to(address)
            .abi(contract.abi())
            .function("get")
            .dataFormat(NUMBER_FORMAT)
            .call()
            .join();
    return value.path("x").asText();
  }
}
