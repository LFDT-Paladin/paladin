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

import java.util.Objects;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Tag;
import org.lfdt.paladin.sdk.client.PaladinClient;

/**
 * Opens one {@link PaladinClient} per test against a Paladin node that is already running.
 *
 * <p>This suite does not start a node. {@value #URL_PROPERTY} is the HTTP JSON-RPC endpoint
 * (default {@value #DEFAULT_URL}, operator node 1). {@value #NODE_NAME_PROPERTY} is the name that
 * node reports (default {@value #DEFAULT_NODE_NAME}). Override either with a Gradle {@code -D}
 * property, for example {@code -Dpaladin.url=http://127.0.0.1:8548}.
 */
@Tag("integration")
abstract class BasePaladinIT {

  static final String URL_PROPERTY = "paladin.url";

  static final String NODE_NAME_PROPERTY = "paladin.nodeName";

  static final String DEFAULT_URL = "http://127.0.0.1:31548";

  static final String DEFAULT_NODE_NAME = "node1";

  private PaladinClient client;

  @BeforeEach
  void connect() {
    client = PaladinClient.http(nodeUrl());
  }

  @AfterEach
  void disconnect() {
    if (client != null) {
      client.close();
      client = null;
    }
  }

  /** The client connected for the current test. */
  protected final PaladinClient client() {
    return Objects.requireNonNull(client, "client");
  }

  /** HTTP JSON-RPC URL of the node under test. */
  protected final String nodeUrl() {
    return configured(URL_PROPERTY, DEFAULT_URL);
  }

  /** Node name the transport namespace is expected to report. */
  protected final String expectedNodeName() {
    return configured(NODE_NAME_PROPERTY, DEFAULT_NODE_NAME);
  }

  private static String configured(final String property, final String fallback) {
    final String value = System.getProperty(property);
    if (value == null || value.isBlank()) {
      return fallback;
    }
    return value;
  }
}
