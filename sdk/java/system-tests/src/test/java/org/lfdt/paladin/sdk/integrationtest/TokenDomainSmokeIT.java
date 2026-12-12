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
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.UUID;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.lfdt.paladin.sdk.core.transaction.TransactionReceipt;
import org.lfdt.paladin.sdk.core.types.HexUint256;
import org.lfdt.paladin.sdk.domains.noto.NotoConstructorParams;
import org.lfdt.paladin.sdk.domains.noto.NotoFactory;
import org.lfdt.paladin.sdk.domains.noto.NotoInstance;
import org.lfdt.paladin.sdk.domains.noto.NotoMintParams;
import org.lfdt.paladin.sdk.domains.noto.NotoTransferParams;
import org.lfdt.paladin.sdk.domains.zeto.ZetoConstructorParams;
import org.lfdt.paladin.sdk.domains.zeto.ZetoFactory;
import org.lfdt.paladin.sdk.domains.zeto.ZetoInstance;
import org.lfdt.paladin.sdk.domains.zeto.ZetoMintParams;
import org.lfdt.paladin.sdk.domains.zeto.ZetoTransfer;
import org.lfdt.paladin.sdk.domains.zeto.ZetoTransferParams;

/** Deploys a Noto token and a Zeto token, then mints and transfers between two identities. */
@Timeout(300)
class TokenDomainSmokeIT extends BasePaladinIT {

  private static final Duration RECEIPT_TIMEOUT = Duration.ofSeconds(120);
  private static final HexUint256 MINTED = HexUint256.of(100);
  private static final HexUint256 SENT = HexUint256.of(40);
  private static final HexUint256 REMAINING = HexUint256.of(60);

  @Test
  void notoMintsAndTransfers() {
    final String suffix = UUID.randomUUID().toString();
    final String notary = identity("noto.notary", suffix);
    final String holder = identity("noto.holder", suffix);
    final String recipient = identity("noto.recipient", suffix);

    final NotoInstance token =
        new NotoFactory(client(), "noto")
            .newNoto(
                notary,
                NotoConstructorParams.basic(notary).withName("NotoSmoke").withSymbol("NSM"),
                Optional.of("java-noto-deploy-" + suffix))
            .waitForDeploy(RECEIPT_TIMEOUT)
            .join();
    assertEquals("noto", token.domain());
    assertNotNull(token.address(), "noto deployment receipt has no contract address");
    assertEquals("NotoSmoke", token.name(notary).join());
    assertEquals("NSM", token.symbol(notary).join());

    final TransactionReceipt minted =
        token
            .mint(
                notary,
                new NotoMintParams(holder, MINTED, null),
                Optional.of("java-noto-mint-" + suffix))
            .waitForReceipt(RECEIPT_TIMEOUT)
            .join();
    assertTrue(minted.success(), minted.failureMessage());
    assertEquals(MINTED, token.balanceOf(notary, holder).join().totalBalance());

    final TransactionReceipt transferred =
        token
            .transfer(
                holder,
                new NotoTransferParams(recipient, SENT, null),
                Optional.of("java-noto-transfer-" + suffix))
            .waitForReceipt(RECEIPT_TIMEOUT)
            .join();
    assertTrue(transferred.success(), transferred.failureMessage());
    assertEquals(REMAINING, token.balanceOf(holder, holder).join().totalBalance());
    assertEquals(SENT, token.balanceOf(recipient, recipient).join().totalBalance());
    assertFalse(token.balanceOf(holder, holder).join().overflow());
  }

  @Test
  void zetoMintsAndTransfers() {
    final String suffix = UUID.randomUUID().toString();
    final String issuer = identity("zeto.issuer", suffix);
    final String holder = identity("zeto.holder", suffix);
    final String recipient = identity("zeto.recipient", suffix);

    final ZetoInstance token =
        new ZetoFactory(client(), "zeto")
            .newZeto(
                issuer,
                new ZetoConstructorParams("Zeto_Anon"),
                Optional.of("java-zeto-deploy-" + suffix))
            .waitForDeploy(RECEIPT_TIMEOUT)
            .join();
    assertEquals("zeto", token.domain());
    assertNotNull(token.address(), "zeto deployment receipt has no contract address");

    final TransactionReceipt minted =
        token
            .mint(
                issuer,
                new ZetoMintParams(List.of(new ZetoTransfer(holder, MINTED, null))),
                Optional.of("java-zeto-mint-" + suffix))
            .waitForReceipt(RECEIPT_TIMEOUT)
            .join();
    assertTrue(minted.success(), minted.failureMessage());
    assertEquals(MINTED, token.balanceOf(holder, holder).join().totalBalance());

    final TransactionReceipt transferred =
        token
            .transfer(
                holder,
                new ZetoTransferParams(List.of(new ZetoTransfer(recipient, SENT, null))),
                Optional.of("java-zeto-transfer-" + suffix))
            .waitForReceipt(RECEIPT_TIMEOUT)
            .join();
    assertTrue(transferred.success(), transferred.failureMessage());
    assertEquals(REMAINING, token.balanceOf(holder, holder).join().totalBalance());
    assertEquals(SENT, token.balanceOf(recipient, recipient).join().totalBalance());
    assertFalse(token.balanceOf(holder, holder).join().overflow());
  }

  private String identity(final String role, final String suffix) {
    return "java." + role + "." + suffix + "@" + expectedNodeName();
  }
}
