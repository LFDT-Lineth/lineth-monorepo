/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */

package lineth.sequencer.txpoolvalidation;

import static lineth.metrics.LineaMetricCategory.TX_POOL_PROFITABILITY;

import com.google.auto.service.AutoService;
import java.util.Optional;
import lineth.AbstractLineaRequiredPlugin;
import lineth.config.LineaRejectedTxReportingConfiguration;
import lineth.jsonrpc.JsonRpcManager;
import lineth.sequencer.txpoolvalidation.metrics.TransactionPoolProfitabilityMetrics;
import lineth.sequencer.txvalidation.LineaBlockTransactionValidatorPlugin;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.config.LineaL1L2BridgeSharedConfiguration;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.RunningContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.BesuEvents;
import org.hyperledger.besu.plugin.services.TransactionPoolValidatorService;
import org.hyperledger.besu.plugin.services.TransactionSimulationService;
import org.hyperledger.besu.plugin.services.transactionpool.TransactionPoolService;

/**
 * This class extends the default transaction validation rules for adding transactions to the
 * transaction pool. It leverages the PluginTransactionValidatorService to manage and customize the
 * process of transaction validation. This includes, for example, setting a deny list of addresses
 * that are not allowed to add transactions to the pool.
 */
@Slf4j
@AutoService(BesuPlugin.class)
@SuppressWarnings("deprecation")
public class LineaTransactionPoolValidatorPlugin extends AbstractLineaRequiredPlugin {

  private final ForwardingTransactionPoolValidatorFactory validatorFactory =
      new ForwardingTransactionPoolValidatorFactory(
          LineaTransactionPoolValidatorFactory.class.getSimpleName());
  private Optional<JsonRpcManager> rejectedTxJsonRpcManager = Optional.empty();

  @Override
  public void doRegister(final RegistrationContext context) {
    // option values are bound when registration runs: a missing configuration is rejected here,
    // before the database is opened
    if (l1L2BridgeSharedConfiguration().equals(LineaL1L2BridgeSharedConfiguration.TEST_DEFAULT)) {
      throw new IllegalArgumentException("L1L2 bridge settings have not been defined.");
    }

    // Besu accepts the factory only during registration, while the real factory is built from
    // start-phase services: the forwarder is registered here and given its target in doStart()
    context
        .getBesuService(TransactionPoolValidatorService.class)
        .registerPluginTransactionValidatorFactory(validatorFactory);

    metricCategoryRegistry.addMetricCategory(TX_POOL_PROFITABILITY);
  }

  @Override
  public void doStart(final StartContext context) {
    try {
      // start the optional json rpc manager for rejected tx reporting
      final LineaRejectedTxReportingConfiguration lineaRejectedTxReportingConfiguration =
          rejectedTxReportingConfiguration();
      rejectedTxJsonRpcManager =
          Optional.ofNullable(lineaRejectedTxReportingConfiguration.rejectedTxEndpoint())
              .map(
                  endpoint ->
                      new JsonRpcManager(
                              "linea-tx-pool-validator-plugin",
                              besuConfiguration.getDataPath(),
                              lineaRejectedTxReportingConfiguration)
                          .start());

      validatorFactory.setTarget(
          new LineaTransactionPoolValidatorFactory(
              besuConfiguration,
              blockchainService,
              worldStateService,
              context.getBesuService(TransactionSimulationService.class),
              transactionPoolValidatorConfiguration(),
              transactionValidatorConfiguration(),
              profitabilityConfiguration(),
              tracerConfiguration(),
              l1L2BridgeSharedConfiguration(),
              rejectedTxJsonRpcManager,
              getInvalidTransactionByLineCountCache(),
              transactionProfitabilityCalculator,
              sharedDeniedAddresses,
              LineaBlockTransactionValidatorPlugin.registered.get()));
    } catch (Exception e) {
      throw new RuntimeException(e);
    }
  }

  /**
   * Wires the pool profitability metrics. {@link TransactionPoolService} is a running-phase
   * service, so this runs once the main loop is up; the first update comes with the next block.
   *
   * @param context the running-phase context
   */
  @Override
  public void afterMainLoop(final RunningContext context) {
    if (metricCategoryRegistry.isMetricCategoryEnabled(TX_POOL_PROFITABILITY)) {
      final var besuEventsService = context.getBesuService(BesuEvents.class);
      final var transactionPoolService = context.getBesuService(TransactionPoolService.class);

      final var transactionPoolProfitabilityMetrics =
          new TransactionPoolProfitabilityMetrics(
              besuConfiguration,
              metricsSystem,
              profitabilityConfiguration(),
              transactionPoolService,
              blockchainService,
              transactionProfitabilityCalculator);

      besuEventsService.addBlockAddedListener(
          addedBlockContext -> {
            try {
              // on new block let's calculate profitability for every txs in the pool
              transactionPoolProfitabilityMetrics.update();
            } catch (final Exception e) {
              log.warn(
                  "Error calculating transaction profitability for block {}({})",
                  addedBlockContext.getBlockHeader().getNumber(),
                  addedBlockContext.getBlockHeader().getBlockHash(),
                  e);
            }
          });
    }
  }

  @Override
  public void stop() {
    super.stop();
    rejectedTxJsonRpcManager.ifPresent(JsonRpcManager::shutdown);
  }
}
