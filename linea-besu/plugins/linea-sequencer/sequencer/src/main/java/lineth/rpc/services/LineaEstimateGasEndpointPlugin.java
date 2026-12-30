/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */

package lineth.rpc.services;

import com.google.auto.service.AutoService;
import lineth.AbstractLineaRequiredPlugin;
import lineth.rpc.methods.LineaEstimateGas;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.config.LineaL1L2BridgeSharedConfiguration;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.TransactionSimulationService;

/** Registers RPC endpoints. This class provides RPC endpoints under the 'linea' namespace. */
@AutoService(BesuPlugin.class)
@Slf4j
public class LineaEstimateGasEndpointPlugin extends AbstractLineaRequiredPlugin {

  private LineaEstimateGas lineaEstimateGasMethod;

  /**
   * Register the RPC service.
   *
   * @param context the registration-phase context
   */
  @Override
  public void doRegister(final RegistrationContext context) {
    // option values are bound when registration runs: a missing configuration is rejected here,
    // before the database is opened
    if (l1L2BridgeSharedConfiguration().equals(LineaL1L2BridgeSharedConfiguration.TEST_DEFAULT)) {
      throw new IllegalArgumentException("L1L2 bridge settings have not been defined.");
    }

    lineaEstimateGasMethod = new LineaEstimateGas(besuConfiguration);

    rpcEndpointRegistry.registerRPCEndpoint(
        lineaEstimateGasMethod.getNamespace(),
        lineaEstimateGasMethod.getName(),
        lineaEstimateGasMethod::execute);
  }

  @Override
  protected boolean usesInProcessRpc() {
    return true;
  }

  @Override
  public void doStart(final StartContext context) {
    lineaEstimateGasMethod.init(
        context.getBesuService(TransactionSimulationService.class),
        blockchainService,
        inProcessRpcService,
        lineaRpcConfiguration(),
        transactionPoolValidatorConfiguration(),
        profitabilityConfiguration(),
        l1L2BridgeSharedConfiguration(),
        tracerConfiguration(),
        worldStateService,
        transactionProfitabilityCalculator);
  }
}
