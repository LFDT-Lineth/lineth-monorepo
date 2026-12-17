package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.LongRunningService
import linea.contract.l1.LineaSmartContractClient
import linea.contract.l1.LinethFinalizationSmartContractClient
import linea.contract.l1.LinethRollupSmartContractClientReadOnlyFinalizedStateProvider
import linea.ethapi.EthApiClient
import linea.web3j.SmartContractErrors
import linea.web3j.createWeb3jHttpClient
import linea.web3j.ethapi.createEthApiClient
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.L1SubmissionConfig
import lineth.coordinator.config.v2.isDisabled
import lineth.coordinator.config.v2.isEnabled
import lineth.ethereum.gaspricing.FeesCalculator
import lineth.ethereum.gaspricing.FeesFetcher
import lineth.ethereum.gaspricing.WMAFeesCalculator
import lineth.ethereum.gaspricing.dynamiccap.FeeHistoriesRepositoryWithCache
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapCalculatorImpl
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderImplV2
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderWithHardCaps
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderWithHardCapsV2
import lineth.ethereum.gaspricing.staticcap.FeeHistoryFetcherImpl
import lineth.finalization.AggregationFinalizationCoordinatorV2
import lineth.gaspricing.GasPriceCapProviderV2
import lineth.persistence.AggregationsRepositoryV2
import lineth.persistence.RiscvRollupsDao
import lineth.submission.BlobSubmissionCoordinatorV2
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Clock

/**
 * The RISC-V counterpart of [L1RelayingAppV1], which [L1RelayingAppOrchestrator] runs after the RISC-V cutover:
 *   - submits the blobs of the RISC-V rollups in [riscvRollupsDao], with [BlobSubmissionCoordinatorV2];
 *   - finalizes the RISC-V aggregations in [aggregationsRepository], with [AggregationFinalizationCoordinatorV2].
 *
 * Its gas price caps are for the timestamps of the rollups and aggregations, which their records hold, so it needs no
 * L2 client to look them up. They are computed from the fee histories that the orchestrator's [L1FeeHistoryCaching]
 * caches in [l1FeeHistoriesRepository]. It updates the [relayingMetrics] that [L1RelayingAppV1] updated before the switch.
 */
