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

package net.consensys.linea.plugins.rpc.batchlinecount;

import com.google.auto.service.AutoService;
import net.consensys.linea.plugins.AbstractLineaSharedOptionsPlugin;
import net.consensys.linea.plugins.rpc.RequestLimiter;
import net.consensys.linea.plugins.rpc.RequestLimiterDispatcher;
import net.consensys.linea.plugins.rpc.RpcCliOptions;
import net.consensys.linea.plugins.rpc.RpcConfiguration;
import net.consensys.linea.plugins.rpc.linecounts.GenerateLineCountsV2;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.BlockchainService;
import org.hyperledger.besu.plugin.services.RpcEndpointRegistry;
import org.hyperledger.besu.plugin.services.TraceService;

/**
 * Sets up an RPC endpoint for generating trace counters.
 *
 * <p>The CountersEndpointServicePlugin registers an RPC endpoint named
 * 'getTracesCountersByBlockNumberV0' under the 'rollup' namespace. When this endpoint is called,
 * returns trace counters based on the provided request parameters. See {@link GenerateLineCountsV2}
 */
@AutoService(BesuPlugin.class)
public class ConflatedLineCountsEndpointServicePlugin extends AbstractLineaSharedOptionsPlugin {
  private ConflatedCountTracesV2 method;

  /**
   * Register the RPC service. The option values are bound when registration runs.
   *
   * @param context the registration-phase context
   */
  @Override
  public void register(final RegistrationContext context) {
    super.register(context);

    final RpcConfiguration rpcConfiguration =
        (RpcConfiguration) getConfigurationByKey(RpcCliOptions.CONFIG_KEY).optionsConfig();

    RequestLimiterDispatcher.setLimiterIfMissing(
        RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY,
        rpcConfiguration.concurrentRequestsLimit());
    final RequestLimiter reqLimiter =
        RequestLimiterDispatcher.getLimiter(
            RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY);

    method =
        new ConflatedCountTracesV2(
            reqLimiter, l1L2BridgeSharedConfiguration(), tracerSharedConfiguration());
    createAndRegister(method, context.getBesuService(RpcEndpointRegistry.class));
  }

  /**
   * Create and register the RPC service.
   *
   * @param method the RollupGenerateCountersV0 method to be used.
   * @param rpcEndpointRegistry the registry to register the endpoint with.
   */
  private void createAndRegister(
      final ConflatedCountTracesV2 method, final RpcEndpointRegistry rpcEndpointRegistry) {
    rpcEndpointRegistry.registerRPCEndpoint(
        method.getNamespace(), method.getName(), method::execute);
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
