/*
 * Copyright Consensys Incorporated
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

package net.consensys.linea.plugins.rpc.capture;

import com.google.auto.service.AutoService;
import java.util.Map;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.AbstractLineaRequiredPlugin;
import net.consensys.linea.plugins.LineaOptionsPluginConfiguration;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.BlockchainService;
import org.hyperledger.besu.plugin.services.RpcEndpointRegistry;
import org.hyperledger.besu.plugin.services.TraceService;

/**
 * Registers RPC endpoints .This class provides an RPC endpoint named
 * 'generateConflatedTracesToFileV0' under the 'rollup' namespace. It uses {@link CaptureToFile} to
 * generate conflated file traces. This class provides an RPC endpoint named
 * 'generateConflatedTracesToFileV0' under the 'rollup' namespace.
 */
@AutoService(BesuPlugin.class)
@Slf4j
public class CaptureEndpointServicePlugin extends AbstractLineaRequiredPlugin {
  private CaptureToFile method;

  /**
   * Register the RPC service.
   *
   * @param context the registration-phase context
   */
  @Override
  public void doRegister(final RegistrationContext context) {
    method = new CaptureToFile();

    createAndRegister(method, context.getBesuService(RpcEndpointRegistry.class));
  }

  /**
   * Create and register the RPC service.
   *
   * @param method the RollupGenerateConflatedTracesToFileV0 method to be used.
   * @param rpcEndpointRegistry the registry to register the endpoint with.
   */
  private void createAndRegister(
      final CaptureToFile method, final RpcEndpointRegistry rpcEndpointRegistry) {
    rpcEndpointRegistry.registerRPCEndpoint(
        method.getNamespace(), method.getName(), method::execute);
  }

  @Override
  public Map<String, LineaOptionsPluginConfiguration> getLineaPluginConfigMap() {
    return Map.of();
  }

  /**
   * Provides the RPC method with the Besu services it uses, which exist only from this phase.
   *
   * @param context the start-phase context
   */
  @Override
  public void start(final StartContext context) {
    super.start(context);
    method.init(
        context.getBesuService(TraceService.class),
        context.getBesuService(BlockchainService.class));
  }
}
