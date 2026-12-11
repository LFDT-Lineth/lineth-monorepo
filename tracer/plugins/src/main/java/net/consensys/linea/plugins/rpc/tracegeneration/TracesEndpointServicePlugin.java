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

package net.consensys.linea.plugins.rpc.tracegeneration;

import com.google.auto.service.AutoService;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.HashMap;
import java.util.Map;
import java.util.Optional;
import java.util.function.Function;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.AbstractLineaPrivateOptionsPlugin;
import net.consensys.linea.plugins.LineaOptionsPluginConfiguration;
import net.consensys.linea.plugins.exception.TraceOutputException;
import net.consensys.linea.plugins.rpc.RequestLimiter;
import net.consensys.linea.plugins.rpc.RequestLimiterDispatcher;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.BlockSimulationService;
import org.hyperledger.besu.plugin.services.BlockchainService;
import org.hyperledger.besu.plugin.services.RpcEndpointRegistry;
import org.hyperledger.besu.plugin.services.TraceService;
import org.hyperledger.besu.plugin.services.rpc.PluginRpcRequest;

/**
 * Registers RPC endpoints .This class provides an RPC endpoint named
 * 'generateConflatedTracesToFileV0' under the 'rollup' namespace. It uses {@link
 * GenerateConflatedTracesV2} to generate conflated file traces. This class provides an RPC endpoint
 * named 'generateConflatedTracesToFileV0' under the 'rollup' namespace.
 */
@Slf4j
@AutoService(BesuPlugin.class)
public class TracesEndpointServicePlugin extends AbstractLineaPrivateOptionsPlugin {
  private GenerateConflatedTracesV2 method;
  private GenerateVirtualBlockConflatedTracesV1 virtualBlockMethod;

  @Override
  public Map<String, LineaOptionsPluginConfiguration> getLineaPluginConfigMap() {
    final var configMap = new HashMap<>(super.getLineaPluginConfigMap());
    final TracesEndpointCliOptions tracesEndpointCliOptions = TracesEndpointCliOptions.create();
    configMap.put(TracesEndpointCliOptions.CONFIG_KEY, tracesEndpointCliOptions.asPluginConfig());
    return configMap;
  }

  /**
   * Register the RPC service. The option values are bound when registration runs, so the
   * configuration is read and checked here, before the database is opened.
   *
   * @param context the registration-phase context
   */
  @Override
  public void register(final RegistrationContext context) {
    super.register(context);

    final RpcEndpointRegistry rpcEndpointRegistry =
        context.getBesuService(RpcEndpointRegistry.class);

    final TracesEndpointConfiguration endpointConfiguration =
        (TracesEndpointConfiguration)
            getConfigurationByKey(TracesEndpointCliOptions.CONFIG_KEY).optionsConfig();

    final Optional<Path> tracesOutputPath =
        initTracesOutputPath(endpointConfiguration.tracesOutputPath());
    if (tracesOutputPath.isEmpty()) {
      throw new TraceOutputException(
          "Traces output path is null, please specify a valid path with %s CLI option or in a toml config file"
              .formatted(TracesEndpointCliOptions.CONFLATED_TRACE_GENERATION_TRACES_OUTPUT_PATH));
    }

    RequestLimiterDispatcher.setLimiterIfMissing(
        RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY,
        rpcConfiguration().concurrentRequestsLimit());
    final RequestLimiter reqLimiter =
        RequestLimiterDispatcher.getLimiter(
            RequestLimiterDispatcher.SINGLE_INSTANCE_REQUEST_LIMITER_KEY);

    method =
        new GenerateConflatedTracesV2(
            reqLimiter, endpointConfiguration, l1L2BridgeSharedConfiguration());

    registerRpcMethod(
        rpcEndpointRegistry, method.getNamespace(), method.getName(), method::execute);

    virtualBlockMethod =
        new GenerateVirtualBlockConflatedTracesV1(
            reqLimiter, endpointConfiguration, l1L2BridgeSharedConfiguration());
    registerRpcMethod(
        rpcEndpointRegistry,
        virtualBlockMethod.getNamespace(),
        virtualBlockMethod.getName(),
        virtualBlockMethod::execute);
    log.info(
        "endpoint registered: namespace={} method={}",
        virtualBlockMethod.getNamespace(),
        virtualBlockMethod.getName());
  }

  private Optional<Path> initTracesOutputPath(final String tracesOutputPathOption) {
    final Optional<Path> tracesOutputPath = Optional.of(Paths.get(tracesOutputPathOption));

    try {
      Files.createDirectories(tracesOutputPath.get());
    } catch (IOException e) {
      throw new TraceOutputException(e.getMessage());
    }

    return tracesOutputPath;
  }

  private void registerRpcMethod(
      final RpcEndpointRegistry rpcEndpointRegistry,
      final String namespace,
      final String methodName,
      final Function<PluginRpcRequest, ?> executor) {
    rpcEndpointRegistry.registerRPCEndpoint(namespace, methodName, executor);
  }

  /**
   * Provides the RPC methods with the Besu services they use, which exist only from this phase.
   *
   * @param context the start-phase context
   */
  @Override
  public void start(final StartContext context) {
    super.start(context);
    final BlockchainService blockchainService = context.getBesuService(BlockchainService.class);
    method.init(context.getBesuService(TraceService.class), blockchainService);
    virtualBlockMethod.init(
        blockchainService, context.getBesuService(BlockSimulationService.class));
  }
}
