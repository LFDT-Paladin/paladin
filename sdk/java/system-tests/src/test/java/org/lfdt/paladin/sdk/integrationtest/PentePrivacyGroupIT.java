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
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.lfdt.paladin.sdk.core.transaction.TransactionReceipt;
import org.lfdt.paladin.sdk.core.types.EthAddress;
import org.lfdt.paladin.sdk.core.types.HexBytes;
import org.lfdt.paladin.sdk.domains.pente.PenteDeployParams;
import org.lfdt.paladin.sdk.domains.pente.PenteFactory;
import org.lfdt.paladin.sdk.domains.pente.PentePrivacyGroup;
import org.lfdt.paladin.sdk.domains.pente.PentePrivacyGroupParams;
import org.lfdt.paladin.sdk.domains.pente.PentePrivateContract;
import org.lfdt.paladin.sdk.resources.contracts.CompiledContract;

/** Creates a Pente privacy group on this node and runs a private contract inside it. */
@Timeout(180)
class PentePrivacyGroupIT extends BasePaladinIT {

  private static final Duration RECEIPT_TIMEOUT = Duration.ofSeconds(90);

  @Test
  void createsGroupAndRunsPrivateStorage() {
    final CompiledContract storage = CompiledContract.load("SimpleStorage");
    final String suffix = UUID.randomUUID().toString();
    final String alice = "java.pente." + suffix + "@" + expectedNodeName();
    final PenteFactory factory = new PenteFactory(client(), "pente");

    final PentePrivacyGroup created =
        factory
            .newPrivacyGroup(
                PentePrivacyGroupParams.of(alice)
                    .withName("java-pente-" + suffix)
                    .withEvmVersion("shanghai")
                    .withEndorsementType("group_scoped_identities"))
            .waitForDeploy(RECEIPT_TIMEOUT)
            .join();
    assertEquals("pente", created.domain());
    assertEquals(List.of(alice), created.members());
    assertNotNull(created.address(), "privacy group genesis did not confirm");

    final Optional<PentePrivacyGroup> resumed = factory.resumePrivacyGroup(created.id()).join();
    assertTrue(resumed.isPresent(), "created group was not visible by id");
    final PentePrivacyGroup group = resumed.get();
    assertEquals(created.address(), group.address());

    final EthAddress contract =
        group
            .deploy(
                new PenteDeployParams(
                    storage.abi(), HexBytes.fromString(storage.bytecode()), alice, Map.of("x", 4)),
                Optional.of("java-pente-deploy-" + suffix))
            .waitForDeploy(RECEIPT_TIMEOUT)
            .join();
    final PentePrivateContract privateStorage =
        new PentePrivateContract(group, storage.abi(), contract);

    final TransactionReceipt updated =
        privateStorage
            .sendTransaction(alice, "set", Map.of("_x", 9), Optional.of("java-pente-set-" + suffix))
            .waitForReceipt(RECEIPT_TIMEOUT)
            .join();
    assertTrue(updated.success(), updated.failureMessage());

    final JsonNode value = privateStorage.call(alice, "get", null).join();
    assertEquals("9", value.path("x").asText());
  }
}