class L1RelayingAppV2(
  private val configs: CoordinatorConfig,
  private val l1SubmissionConfig: L1SubmissionConfig = configs.l1Submission,
  private val vertx: Vertx,
  private val l1ChainId: ULong,
  private val smartContractErrors: SmartContractErrors,
  private val metricsFacade: MetricsFacade,
  private val relayingMetrics: L1RelayingMetrics,
  // Filled by the L1FeeHistoryCaching service that L1RelayingAppOrchestrator owns, which this app does not start.
  private val l1FeeHistoriesRepository: FeeHistoriesRepositoryWithCache,
  private val riscvRollupsDao: RiscvRollupsDao,
  private val aggregationsRepository: AggregationsRepositoryV2,
  /** The `_proofType` of `finalizeBlocks`: the index of the L1 verifier of the RISC-V aggregation proofs. */
  private val aggregationProofType: UInt = DEFAULT_AGGREGATION_PROOF_TYPE,
  private val signerFactory: SignerFactory = DefaultSignerFactory,
  private val clock: Clock = Clock.System,
  private val l1EthApiClient: EthApiClient = createEthApiClient(
    rpcUrl = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1Endpoint.toString(),
    log = LogManager.getLogger("clients.l1.eth.fees-fetcher"),
    vertx = vertx,
    requestRetryConfig = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1RequestRetries,
  ),
  private val feesFetcher: FeesFetcher = FeeHistoryFetcherImpl(
    ethApiClient = l1EthApiClient,
    config = FeeHistoryFetcherImpl.Config(
      feeHistoryBlockCount = l1SubmissionConfig.fallbackGasPrice.feeHistoryBlockCount,
      feeHistoryRewardPercentile = l1SubmissionConfig.fallbackGasPrice.feeHistoryRewardPercentile.toDouble(),
    ),
  ),
  private val l1MinPriorityFeeCalculator: FeesCalculator = WMAFeesCalculator(
    WMAFeesCalculator.Config(
      baseFeeCoefficient = 0.0,
      priorityFeeWmaCoefficient = 1.0,
    ),
  ),
  private val lineaSmartContractClientForDataSubmission: LineaSmartContractClient = createLineaContractClient(
    l1ChainId = l1ChainId,
    contractAddress = configs.protocol.l1.contractAddress,
    smartContractErrors = smartContractErrors,
    vertx = vertx,
    l1Web3jClient = createWeb3jHttpClient(
      rpcUrl = l1SubmissionConfig.blob.l1Endpoint.toString(),
      log = LogManager.getLogger("clients.l1.eth.data-submission"),
    ),
    feesFetcher = feesFetcher,
    signerConfig = l1SubmissionConfig.blob.signer,
    gasConfig = l1SubmissionConfig.blob.gas,
    l1MinPriorityFeeCalculator = l1MinPriorityFeeCalculator,
    dataAvailabilityType = l1SubmissionConfig.dataAvailability,
    contractDeploymentBlockNumber = configs.protocol.l1.contractDeploymentBlockNumber,
    signerFactory = signerFactory,
    useEthEstimateGas = false,
  ),
  private val lineaSmartContractClientForFinalization: LineaSmartContractClient = createLineaContractClient(
    l1ChainId = l1ChainId,
    contractAddress = configs.protocol.l1.contractAddress,
    smartContractErrors = smartContractErrors,
    vertx = vertx,
    l1Web3jClient = createWeb3jHttpClient(
      rpcUrl = l1SubmissionConfig.aggregation.l1Endpoint.toString(),
      log = LogManager.getLogger("clients.l1.eth.finalization"),
    ),
    feesFetcher = feesFetcher,
    signerConfig = l1SubmissionConfig.aggregation.signer,
    gasConfig = l1SubmissionConfig.aggregation.gas,
    l1MinPriorityFeeCalculator = l1MinPriorityFeeCalculator,
    dataAvailabilityType = l1SubmissionConfig.dataAvailability,
    contractDeploymentBlockNumber = configs.protocol.l1.contractDeploymentBlockNumber,
    signerFactory = signerFactory,
    useEthEstimateGas = true,
  ),
  private val log: Logger = LogManager.getLogger(L1RelayingAppV2::class.java),
) : LongRunningService {
  companion object {
    /** The verifier that the L1 contract registers at its initialization. */
    const val DEFAULT_AGGREGATION_PROOF_TYPE: UInt = 0u
  }

  init {
    if (l1SubmissionConfig.blob.isDisabled()) {
      log.warn("L1 submission disabled for RISC-V blobs")
    }
    if (l1SubmissionConfig.aggregation.isDisabled()) {
      log.warn("L1 submission disabled for RISC-V aggregations")
    }
  }

  private val dynamicGasPriceCapEnabled =
    l1SubmissionConfig.isEnabled() && l1SubmissionConfig.dynamicGasPriceCap.isEnabled()

  private fun inL1Blocks(duration: kotlin.time.Duration): UInt = duration.div(configs.protocol.l1.blockTime).toUInt()

  private val gasPriceCapProvider: GasPriceCapProviderV2? =
    if (dynamicGasPriceCapEnabled) {
      val calculation = l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation
      GasPriceCapProviderImplV2(
        config = GasPriceCapProviderImplV2.Config(
          enabled = true,
          gasFeePercentile = calculation.baseFeePerGasPercentile.toDouble(),
          gasFeePercentileWindowInBlocks = inL1Blocks(calculation.baseFeePerGasPercentileWindow),
          gasFeePercentileWindowLeewayInBlocks = inL1Blocks(calculation.baseFeePerGasPercentileWindowLeeway),
          timeOfDayMultipliers = calculation.timeOfTheDayMultipliers,
          adjustmentConstant = calculation.adjustmentConstant,
          blobAdjustmentConstant = calculation.blobAdjustmentConstant,
          finalizationTargetMaxDelay = calculation.finalizationTargetMaxDelay,
          gasPriceCapsCoefficient = calculation.gasPriceCapsCheckCoefficient,
        ),
        feeHistoriesRepository = l1FeeHistoriesRepository,
        gasPriceCapCalculator = GasPriceCapCalculatorImpl(),
        clock = clock,
      )
    } else {
      null
    }

  // Same hard caps as L1RelayingAppV1's GasPriceCapProviderForDataSubmission/ForFinalization, and the same gauges,
  // shared through relayingMetrics, so the gauges follow V2's caps after the switch.
  private val gasPriceCapProviderForDataSubmission: GasPriceCapProviderV2? =
    gasPriceCapProvider?.let { provider ->
      GasPriceCapProviderWithHardCapsV2(
        config = GasPriceCapProviderWithHardCaps.Config(
          maxPriorityFeePerGasCap = l1SubmissionConfig.blob.gas.maxPriorityFeePerGasCap,
          maxFeePerGasCap = l1SubmissionConfig.blob.gas.maxFeePerGasCap,
          maxFeePerBlobGasCap = l1SubmissionConfig.blob.gas.maxFeePerBlobGasCap,
          metricsPrefix = "l1.blobsubmission",
        ),
        delegate = provider,
        metricsFacade = metricsFacade,
        gauges = relayingMetrics.blobSubmissionGasPriceCapsGauges,
      )
    }

  private val gasPriceCapProviderForFinalization: GasPriceCapProviderV2? =
    gasPriceCapProvider?.let { provider ->
      GasPriceCapProviderWithHardCapsV2(
        config = GasPriceCapProviderWithHardCaps.Config(
          maxPriorityFeePerGasCap = l1SubmissionConfig.aggregation.gas.maxPriorityFeePerGasCap,
          maxFeePerGasCap = l1SubmissionConfig.aggregation.gas.maxFeePerGasCap,
          maxFeePerBlobGasCap = null,
          metricsPrefix = "l1.finalization",
        ),
        delegate = provider,
        metricsFacade = metricsFacade,
        gauges = relayingMetrics.finalizationGasPriceCapsGauges,
      )
    }

  private val blobSubmissionCoordinator: LongRunningService =
    if (l1SubmissionConfig.isDisabled() || l1SubmissionConfig.blob.isDisabled()) {
      DisabledLongRunningService
    } else {
      BlobSubmissionCoordinatorV2.create(
        config = BlobSubmissionCoordinatorV2.Config(
          pollingInterval = l1SubmissionConfig.blob.submissionTickInterval,
          proofSubmissionDelay = l1SubmissionConfig.blob.submissionDelay,
          maxBlobsToSubmitPerTick =
          l1SubmissionConfig.blob.maxSubmissionTransactionsPerTick *
            l1SubmissionConfig.blob.targetBlobsPerTransaction,
          targetBlobsToSubmitPerTx = l1SubmissionConfig.blob.targetBlobsPerTransaction,
        ),
        riscvRollupsDao = riscvRollupsDao,
        aggregationsRepository = aggregationsRepository,
        lineaSmartContractClient = lineaSmartContractClientForDataSubmission,
        gasPriceCapProvider = gasPriceCapProviderForDataSubmission,
        blobSubmittedEventDispatcher = relayingMetrics.blobSubmittedEventDispatcher(),
        vertx = vertx,
        clock = clock,
      )
    }

  private val aggregationFinalizationCoordinator: LongRunningService =
    if (l1SubmissionConfig.isDisabled() || l1SubmissionConfig.aggregation.isDisabled()) {
      DisabledLongRunningService
    } else {
      val finalizationClient = lineaSmartContractClientForFinalization
      check(
        finalizationClient is LinethFinalizationSmartContractClient &&
          finalizationClient is LinethRollupSmartContractClientReadOnlyFinalizedStateProvider,
      ) {
        "RISC-V finalization is not supported with data availability=${l1SubmissionConfig.dataAvailability}: " +
          "its L1 contract client ${finalizationClient::class.java.simpleName} " +
          "does not provide the last finalized state"
      }
      AggregationFinalizationCoordinatorV2.create(
        config = AggregationFinalizationCoordinatorV2.Config(
          pollingInterval = l1SubmissionConfig.aggregation.submissionTickInterval,
          proofSubmissionDelay = l1SubmissionConfig.aggregation.submissionDelay,
          proofType = aggregationProofType,
        ),
        aggregationsRepository = aggregationsRepository,
        lineaSmartContractClient = finalizationClient,
        finalizedStateProvider = finalizationClient,
        gasPriceCapProvider = gasPriceCapProviderForFinalization,
        aggregationSubmittedEventConsumer = relayingMetrics.finalizationSubmittedEventDispatcher(),
        vertx = vertx,
        clock = clock,
      )
    }

  override fun start(): CompletableFuture<Unit> {
    relayingMetrics.registerGauges()
    return SafeFuture.completedFuture(Unit)
      .thenCompose { blobSubmissionCoordinator.start() }
      .thenCompose { aggregationFinalizationCoordinator.start() }
      .thenPeek { log.info("L1RelayingAppV2 started") }
  }

  override fun stop(): CompletableFuture<Unit> {
    return SafeFuture.allOf(
      blobSubmissionCoordinator.stop(),
      aggregationFinalizationCoordinator.stop(),
    )
      .thenApply { log.info("L1RelayingAppV2 stopped") }
  }
}
