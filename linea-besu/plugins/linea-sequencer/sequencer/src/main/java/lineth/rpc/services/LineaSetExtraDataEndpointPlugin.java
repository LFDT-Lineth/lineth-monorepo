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
import lineth.extradata.LineaExtraDataHandler;
import lineth.rpc.methods.LineaSetExtraData;
import lombok.extern.slf4j.Slf4j;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;

/** Registers RPC endpoints. This class provides RPC endpoints under the 'linea' namespace. */
@AutoService(BesuPlugin.class)
@Slf4j
public class LineaSetExtraDataEndpointPlugin extends AbstractLineaRequiredPlugin {
  private LineaSetExtraData lineaSetExtraDataMethod;

  /**
   * Register the RPC service.
   *
   * @param context the registration-phase context
   */
  @Override
  public void doRegister(final RegistrationContext context) {
    lineaSetExtraDataMethod = new LineaSetExtraData();

    rpcEndpointRegistry.registerRPCEndpoint(
        lineaSetExtraDataMethod.getNamespace(),
        lineaSetExtraDataMethod.getName(),
        lineaSetExtraDataMethod::execute);
  }

  @Override
  protected boolean usesInProcessRpc() {
    return true;
  }

  @Override
  public void doStart(final StartContext context) {
    lineaSetExtraDataMethod.init(
        inProcessRpcService,
        new LineaExtraDataHandler(inProcessRpcService, profitabilityConfiguration()));
  }
}
