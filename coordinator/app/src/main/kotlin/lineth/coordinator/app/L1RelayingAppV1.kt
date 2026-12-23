package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.LongRunningService
import linea.contract.l1.LinethSmartContractClient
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
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderForDataSubmission
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderForFinalization
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderImpl
import lineth.ethereum.gaspricing.staticcap.FeeHistoryFetcherImpl
import lineth.finalization.AggregationFinalizationCoordinator
import lineth.finalization.AggregationSubmitterImpl
import lineth.persistence.AggregationsRepository
import lineth.persistence.BlobsRepository
import lineth.submission.BlobSubmissionCoordinator
import lineth.submission.L1ShnarfBasedAlreadySubmittedBlobsFilter
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Clock

/**
 * Responsibilities:
 *   - poll the database for blobs and aggregations ready for submission to L1
 *   - submit blobs
 *   - submit aggregations/finalizations
 */
open class L1RelayingAppV1(
  private val configs: CoordinatorConfig,
  // Note/Todo: l1SubmissionConfig should be the only necessary one, however requires deeper refactor
  private val l1SubmissionConfig: L1SubmissionConfig = configs.l1Submission,
  private val vertx: Vertx,
  private val l1ChainId: ULong,
  private val lastFinalizedBlock: ULong,
  private val smartContractErrors: SmartContractErrors,
  private val metricsFacade: MetricsFacade,
  // Filled by the L1FeeHistoryCaching service that L1RelayingAppOrchestrator owns, which this app does not start.
  private val l1FeeHistoriesRepository: FeeHistoriesRepositoryWithCache,
  private val blobsRepository: BlobsRepository,
  private val aggregationsRepository: AggregationsRepository,
  // Shared with L1RelayingAppV2, so the gauges keep following the submissions after the RISC-V switch.
  private val relayingMetrics: L1RelayingMetrics = L1RelayingMetrics(metricsFacade, lastFinalizedBlock),
  private val signerFactory: SignerFactory = DefaultSignerFactory,
  private val l1EthApiClient: EthApiClient = createEthApiClient(
    rpcUrl = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1Endpoint.toString(),
    log = LogManager.getLogger("clients.l1.eth.fees-fetcher"),
    vertx = vertx,
    requestRetryConfig = l1SubmissionConfig.dynamicGasPriceCap.feeHistoryFetcher.l1RequestRetries,
  ),
  private val feesFetcher: FeesFetcher = run {
    FeeHistoryFetcherImpl(
      ethApiClient = l1EthApiClient,
      config = FeeHistoryFetcherImpl.Config(
        feeHistoryBlockCount = l1SubmissionConfig.fallbackGasPrice.feeHistoryBlockCount,
        feeHistoryRewardPercentile = l1SubmissionConfig.fallbackGasPrice.feeHistoryRewardPercentile.toDouble(),
      ),
    )
  },
  private val l1MinPriorityFeeCalculator: FeesCalculator = WMAFeesCalculator(
    WMAFeesCalculator.Config(
      baseFeeCoefficient = 0.0,
      priorityFeeWmaCoefficient = 1.0,
    ),
  ),
  private val linethSmartContractClientForDataSubmission: LinethSmartContractClient = run {
    val l1Web3jClient = createWeb3jHttpClient(
      rpcUrl = l1SubmissionConfig.blob.l1Endpoint.toString(),
      log = LogManager.getLogger("clients.l1.eth.data-submission"),
    )
    createLinethContractClient(
      vertx = vertx,
      contractAddress = configs.protocol.l1.contractAddress,
      smartContractErrors = smartContractErrors,
      dataAvailabilityType = l1SubmissionConfig.dataAvailability,
      contractDeploymentBlockNumber = configs.protocol.l1.contractDeploymentBlockNumber,
      l1Web3jClient = l1Web3jClient,
      l1ChainId = l1ChainId,
      l1MinPriorityFeeCalculator = l1MinPriorityFeeCalculator,
      feesFetcher = feesFetcher,
      signerConfig = l1SubmissionConfig.blob.signer,
      gasConfig = l1SubmissionConfig.blob.gas,
      signerFactory = signerFactory,
      useEthEstimateGas = false,
    )
  },
  private val linethSmartContractClientForFinalization: LinethSmartContractClient = run {
    val l1Web3jClient = createWeb3jHttpClient(
      rpcUrl = l1SubmissionConfig.aggregation.l1Endpoint.toString(),
      log = LogManager.getLogger("clients.l1.eth.finalization"),
    )
    createLinethContractClient(
      vertx = vertx,
      contractAddress = configs.protocol.l1.contractAddress,
      smartContractErrors = smartContractErrors,
      dataAvailabilityType = l1SubmissionConfig.dataAvailability,
      contractDeploymentBlockNumber = configs.protocol.l1.contractDeploymentBlockNumber,
      l1Web3jClient = l1Web3jClient,
      l1ChainId = l1ChainId,
      l1MinPriorityFeeCalculator = l1MinPriorityFeeCalculator,
      feesFetcher = feesFetcher,
      signerConfig = l1SubmissionConfig.aggregation.signer,
      gasConfig = l1SubmissionConfig.aggregation.gas,
      signerFactory = signerFactory,
      useEthEstimateGas = true,
    )
  },
  private val log: Logger = LogManager.getLogger(L1RelayingAppV1::class.java),
) : LongRunningService {
  init {
    if (l1SubmissionConfig.blob.isDisabled()) {
      log.warn("L1 submission disabled for blobs")
    }
    if (l1SubmissionConfig.aggregation.isDisabled()) {
      log.warn("L1 submission disabled for aggregations")
    }
  }

  open fun init() {
    relayingMetrics.registerGauges()
  }

  private val alreadySubmittedBlobsFilter =
    L1ShnarfBasedAlreadySubmittedBlobsFilter(
      linethSmartContractClientReadOnly = linethSmartContractClientForDataSubmission,
      acceptedBlobEndBlockNumberConsumer = { relayingMetrics.highestAcceptedBlobTracker(it) },
    )

  private val gasPriceCapProvider =
    if (l1SubmissionConfig.isEnabled() && l1SubmissionConfig.dynamicGasPriceCap.isEnabled()) {
      val feeHistoryPercentileWindowInBlocks =
        l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.baseFeePerGasPercentileWindow
          .div(configs.protocol.l1.blockTime).toUInt()

      val feeHistoryPercentileWindowLeewayInBlocks =
        l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.baseFeePerGasPercentileWindowLeeway
          .div(configs.protocol.l1.blockTime).toUInt()

      val l2EthApiClient: EthApiClient =
        createEthApiClient(
          rpcUrl = configs.l1FinalizationMonitor.l2Endpoint.toString(),
          log = LogManager.getLogger("clients.l2.eth.gascap-provider"),
          vertx = vertx,
          requestRetryConfig = configs.l1FinalizationMonitor.l2RequestRetries,
        )

      GasPriceCapProviderImpl(
        config = GasPriceCapProviderImpl.Config(
          enabled = l1SubmissionConfig.dynamicGasPriceCap.isEnabled(),
          gasFeePercentile =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.baseFeePerGasPercentile.toDouble(),
          gasFeePercentileWindowInBlocks = feeHistoryPercentileWindowInBlocks,
          gasFeePercentileWindowLeewayInBlocks = feeHistoryPercentileWindowLeewayInBlocks,
          timeOfDayMultipliers =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.timeOfTheDayMultipliers,
          adjustmentConstant =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.adjustmentConstant,
          blobAdjustmentConstant =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.blobAdjustmentConstant,
          finalizationTargetMaxDelay =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.finalizationTargetMaxDelay,
          gasPriceCapsCoefficient =
          l1SubmissionConfig.dynamicGasPriceCap.gasPriceCapCalculation.gasPriceCapsCheckCoefficient,
        ),
        l2EthApiBlockClient = l2EthApiClient,
        feeHistoriesRepository = l1FeeHistoriesRepository,
        gasPriceCapCalculator = GasPriceCapCalculatorImpl(),
      )
    } else {
      null
    }

  open val gasPriceCapProviderForDataSubmission =
    gasPriceCapProvider?.let { provider ->
      GasPriceCapProviderForDataSubmission(
        config = GasPriceCapProviderForDataSubmission.Config(
          maxPriorityFeePerGasCap = l1SubmissionConfig.blob.gas.maxPriorityFeePerGasCap,
          maxFeePerGasCap = l1SubmissionConfig.blob.gas.maxFeePerGasCap,
          maxFeePerBlobGasCap = l1SubmissionConfig.blob.gas.maxFeePerBlobGasCap,
        ),
        gasPriceCapProvider = provider,
        metricsFacade = metricsFacade,
        gauges = relayingMetrics.blobSubmissionGasPriceCapsGauges,
      )
    }

  open val gasPriceCapProviderForFinalization =
    gasPriceCapProvider?.let { provider ->
      GasPriceCapProviderForFinalization(
        config = GasPriceCapProviderForFinalization.Config(
          maxPriorityFeePerGasCap = l1SubmissionConfig.aggregation.gas.maxPriorityFeePerGasCap,
          maxFeePerGasCap = l1SubmissionConfig.aggregation.gas.maxFeePerGasCap,
        ),
        gasPriceCapProvider = provider,
        metricsFacade = metricsFacade,
        gauges = relayingMetrics.finalizationGasPriceCapsGauges,
      )
    }

  open val blobSubmissionCoordinator = run {
    if (l1SubmissionConfig.isDisabled() || l1SubmissionConfig.blob.isDisabled()) {
      DisabledLongRunningService
    } else {
      BlobSubmissionCoordinator.create(
        config = BlobSubmissionCoordinator.Config(
          pollingInterval = l1SubmissionConfig.blob.submissionTickInterval,
          proofSubmissionDelay = l1SubmissionConfig.blob.submissionDelay,
          maxBlobsToSubmitPerTick =
          l1SubmissionConfig.blob.maxSubmissionTransactionsPerTick *
            l1SubmissionConfig.blob.targetBlobsPerTransaction,
          targetBlobsToSubmitPerTx = l1SubmissionConfig.blob.targetBlobsPerTransaction,
        ),
        blobsRepository = blobsRepository,
        aggregationsRepository = aggregationsRepository,
        linethSmartContractClient = linethSmartContractClientForDataSubmission,
        gasPriceCapProvider = gasPriceCapProviderForDataSubmission,
        alreadySubmittedBlobsFilter = alreadySubmittedBlobsFilter,
        blobSubmittedEventDispatcher = relayingMetrics.blobSubmittedEventDispatcher(),
        vertx = vertx,
        clock = Clock.System,
      )
    }
  }

  open val aggregationFinalizationCoordinator = run {
    if (l1SubmissionConfig.isDisabled() || l1SubmissionConfig.aggregation.isDisabled()) {
      DisabledLongRunningService
    } else {
      AggregationFinalizationCoordinator.create(
        config = AggregationFinalizationCoordinator.Config(
          pollingInterval = l1SubmissionConfig.aggregation.submissionTickInterval,
          proofSubmissionDelay = l1SubmissionConfig.aggregation.submissionDelay,
        ),
        aggregationsRepository = aggregationsRepository,
        blobsRepository = blobsRepository,
        linethSmartContractClient = linethSmartContractClientForFinalization,
        alreadySubmittedBlobFilter = alreadySubmittedBlobsFilter,
        aggregationSubmitter = AggregationSubmitterImpl(
          linethSmartContractClient = linethSmartContractClientForFinalization,
          gasPriceCapProvider = gasPriceCapProviderForFinalization,
          aggregationSubmittedEventConsumer = relayingMetrics.finalizationSubmittedEventDispatcher(),
        ),
        vertx = vertx,
        clock = Clock.System,
      )
    }
  }

  override fun start(): CompletableFuture<Unit> {
    init()
    return SafeFuture.completedFuture(Unit)
      .thenCompose { blobSubmissionCoordinator.start() }
      .thenCompose { aggregationFinalizationCoordinator.start() }
      .thenPeek {
        log.info("L1RelayingApp started")
      }
  }

  override fun stop(): CompletableFuture<Unit> {
    return SafeFuture.allOf(
      blobSubmissionCoordinator.stop(),
      aggregationFinalizationCoordinator.stop(),
    )
      .thenApply { log.info("L1RelayingApp Stopped") }
  }
}
