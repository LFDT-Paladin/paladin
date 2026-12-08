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
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;

import java.util.List;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.lfdt.paladin.sdk.client.PaladinClient;
import org.lfdt.paladin.sdk.core.key.WalletInfo;
import org.lfdt.paladin.sdk.core.types.EthAddress;

/** Checks that a live node answers the calls every later integration test depends on. */
@Timeout(60)
class NodeConnectivityIT extends BasePaladinIT {

  @Test
  void nodeReportsItsNameAndLocalServices() {
    final PaladinClient node = client();

    assertEquals(expectedNodeName(), node.transport().nodeName().join(), "transport_nodeName");

    final List<String> transports = node.transport().localTransports().join();
    assertNotNull(transports, "transport_localTransports");
    assertFalse(transports.isEmpty(), "node reported no local transports");
    for (String transport : transports) {
      assertNotNull(transport);
      assertFalse(transport.isBlank(), "local transport name");
      final String details = node.transport().localTransportDetails(transport).join();
      assertNotNull(details, "transport_localTransportDetails(" + transport + ")");
      assertFalse(details.isBlank(), "transport details for " + transport);
    }

    final List<WalletInfo> wallets = node.keyManager().wallets().join();
    assertNotNull(wallets, "keymgr_wallets");
    for (WalletInfo wallet : wallets) {
      assertNotNull(wallet.name());
      assertFalse(wallet.name().isBlank(), "wallet name");
    }

    assertNotNull(node.registry().registries().join(), "reg_registries");
    assertNotNull(node.transport().peers().join(), "transport_peers");
  }

  @Test
  void nodeResolvesAFreshLocalIdentity() {
    final String identity = "java.it." + UUID.randomUUID();
    final EthAddress address = client().keyManager().resolveEthAddress(identity).join();
    assertNotNull(address, "keymgr_resolveEthAddress");
    assertFalse(address.isZero(), "resolved address for " + identity);
  }
}
