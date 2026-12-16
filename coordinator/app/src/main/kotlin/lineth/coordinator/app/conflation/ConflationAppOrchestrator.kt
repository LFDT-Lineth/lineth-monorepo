package lineth.coordinator.app.conflation

import io.vertx.core.Vertx
import linea.DisabledService
import linea.LongRunningService
import linea.clients.StateManagerV1JsonRpcClient
import linea.contract.l1.LineaSmartContractClientReadOnly
import linea.contract.l1.Web3JLinethRollupSmartContractClientReadOnly
import linea.da.RollupResumePoint
import linea.da.RollupResumePointProvider
import linea.domain.BlockParameter
import linea.ethapi.EthApiClient
import linea.ethapi.EthLogsSearcherImpl
import linea.ftx.ForcedTransactionsApp
import linea.timer.TimerSchedule
import linea.timer.VertxPeriodicPollingService
import linea.web3j.createWeb3jHttpClient
import linea.web3j.ethapi.createEthApiClient
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.coordination.riscv.aggregation.RollupAggregationResumePoint
import lineth.coordination.riscv.rollup.CutoverRollupResumePointProvider
import lineth.coordination.riscv.rollup.RiscvFinalizedRollupResumePointProvider
import lineth.coordinator.blockcreation.BatchesRepoBasedLastProvenBlockNumberProvider
import lineth.coordinator.blockcreation.ConflationTargetCheckpointPauseController
import lineth.coordinator.blockcreation.TargetCheckpointPauseController
import lineth.coordinator.clients.ForcedTransactionsJsonRpcClient
import lineth.coordinator.clients.prover.ProverClientFactoryBuilder
import lineth.coordinator.config.toJsonRpcRetry
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.metrics.LineaMetricsCategory
import lineth.persistence.AggregationsRepository
import lineth.persistence.AggregationsRepositoryV2
import lineth.persistence.BatchesRepository
import lineth.persistence.BlobsRepository
import lineth.persistence.ForcedTransactionsDao
import lineth.persistence.RiscvRollupsDao
import net.consensys.linea.jsonrpc.client.VertxHttpJsonRpcClientFactory
import net.consensys.linea.metrics.GaugeCombiningMetricsFacade
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Clock
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

/**
 * Owns the lifecycle of ConflationAppV1, ConflationAppV2, and ForcedTransactionsApp.
 * Decides which conflation apps to instantiate based on configuration, resolves where they resume,
 * cleans up the DB and prover requests past those points on startup, and coordinates their
 * start/stop sequencing.
 */
