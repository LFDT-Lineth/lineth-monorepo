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
import java.util.ArrayList;
import java.util.List;
import java.util.Optional;
import lineth.AbstractLineaRequiredPlugin;
import lineth.rpc.methods.LineaCancelBundle;
import lineth.rpc.methods.LineaSendBundle;
import lineth.sequencer.txpoolvalidation.validators.CalldataValidator;
import lineth.sequencer.txpoolvalidation.validators.DeniedAddressValidator;
import lineth.sequencer.txpoolvalidation.validators.GasLimitValidator;
import lineth.sequencer.txpoolvalidation.validators.PrecompileAddressValidator;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.txvalidator.PluginTransactionPoolValidator;

@AutoService(BesuPlugin.class)
public class LineaBundleEndpointsPlugin extends AbstractLineaRequiredPlugin {
  private LineaSendBundle lineaSendBundleMethod;
  private LineaCancelBundle lineaCancelBundleMethod;

  /**
   * Register the bundle RPC service.
   *
   * @param context the registration-phase context
   */
  @Override
  public void doRegister(final RegistrationContext context) {
    lineaSendBundleMethod = new LineaSendBundle();

    rpcEndpointRegistry.registerRPCEndpoint(
        lineaSendBundleMethod.getNamespace(),
        lineaSendBundleMethod.getName(),
        lineaSendBundleMethod::execute);

    lineaCancelBundleMethod = new LineaCancelBundle();

    rpcEndpointRegistry.registerRPCEndpoint(
        lineaCancelBundleMethod.getNamespace(),
        lineaCancelBundleMethod.getName(),
        lineaCancelBundleMethod::execute);
  }

  public PluginTransactionPoolValidator createTransactionValidator() {
    final List<PluginTransactionPoolValidator> validators = new ArrayList<>();
    validators.add(new DeniedAddressValidator(sharedBundleDeniedAddresses));
    validators.add(new PrecompileAddressValidator());
    validators.add(new GasLimitValidator(transactionPoolValidatorConfiguration().maxTxGasLimit()));

    final Integer maxTxCalldataSize = transactionPoolValidatorConfiguration().maxTxCalldataSize();
    if (maxTxCalldataSize != null) {
      validators.add(new CalldataValidator(maxTxCalldataSize));
    }

    return (transaction, isLocal, hasPriority) ->
        validators.stream()
            .map(v -> v.validateTransaction(transaction, isLocal, hasPriority))
            .filter(Optional::isPresent)
            .findFirst()
            .map(Optional::get);
  }

  /**
   * Starts this plugin and in case the extra data pricing is enabled, as first thing it tries to
   * extract extra data pricing configuration from the chain head, then it starts listening for new
   * imported block, in order to update the extra data pricing on every incoming block.
   */
  @Override
  public void doStart(final StartContext context) {
    // set the pool
    lineaSendBundleMethod.init(blockchainService, bundlePoolService, createTransactionValidator());
    lineaCancelBundleMethod.init(bundlePoolService);
  }

  @Override
  public void stop() {
    bundlePoolService.saveToDisk();
    super.stop();
  }
}
