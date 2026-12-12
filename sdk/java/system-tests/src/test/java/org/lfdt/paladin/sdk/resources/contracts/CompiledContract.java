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
package org.lfdt.paladin.sdk.resources.contracts;

import com.fasterxml.jackson.databind.JsonNode;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.util.List;
import org.lfdt.paladin.sdk.core.abi.AbiEntry;
import org.lfdt.paladin.sdk.core.json.PaladinObjectMapper;

/**
 * ABI and bytecode for one contract. Integration tests and operator end-to-end tests share the
 * artifacts under {@code src/test/java/org/lfdt/paladin/sdk/resources/abi}.
 */
public final class CompiledContract {

  private static final String CONTRACT_ROOT = "/org/lfdt/paladin/sdk/resources/abi/";

  private final List<AbiEntry> abi;
  private final String bytecode;

  private CompiledContract(final List<AbiEntry> abi, final String bytecode) {
    this.abi = abi;
    this.bytecode = bytecode;
  }

  /**
   * Loads {@code resources/abi/<name>.json}. The file has an {@code abi} array and a {@code
   * bytecode} string.
   *
   * @param name the contract name, such as {@code SimpleStorage}
   * @return the ABI and bytecode
   */
  public static CompiledContract load(final String name) {
    final JsonNode contractNode = read(CONTRACT_ROOT + name + ".json");
    final JsonNode abiNode = contractNode.get("abi");
    final JsonNode bytecodeNode = contractNode.get("bytecode");
    if (abiNode == null || bytecodeNode == null) {
      throw new IllegalStateException("contract " + name + " must contain abi and bytecode");
    }
    try {
      final AbiEntry[] abi = PaladinObjectMapper.shared().treeToValue(abiNode, AbiEntry[].class);
      return new CompiledContract(List.of(abi), bytecodeNode.asText());
    } catch (final IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  private static JsonNode read(final String resource) {
    try (InputStream in = CompiledContract.class.getResourceAsStream(resource)) {
      if (in == null) {
        throw new IllegalStateException("missing test resource " + resource);
      }
      return PaladinObjectMapper.shared().readTree(in);
    } catch (final IOException e) {
      throw new UncheckedIOException(e);
    }
  }

  /**
   * @return the contract ABI
   */
  public List<AbiEntry> abi() {
    return abi;
  }

  /**
   * @return the deployment bytecode
   */
  public String bytecode() {
    return bytecode;
  }
}
