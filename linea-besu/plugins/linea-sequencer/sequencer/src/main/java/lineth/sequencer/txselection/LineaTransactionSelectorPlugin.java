/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */

package lineth.sequencer.txselection;

import static lineth.metrics.LineaMetricCategory.SEQUENCER_FORCED_TX;
import static lineth.metrics.LineaMetricCategory.SEQUENCER_LIVENESS;
import static lineth.metrics.LineaMetricCategory.SEQUENCER_PROFITABILITY;

import com.google.auto.service.AutoService;
import java.math.BigInteger;
import java.util.Optional;
import linea.blob.BlobCompressorSelectorByTimestamp;
import lineth.AbstractLineaRequiredPlugin;
import lineth.config.LineaRejectedTxReportingConfiguration;
import lineth.config.LineaTransactionSelectorConfiguration;
import lineth.jsonrpc.JsonRpcManager;
import lineth.metrics.HistogramMetrics;
import lineth.sequencer.liveness.LineaLivenessService;
import lineth.sequencer.liveness.LineaLivenessTxBuilder;
import lineth.sequencer.liveness.LivenessService;
import lineth.sequencer.liveness.LivenessSignerResolver;
import lineth.sequencer.txselection.selectors.ProfitableTransactionSelector;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.config.LineaL1L2BridgeSharedConfiguration;
import org.hyperledger.besu.plugin.BesuPlugin;
import org.hyperledger.besu.plugin.RegistrationContext;
import org.hyperledger.besu.plugin.StartContext;
import org.hyperledger.besu.plugin.services.TransactionSelectionService;

/**
 * This class extends the default transaction selection rules used by Besu. It leverages the
 * TransactionSelectionService to manage and customize the process of transaction selection. This
 * includes setting limits such as 'TraceLineLimit', 'maxBlockGas', and 'maxCallData'.
 */
@Slf4j
@AutoService(BesuPlugin.class)
public class LineaTransactionSelectorPlugin extends AbstractLineaRequiredPlugin {
  private final ForwardingTransactionSelectorFactory selectorFactory =
      new ForwardingTransactionSelectorFactory(
          LineaTransactionSelectorFactory.class.getSimpleName());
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
        .getBesuService(TransactionSelectionService.class)
        .registerPluginTransactionSelectorFactory(selectorFactory);

    metricCategoryRegistry.addMetricCategory(SEQUENCER_PROFITABILITY);
    metricCategoryRegistry.addMetricCategory(SEQUENCER_LIVENESS);
    metricCategoryRegistry.addMetricCategory(SEQUENCER_FORCED_TX);
  }

  @Override
  protected boolean usesInProcessRpc() {
    return livenessServiceConfiguration().enabled();
  }

  @Override
  public void doStart(final StartContext context) {
    final LineaTransactionSelectorConfiguration txSelectorConfiguration =
        transactionSelectorConfiguration();

    final LineaRejectedTxReportingConfiguration lineaRejectedTxReportingConfiguration =
        rejectedTxReportingConfiguration();
    rejectedTxJsonRpcManager =
        Optional.ofNullable(lineaRejectedTxReportingConfiguration.rejectedTxEndpoint())
            .map(
                endpoint ->
                    new JsonRpcManager(
                            "linea-tx-selector-plugin",
                            besuConfiguration.getDataPath(),
                            lineaRejectedTxReportingConfiguration)
                        .start());

    final Optional<HistogramMetrics> maybeProfitabilityMetrics =
        metricCategoryRegistry.isMetricCategoryEnabled(SEQUENCER_PROFITABILITY)
            ? Optional.of(
                new HistogramMetrics(
                    metricsSystem,
                    SEQUENCER_PROFITABILITY,
                    "ratio",
                    "sequencer profitability ratio",
                    profitabilityConfiguration().profitabilityMetricsBuckets(),
                    ProfitableTransactionSelector.Phase.class))
            : Optional.empty();

    final BigInteger chainId =
        blockchainService
            .getChainId()
            .orElseThrow(
                () -> new RuntimeException("Failed to get chain Id from the BlockchainService."));
    final Optional<LivenessService> livenessService =
        livenessServiceConfiguration().enabled()
            ? Optional.of(
                new LineaLivenessService(
                    livenessServiceConfiguration(),
                    inProcessRpcService,
                    new LineaLivenessTxBuilder(
                        livenessServiceConfiguration(),
                        blockchainService,
                        chainId,
                        new LivenessSignerResolver(context)
                            .resolve(livenessServiceConfiguration())),
                    metricCategoryRegistry,
                    metricsSystem))
            : Optional.empty();

    // blobCompressor is initialised in AbstractLineaSharedPrivateOptionsPlugin with the effective
    // limit. Only pass it to the factory when a blob size limit is explicitly configured so that
    // CompressionAwareTransactionSelector is only active when intentionally enabled.
    final BlobCompressorSelectorByTimestamp blobCompressorSelector =
        txSelectorConfiguration.blobSizeLimit() != null ? blobCompressorSelectorByTimestamp : null;

    selectorFactory.setTarget(
        new LineaTransactionSelectorFactory(
            blockchainService,
            txSelectorConfiguration,
            l1L2BridgeSharedConfiguration(),
            profitabilityConfiguration(),
            tracerConfiguration(),
            livenessService,
            rejectedTxJsonRpcManager,
            maybeProfitabilityMetrics,
            bundlePoolService,
            forcedTransactionPoolService,
            getInvalidTransactionByLineCountCache(),
            sharedDeniedEvents,
            sharedDeniedBundleEvents,
            sharedDeniedAddresses,
            transactionProfitabilityCalculator,
            transactionCompressor,
            blobCompressorSelector));
  }

  @Override
  public void stop() {
    super.stop();
    rejectedTxJsonRpcManager.ifPresent(JsonRpcManager::shutdown);
  }
}