class ConflationAppOrchestrator(
  private val vertx: Vertx,
  private val clock: Clock,
  private val batchesRepository: BatchesRepository,
  private val blobsRepository: BlobsRepository,
  private val riscvRollupsDao: RiscvRollupsDao?,
  private val aggregationsRepository: AggregationsRepository,
  /** Persists RISC-V aggregations; the same table as [aggregationsRepository], with the RISC-V proof format. */
  private val riscvAggregationsRepository: AggregationsRepositoryV2,
  private val forcedTransactionsDao: ForcedTransactionsDao,
  private val lastFinalizedBlock: ULong,
  private val l1ContractClient: LineaSmartContractClientReadOnly,
  private val configs: CoordinatorConfig,
  metricsFacade: MetricsFacade,
  private val httpJsonRpcClientFactory: VertxHttpJsonRpcClientFactory,
  private val l2EthClient: EthApiClient,
  private val zkStateClient: StateManagerV1JsonRpcClient,
  private val tracesClients: TracesClients,
  private val proverClientFactoryBuilder: ProverClientFactoryBuilder = ProverClientFactoryBuilder.FILE_BASED,
  /**
   * Builds the RISC-V app's L2 clients, only when ConflationAppV2 is built. Only tests provide it, to use fake clients;
   * production keeps the default, which builds the real clients from the conflation config.
   */
  private val riscvL2Clients: () -> RiscvL2Clients = { RiscvL2Clients.create(vertx, configs.conflation) },
  /**
   * Builds ConflationAppV1 before the RISC-V cutover. Only tests provide it, to replace ConflationAppV1; production
   * leaves it null, which builds the real one.
   */
  private val conflationAppV1Factory: ConflationAppV1Factory? = null,
  /**
   * Wraps ConflationAppV2's target checkpoint pause controller. Only tests provide it, to observe the pause; production
   * keeps the default, which uses the controller as is.
   */
  private val riscvTargetCheckpointPauseController: (
    TargetCheckpointPauseController,
  ) -> TargetCheckpointPauseController = { it },
) : LongRunningService {

  private val log = LogManager.getLogger(ConflationAppOrchestrator::class.java)

  /**
   * Shared by everything built here. Across a live RISC-V transition both conflation apps register gauges with the same
   * names (e.g. `batch.prover.pendingproofs`); they are combined into one gauge, as the max for block numbers and the sum
   * otherwise, instead of the second registration being dropped.
   */
  private val combinedMetricsFacade: MetricsFacade = GaugeCombiningMetricsFacade(
    delegate = metricsFacade,
    combineWithMax = { _, name -> name.endsWith("block.number") },
  )

  private val riscvCutoverTimestamp = configs.conflation.riscvStartingBlockTimestampInclusive
  private val lastFinalizedBlockTimestamp: Instant = if (lastFinalizedBlock == 0UL) {
    Instant.fromEpochSeconds(0)
  } else {
    l2EthClient
      .ethGetBlockByNumberFullTxs(BlockParameter.fromNumber(lastFinalizedBlock.toLong()))
      .thenApply { block -> Instant.fromEpochSeconds(block.timestamp.toLong()) }
      .get()
  }

  // NotReached without a RISC-V cutover configured.
  private val riscvCutoverStatus: RiscvCutoverStatus = if (riscvCutoverTimestamp == null) {
    RiscvCutoverStatus.NotReached
  } else {
    RiscvCutoverStatus.resolve(
      lastFinalizedBlock = lastFinalizedBlock,
      lastFinalizedBlockTimestamp = lastFinalizedBlockTimestamp,
      riscvCutoverTimestamp = riscvCutoverTimestamp,
      l2EthClient = l2EthClient,
    ).get()
  }

  // Also true when the last finalized block is the last pre-RISC-V block: V1 has nothing left to do then, and a restart
  // must take the RISC-V path so V1's resume does not walk into RISC-V rows.
  private val riscvCutoverCrossed: Boolean = riscvCutoverStatus !is RiscvCutoverStatus.NotReached

  init {
    ConflationAppHelper.validateRiscvRollupTransition(
      rollupConfigured = configs.conflation.rollup != null,
      dbSchemaVersion = configs.database.schemaVersion,
      riscvCutoverConfigured = riscvCutoverTimestamp != null,
      riscvCutoverCrossed = riscvCutoverCrossed,
      waitTargetBlockL1Finalization = configs.conflation.proofAggregation.waitTargetBlockL1Finalization,
    )
  }

  private val chainId: ULong = l2EthClient.ethChainId().get()

  private val proverClientFactory = proverClientFactoryBuilder.build(
    vertx = vertx,
    config = configs.proversConfig,
    l2MessageServiceAddress = configs.protocol.l2.contractAddress,
    chainId = chainId,
    metricsFacade = combinedMetricsFacade,
  )

  private val forcedTransactionsApp: ForcedTransactionsApp = run {
    // Forced transactions are rollup-only for now; see ConflationAppHelper.forcedTransactionsEnabled.
    val ftxConfig = configs.forcedTransactions
    if (!ConflationAppHelper.forcedTransactionsEnabled(ftxConfig, configs.l1Submission.dataAvailability)) {
      // If we get here with forced transactions enabled in config, the chain must be running in validium mode.
      if (ftxConfig?.disabled == false) {
        log.warn(
          "Forced transactions are enabled in config but the coordinator does not support them on validium " +
            "chains yet; disabling. Storing a forced transaction on a validium V2 contract halts finalization.",
        )
      }
      ForcedTransactionsApp.createDisabled()
    } else {
      val l1EthClient = createEthApiClient(
        rpcUrl = ftxConfig!!.l1Endpoint.toString(),
        log = LogManager.getLogger("clients.l1.eth.ftx"),
        vertx = vertx,
        requestRetryConfig = ftxConfig.l1RequestRetries,
      )
      val ftxAppConfig = ForcedTransactionsApp.Config(
        l1PollingInterval = ftxConfig.l1EventScraping.pollingInterval,
        l1ContractAddress = configs.protocol.l1.contractAddress,
        l1HighestBlockTag = ftxConfig.l1HighestBlockTag,
        l1EventSearchBlockChunk = ftxConfig.l1EventScraping.ethLogsSearchBlockChunkSize,
        l1EventSearchMaxBlockRange = ftxConfig.l1EventScraping.ethLogsSearchMaxBlockRange,
        ftxSequencerSendingInterval = ftxConfig.processingTickInterval,
        maxFtxToSendToSequencer = ftxConfig.processingBatchSize,
        ftxProcessingDelay = ftxConfig.processingDelay,
        invalidityProofProcessingInterval = ftxConfig.invalidityProofCheckInterval,
      )
      val ftxClient = ForcedTransactionsJsonRpcClient(
        vertx = vertx,
        rpcClient = httpJsonRpcClientFactory.create(
          endpoint = ftxConfig.sequencerEndpoint,
          log = LogManager.getLogger("clients.l2.ftx.sequencer"),
        ),
        retryConfig = ftxConfig.sequencerRequestRetries.toJsonRpcRetry(),
        log = LogManager.getLogger("clients.l2.ftx.sequencer"),
      )
      val l1Web3jClient = createWeb3jHttpClient(
        rpcUrl = ftxConfig.l1Endpoint.toString(),
        log = LogManager.getLogger("clients.l1.eth.ftx"),
      )
      val contractClient = Web3JLinethRollupSmartContractClientReadOnly(
        contractAddress = configs.protocol.l1.contractAddress,
        web3j = l1Web3jClient,
        ethLogsSearcher = EthLogsSearcherImpl(
          vertx = vertx,
          ethApiClient = createEthApiClient(
            web3jClient = l1Web3jClient,
            requestRetryConfig = ftxConfig.l1RequestRetries,
            vertx = vertx,
          ),
        ),
        finalizedStateSearchInitialBlockParameter = configs.protocol.l1.contractDeploymentBlockNumber
          ?: BlockParameter.Tag.EARLIEST,
      )

      val ftxInvalidityProofService: LongRunningService = if (riscvCutoverCrossed()) {
        log.info(
          "FTX invalidity proof service disabled: already past RISC-V cutover. " +
            "lastFinalizedBlockTimestamp={}, cutover={}",
          lastFinalizedBlockTimestamp,
          riscvCutoverTimestamp,
        )
        DisabledService("forced-transactions-invalidity-proof")
      } else {
        throw IllegalStateException("FTX invalidity proof not supported before RISC-V")
      }
      ForcedTransactionsApp.create(
        config = ftxAppConfig,
        vertx = vertx,
        ftxDao = forcedTransactionsDao,
        l1EthApiClient = l1EthClient,
        l2EthApiClient = l2EthClient,
        ftxClient = ftxClient,
        finalizedStateProvider = contractClient,
        contractVersionProvider = contractClient,
        clock = clock,
        metricsFacade = combinedMetricsFacade,
        ftxInvalidityProofService = ftxInvalidityProofService,
      )
    }
  }

  // Resolved here, before the L1 finalization monitor starts, so finalization cleanup cannot delete the start of the
  // batch or rollup run before startupCleanup reads these values.
  private val lastProcessedBlocks: LastProcessedBlocks = if (riscvCutoverCrossed()) {
    ConflationAppHelper.getLastRiscvProcessedBlocks(
      lastFinalizedBlock = lastFinalizedBlock,
      batchesRepository = batchesRepository,
      rollupsDao = riscvRollupsDao,
      aggregationsRepository = aggregationsRepository,
      l2EthClient = l2EthClient,
    ).get()
  } else {
    ConflationAppHelper.getLastConflatedAndAggregatedBlocks(
      lastFinalizedBlock = lastFinalizedBlock,
      aggregationsRepository = aggregationsRepository,
      l2EthClient = l2EthClient,
    ).get()
  }

  /**
   * The rollup stage's config, DAO and resume point, or null without a rollup stage. The resume point:
   * - Cutover crossed: resolved now from the same last finalized block as [lastProcessedBlocks], before the L1
   *   finalization monitor starts, so finalization cleanup cannot delete the anchor row first. It anchors on the
   *   rollup rows once L1 has finalized a RISC-V block, else on the last pre-RISC-V block.
   * - Live transition: once L1 has finalized the last pre-RISC-V block. ConflationAppV2 pauses at the cutover until
   *   then (required by [ConflationAppHelper.validateRiscvRollupTransition]), so no RISC-V rollup exists before it.
   */
  private val rollupStageDependencies: RollupStageDependencies? =
    configs.conflation.rollup?.let { rollupConfig ->
      // validateRiscvRollupTransition requires the schema with the rollup tables
      val rollupsDao = requireNotNull(riscvRollupsDao) { "conflation.rollup is set but there is no rollups DAO" }
      // Readable now once the cutover is crossed; otherwise only once L1 finalizes the last pre-RISC-V block.
      val resumePointProvider: RollupResumePointProvider? = when (val status = riscvCutoverStatus) {
        is RiscvCutoverStatus.RiscvBlockFinalized -> RiscvFinalizedRollupResumePointProvider(rollupsDao, status)

        is RiscvCutoverStatus.LastPreRiscvBlockFinalized -> CutoverRollupResumePointProvider(
          rollupsDao = rollupsDao,
          cutover = status,
          genesisDataRollingHashProvider = L1FinalizedGenesisDataRollingHashProvider(
            contractClient = l1ContractClient,
            cutover = status,
            l1QueryBlockTag = configs.l1FinalizationMonitor.l1QueryBlockTag,
          ),
        )

        RiscvCutoverStatus.NotReached -> null
      }
      val resumePointSupplier: () -> SafeFuture<RollupResumePoint> = if (resumePointProvider != null) {
        { resumePointProvider.getResumePoint() }
      } else {
        {
          ConflationAppHelper.awaitLastPreRiscvBlockFinalized(
            vertx = vertx,
            pollingInterval = rollupConfig.pollingInterval,
            riscvCutoverTimestamp = riscvCutoverTimestamp!!,
            latestL1FinalizedBlock = { lastProvenBlockNumberProvider.getLatestL1FinalizedBlock().toULong() },
            l2EthClient = l2EthClient,
          ).thenCompose { cutover ->
            log.info("L1 finalized the last pre-RISC-V block={}", cutover.block)
            CutoverRollupResumePointProvider(
              rollupsDao = rollupsDao,
              cutover = cutover,
              genesisDataRollingHashProvider = L1FinalizedGenesisDataRollingHashProvider(
                contractClient = l1ContractClient,
                cutover = cutover,
                l1QueryBlockTag = configs.l1FinalizationMonitor.l1QueryBlockTag,
              ),
            ).getResumePoint()
          }
        }
      }
      RollupStageDependencies(rollupConfig, rollupsDao, resumePointSupplier)
    }

  /**
   * The rollup aggregation stage's config, DAOs and resume point, or null without a rollup aggregation stage. The resume
   * point:
   * - Cutover crossed: the last aggregated block of [lastProcessedBlocks], resolved from the same last finalized block,
   *   so startup cleanup keeps exactly the aggregations it resumes after.
   * - Live transition: the last pre-RISC-V block, once L1 has finalized it. No RISC-V aggregation exists before then,
   *   as no RISC-V rollup does (see [rollupStageDependencies]).
   */
  private val rollupAggregationStageDependencies: RollupAggregationStageDependencies? =
    configs.conflation.rollupAggregation?.let { aggregationConfig ->
      // conflation.rollup-aggregation requires conflation.rollup, which requires the rollups DAO
      val rollupsDao = requireNotNull(riscvRollupsDao) {
        "conflation.rollup-aggregation is set but there is no rollups DAO"
      }
      val resumePointSupplier: () -> SafeFuture<RollupAggregationResumePoint> = if (riscvCutoverCrossed) {
        val lastAggregatedBlock = lastProcessedBlocks.lastAggregatedBlock.headerSummary
        val resumePoint = RollupAggregationResumePoint(lastAggregatedBlock.number, lastAggregatedBlock.timestamp)
        ({ SafeFuture.completedFuture(resumePoint) })
      } else {
        {
          ConflationAppHelper.awaitLastPreRiscvBlockFinalized(
            vertx = vertx,
            pollingInterval = aggregationConfig.pollingInterval,
            riscvCutoverTimestamp = riscvCutoverTimestamp!!,
            latestL1FinalizedBlock = { lastProvenBlockNumberProvider.getLatestL1FinalizedBlock().toULong() },
            l2EthClient = l2EthClient,
          ).thenCompose { cutover ->
            l2EthClient.ethGetBlockByNumberTxHashes(BlockParameter.fromNumber(cutover.block.toLong()))
          }.thenApply { lastPreRiscvBlock ->
            val header = lastPreRiscvBlock.headerSummary
            RollupAggregationResumePoint(header.number, header.timestamp)
          }
        }
      }
      RollupAggregationStageDependencies(
        config = aggregationConfig,
        rollupsDao = rollupsDao,
        aggregationsRepository = riscvAggregationsRepository,
        resumePointSupplier = resumePointSupplier,
      )
    }

  private val lastProvenBlockNumberProvider = run {
    val lastProvenConsecutiveBatchBlockNumberProvider = BatchesRepoBasedLastProvenBlockNumberProvider(
      lastProcessedBlocks.lastConflatedBlock.number.toLong(),
      lastFinalizedBlock.toLong(),
      batchesRepository,
    )
    combinedMetricsFacade.createGauge(
      category = LineaMetricsCategory.BATCH,
      name = "proven.highest.consecutive.block.number",
      description = "Highest proven consecutive execution batch block number",
      measurementSupplier = { lastProvenConsecutiveBatchBlockNumberProvider.getLastKnownProvenBlockNumber() },
    )
    lastProvenConsecutiveBatchBlockNumberProvider
  }

  // This object acts as an independent periodic polling service which is responsible
  // for monitoring the highest consecutive proven block number in the batch db
  private val provenBlockNumberMonitor = object : VertxPeriodicPollingService(
    vertx = vertx,
    pollingIntervalMs = 1.seconds.inWholeMilliseconds,
    log = log,
    name = "ProvenBlockNumberMonitor",
    timerSchedule = TimerSchedule.FIXED_DELAY,
  ) {
    override fun action(): SafeFuture<*> {
      return lastProvenBlockNumberProvider.getLastProvenBlockNumber()
    }
  }

  private fun newTargetCheckpointPauseController() =
    ConflationTargetCheckpointPauseController(
      ConflationTargetCheckpointPauseController.Config(
        initialLastImportedBlockTimestamp = lastProcessedBlocks.lastConflatedBlock.headerSummary.timestamp,
        targetEndBlocks = (configs.conflation.proofAggregation.targetEndBlocks ?: emptyList()).toSet(),
        targetTimestamps = configs.conflation.proofAggregation.timestampBasedHardForks,
        waitTargetBlockL1Finalization = configs.conflation.proofAggregation.waitTargetBlockL1Finalization,
        waitApiResumeAfterTargetBlock = configs.conflation.proofAggregation.waitApiResumeAfterTargetBlock,
      ),
      latestL1FinalizedBlockProvider = lastProvenBlockNumberProvider,
    )

  // V1 and V2 each get their own controller so that V2 importing the cutover block does not
  // pause V1 before V1's conflation pipeline has had a chance to fire HARD_FORK and seal its
  // last pre-cutover batch.
  private val targetCheckpointPauseControllerV1 = newTargetCheckpointPauseController()
  private val targetCheckpointPauseControllerV2: TargetCheckpointPauseController =
    riscvTargetCheckpointPauseController(newTargetCheckpointPauseController())

  private val conflationAppV1: LongRunningService = if (riscvCutoverCrossed()) {
    DisabledService("conflation-app-v1")
  } else {
    (conflationAppV1Factory ?: ConflationAppV1Factory(::createConflationAppV1)).create(
      ConflationAppV1Factory.Inputs(
        lastProcessedBlocks = lastProcessedBlocks,
        proverClientFactory = proverClientFactory,
        forcedTransactionsApp = forcedTransactionsApp,
        targetCheckpointPauseController = targetCheckpointPauseControllerV1,
        lastProvenBlockNumberProvider = lastProvenBlockNumberProvider,
      ),
    )
  }

  private fun createConflationAppV1(inputs: ConflationAppV1Factory.Inputs): LongRunningService =
    ConflationAppV1(
      vertx = vertx,
      clock = clock,
      batchesRepository = batchesRepository,
      blobsRepository = blobsRepository,
      aggregationsRepository = aggregationsRepository,
      forcedTransactionsDao = forcedTransactionsDao,
      configs = configs,
      metricsFacade = combinedMetricsFacade,
      proverClientFactory = inputs.proverClientFactory,
      httpJsonRpcClientFactory = httpJsonRpcClientFactory,
      l2EthClient = l2EthClient,
      zkStateClient = zkStateClient,
      tracesClients = tracesClients,
      forcedTransactionsApp = inputs.forcedTransactionsApp,
      lastProcessedBlocks = inputs.lastProcessedBlocks,
      targetCheckpointPauseController = inputs.targetCheckpointPauseController,
      lastProvenBlockNumberProviderSync = inputs.lastProvenBlockNumberProvider,
      lastestL1FinalizedBlockProviderSync = inputs.lastProvenBlockNumberProvider,
    )

  private val conflationAppV2: LongRunningService =
    if (configs.conflation.riscvStartingBlockTimestampInclusive != null) {
      ConflationAppV2(
        vertx = vertx,
        chainId = chainId,
        batchesRepository = batchesRepository,
        configs = configs,
        forcedTransactionsApp = forcedTransactionsApp,
        forcedTransactionsDao = forcedTransactionsDao,
        metricsFacade = combinedMetricsFacade,
        proverClientFactory = proverClientFactory,
        lastProvenBlockNumberProvider = lastProvenBlockNumberProvider,
        targetCheckpointPauseController = targetCheckpointPauseControllerV2,
        lastProcessedBlocks = lastProcessedBlocks,
        rollupStageDependencies = rollupStageDependencies,
        rollupAggregationStageDependencies = rollupAggregationStageDependencies,
        l2Clients = riscvL2Clients(),
        clock = clock,
      )
    } else {
      DisabledService("conflation-app-v2")
    }

  // Holds the in-flight V2 start future when V2 is started in the background pre-cutover.
  // stop() cancels it so that a stop() call racing the background start does not leave the
  // block monitor running after the orchestrator has shut down.
  @Volatile
  private var v2StartFuture: CompletableFuture<*>? = null

  override fun start(): CompletableFuture<Unit> {
    return startupCleanup()
      .thenCompose { forcedTransactionsApp.start() }
      .thenCompose { provenBlockNumberMonitor.start() }
      .thenCompose { conflationAppV1.start() }
      .thenCompose {
        if (riscvCutoverCrossed()) {
          // Already past cutover: V2 resumes from a known block number, completes quickly.
          conflationAppV2.start()
        } else {
          // Pre-cutover: V2 polls until the cutover timestamp arrives on L2. Start it in the
          // background so the rest of CoordinatorApp (L1 relay, API, …) can come up immediately.
          // The future is stored so stop() can cancel it if called before the cutover arrives,
          // preventing the polling loop from starting on a stopped orchestrator.
          v2StartFuture = conflationAppV2.start().exceptionally { e ->
            log.error("ConflationAppV2 failed to start: {}", e.message, e)
          }
          SafeFuture.completedFuture(Unit)
        }
      }
  }

  override fun stop(): CompletableFuture<Unit> {
    v2StartFuture?.cancel(true)
    return conflationAppV1.stop()
      .thenCompose { conflationAppV2.stop() }
      .thenCompose { forcedTransactionsApp.stop() }
      .thenCompose { provenBlockNumberMonitor.stop() }
  }

  /**
   * Deletes the DB rows and prover requests past the points the conflation apps resume from, so they are rebuilt
   * consistently.
   *
   * - Before the RISC-V cutover: the pre-RISC-V cleanup. It also deletes any RISC-V rows past V1's resume point;
   *   ConflationAppV2 then starts again from the cutover timestamp, so its request files go too.
   * - After the cutover: batches after the last consecutive persisted batch, rollup rows after the last consecutive
   *   rollup row, and aggregations after the last consecutive aggregation, with the matching RISC-V request files.
   */
  private fun startupCleanup(): SafeFuture<Unit> {
    val lastProcessedBlocks = this.lastProcessedBlocks
    val lastConflatedBlockNumber = lastProcessedBlocks.lastConflatedBlock.number
    val lastAggregatedBlockNumber = lastProcessedBlocks.lastAggregatedBlock.number
    if (lastProcessedBlocks !is RiscvLastProcessedBlocks) {
      return ConflationAppHelper.cleanupDbDataAfterBlockNumbers(
        lastProcessedBlockNumber = lastConflatedBlockNumber,
        lastConsecutiveAggregatedBlockNumber = lastAggregatedBlockNumber,
        batchesRepository = batchesRepository,
        blobsRepository = blobsRepository,
        aggregationsRepository = aggregationsRepository,
      ).thenCompose<Unit> {
        if (riscvCutoverTimestamp != null) {
          cleanupRiscvProverRequests(lastConflatedBlockNumber, lastConflatedBlockNumber, lastConflatedBlockNumber)
        } else {
          SafeFuture.completedFuture(Unit)
        }
      }
    }
    val lastRollupEndBlockNumber = lastProcessedBlocks.lastRollupEndBlockNumber
    log.info(
      "RISC-V startup cleanup: lastConflatedBlock={} lastRollupEndBlock={} lastAggregatedBlock={}",
      lastConflatedBlockNumber,
      lastRollupEndBlockNumber,
      lastAggregatedBlockNumber,
    )
    return ConflationAppHelper.cleanupRiscvDbDataAfterBlockNumbers(
      lastConflatedBlockNumber = lastConflatedBlockNumber,
      lastRollupEndBlockNumber = lastRollupEndBlockNumber,
      lastAggregatedBlockNumber = lastAggregatedBlockNumber,
      batchesRepository = batchesRepository,
      rollupsDao = riscvRollupsDao,
      aggregationsRepository = aggregationsRepository,
    ).thenCompose<Unit> {
      cleanupRiscvProverRequests(lastConflatedBlockNumber, lastRollupEndBlockNumber, lastAggregatedBlockNumber)
    }
  }

  private fun cleanupRiscvProverRequests(
    lastConflatedBlockNumber: ULong,
    lastRollupEndBlockNumber: ULong,
    lastAggregatedBlockNumber: ULong,
  ): SafeFuture<Unit> =
    ConflationAppHelper.cleanupRiscvProverRequests(
      l2ExecutionProverClient = proverClientFactory.l2ExecutionProverClient(),
      rollupProverClient = proverClientFactory.rollupProverClient(),
      rollupAggregationProverClient = proverClientFactory.rollupAggregationProverClient(),
      lastConflatedBlockNumber = lastConflatedBlockNumber,
      lastRollupEndBlockNumber = lastRollupEndBlockNumber,
      lastAggregatedBlockNumber = lastAggregatedBlockNumber,
    ).thenApply { }

  fun riscvCutoverCrossed(): Boolean = riscvCutoverCrossed

  /** The highest L2 block finalized on L1, as the L1 finalization monitor last reported it. */
  fun latestL1FinalizedBlock(): ULong = lastProvenBlockNumberProvider.getLatestL1FinalizedBlock().toULong()

  fun updateLatestL1FinalizedBlock(blockNumber: Long): SafeFuture<Unit> =
    lastProvenBlockNumberProvider.updateLatestL1FinalizedBlock(blockNumber)

  fun signalTargetCheckpointResumeFromApi(): Boolean {
    val v1 = targetCheckpointPauseControllerV1.signalResumeFromApi()
    val v2 = targetCheckpointPauseControllerV2.signalResumeFromApi()
    return v1 || v2
  }
}
