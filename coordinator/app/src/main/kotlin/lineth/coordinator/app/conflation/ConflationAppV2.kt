package lineth.coordinator.app.conflation

import io.vertx.core.Vertx
import linea.LongRunningService
import linea.da.RollupResumePoint
import linea.domain.Batch
import linea.domain.Block
import linea.domain.BlockCounters
import linea.domain.BlocksConflation
import linea.ethapi.EthApiClient
import linea.ethapi.extensions.ethGetBlocksByNumberRangeFullTxs
import linea.ethapi.systemContracts
import linea.ftx.ForcedTransactionsApp
import linea.kotlin.encodeHex
import lineth.conflation.ConflationService
import lineth.conflation.FixedLaggingHeadSafeBlockProvider
import lineth.conflation.calculators.CalculatorsFactory
import lineth.conflation.calculators.GlobalBlockConflationCalculator
import lineth.coordination.HighestULongTracker
import lineth.coordination.SimpleCompositeSafeFutureHandler
import lineth.coordination.blockcreation.BlockCreated
import lineth.coordination.blockcreation.BlockCreationListener
import lineth.coordination.proofcreation.BatchProofHandlerImpl
import lineth.coordination.riscv.aggregation.RollupAggregationProofGeneratingCoordinator
import lineth.coordination.riscv.aggregation.RollupAggregationProofPersistenceHandler
import lineth.coordination.riscv.aggregation.RollupAggregationProofPoller
import lineth.coordination.riscv.aggregation.RollupAggregationResumePoint
import lineth.coordination.riscv.da.FakeDaCompressorFactory
import lineth.coordination.riscv.da.FakeDaStreamFactory
import lineth.coordination.riscv.execution.ExecutionProofGeneratingCoordinator
import lineth.coordination.riscv.execution.L2ExecutionProofHandler
import lineth.coordination.riscv.execution.L2ExecutionRequestBuilderImpl
import lineth.coordination.riscv.rollup.L2BlocksFetcher
import lineth.coordination.riscv.rollup.RollupProofGeneratingCoordinator
import lineth.coordination.riscv.rollup.RollupProofPersistenceHandler
import lineth.coordination.riscv.rollup.RollupProofPoller
import lineth.coordinator.blockcreation.BlockCreationMonitor
import lineth.coordinator.blockcreation.LastProvenBlockNumberProviderSync
import lineth.coordinator.blockcreation.LatestL1FinalizedBlockProviderSync
import lineth.coordinator.blockcreation.TargetCheckpointPauseController
import lineth.coordinator.clients.prover.ProverClientFactory
import lineth.coordinator.config.v2.ConflationConfig
import lineth.coordinator.config.v2.CoordinatorConfig
import lineth.coordinator.config.v2.RiscvProverConfig
import lineth.da.DaCodecVersion
import lineth.da.ZigDaFactory
import lineth.encoding.BlockRLPEncoder
import lineth.metrics.ConflationMetrics
import lineth.persistence.AggregationsRepositoryV2
import lineth.persistence.BatchesRepository
import lineth.persistence.ForcedTransactionsDao
import lineth.persistence.RiscvRollupsDao
import net.consensys.linea.async.toSafeFuture
import net.consensys.linea.async.toSafeFutureNonNull
import net.consensys.linea.traces.TracesCountersV5
import org.apache.logging.log4j.LogManager
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.Callable
import java.util.concurrent.CompletableFuture
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Instant

/** What the rollup stage needs, present only when `conflation.rollup` is set. */
data class RollupStageDependencies(
  val config: ConflationConfig.Rollup,
  val rollupsDao: RiscvRollupsDao,
  val resumePointSupplier: () -> SafeFuture<RollupResumePoint>,
)

/** What the rollup aggregation stage needs, present only when `conflation.rollup-aggregation` is set. */
data class RollupAggregationStageDependencies(
  val config: ConflationConfig.RollupAggregation,
  val rollupsDao: RiscvRollupsDao,
  val aggregationsRepository: AggregationsRepositoryV2,
  val resumePointSupplier: () -> SafeFuture<RollupAggregationResumePoint>,
)

/**
 * Monitors L2 blocks starting from the RISC-V cutover
 * (riscvStartingBlockTimestampInclusive in ConflationConfig) and feeds them into the
 * RISC-V execution proof pipeline.
 *
 * ConflationAppV1 stops at the block immediately before the cutover; this app picks up
 * from the next block onward.
 */
class ConflationAppV2(
  private val vertx: Vertx,
  private val chainId: ULong,
  private val batchesRepository: BatchesRepository,
  private val configs: CoordinatorConfig,
  val forcedTransactionsApp: ForcedTransactionsApp,
  private val forcedTransactionsDao: ForcedTransactionsDao,
  private val conflationMetrics: ConflationMetrics,
  private val proverClientFactory: ProverClientFactory,
  private val lastProvenBlockNumberProvider: LastProvenBlockNumberProviderSync,
  private val latestL1FinalizedBlockProvider: LatestL1FinalizedBlockProviderSync,
  private val targetCheckpointPauseController: TargetCheckpointPauseController,
  private val lastProcessedBlocks: LastProcessedBlocks,
  private val rollupStageDependencies: RollupStageDependencies?,
  private val rollupAggregationStageDependencies: RollupAggregationStageDependencies?,
  private val l2Clients: RiscvL2Clients,
  private val clock: Clock = Clock.System,
) : LongRunningService {

  private val log = LogManager.getLogger(ConflationAppV2::class.java)
  private var blockCreationMonitor: BlockCreationMonitor? = null

  init {
    requireNotNull(configs.conflation.riscvStartingBlockTimestampInclusive) {
      "riscvStartingBlockTimestampInclusive must be set to use ConflationAppV2"
    }
    requireNotNull(configs.conflation.l2EngineEndpoint) {
      "conflation.l2-engine-endpoint must be set to use ConflationAppV2"
    }
    require(
      configs.proversConfig.currentProver.riscvConfig != null ||
        configs.proversConfig.nextProver?.riscvConfig != null,
    ) {
      "riscv proversConfig must be set ether in currentProver or nextProver to use ConflationAppV2"
    }
  }

  private val l2EthClient: EthApiClient = l2Clients.ethApi

  private val riscvProverConfig: RiscvProverConfig =
    configs.proversConfig.currentProver.riscvConfig ?: configs.proversConfig.nextProver?.riscvConfig!!

  // Batches and rollups both end at these blocks, so an aggregation can end there.
  private val aggregationTargetEndBlockNumbers: Set<ULong> =
    configs.conflation.proofAggregation.targetEndBlocks?.toSet() ?: emptySet()

  private val executionPipeline: ExecutionPipeline = configs.proversConfig.let {
    val l2Executions = requireNotNull(configs.conflation.l2Executions) {
      "conflation.l2Executions must be set when riscv is enabled"
    }

    val riscvCalculators = CalculatorsFactory.createForRiscv(
      lastConflatedBlockNumber = lastProcessedBlocks.lastConflatedBlock.number,
      lastConflatedTimestamp = maxOf(
        configs.conflation.riscvStartingBlockTimestampInclusive!!,
        Instant.fromEpochSeconds(lastProcessedBlocks.lastConflatedBlock.timestamp.toLong()),
      ),
      blocksPerBatch = l2Executions.blocksLimit,
      uncompressedDataLimit = l2Executions.uncompressedDataLimit,
      gasLimit = l2Executions.gasLimit,
      txCountLimit = l2Executions.txCountLimit,
      deadline = l2Executions.deadline,
      deadlineCheckInterval = configs.conflation.conflationDeadlineCheckInterval,
      deadlineLastBlockConfirmationDelay = configs.conflation.conflationDeadlineLastBlockConfirmationDelay,
      conflationMetrics = conflationMetrics,
      safeBlockNumberProvider = forcedTransactionsApp.conflationSafeBlockNumberProvider,
      safeBlockProvider = FixedLaggingHeadSafeBlockProvider(
        ethApiBlockClient = l2EthClient,
        blocksToFinalization = 0UL,
      ),
      clock = clock,
      extraSyncCalculators = emptyList(),
      timestampBasedHardForks = configs.conflation.proofAggregation.timestampBasedHardForks,
      aggregationTargetEndBlockNumbers = aggregationTargetEndBlockNumbers,
    )
    val conflationCalculator = riscvCalculators.conflationCalculator
    val conflationService = riscvCalculators.conflationService
    val conflationDeadlineService = riscvCalculators.deadlineService

    val l2ExecutionProverClient = proverClientFactory.l2ExecutionProverClient()

    val requestBuilder = L2ExecutionRequestBuilderImpl(
      executionWitnessClient = l2Clients.executionWitness,
      executionPayloadClient = l2Clients.executionPayload,
      forcedTransactionsDao = forcedTransactionsDao,
      chainId = chainId,
      systemContracts = l2Clients.ethConfig.ethConfig().get().systemContracts(expectedChainId = chainId),
    )

    val batchProofHandler = BatchProofHandlerImpl(batchesRepository)
    val l2ExecutionProofHandler = L2ExecutionProofHandler { _, proofIndex ->
      batchProofHandler.acceptNewBatch(
        Batch(
          startBlockNumber = proofIndex.startBlockNumber,
          endBlockNumber = proofIndex.endBlockNumber,
          proofIndexHash = proofIndex.hash,
        ),
      )
    }

    val coordinator = ExecutionProofGeneratingCoordinator(
      l2ExecutionProverClient = l2ExecutionProverClient,
      l2ExecutionRequestBuilder = requestBuilder,
      l2ExecutionProofHandler = l2ExecutionProofHandler,
      vertx = vertx,
      config = ExecutionProofGeneratingCoordinator.Config(
        conflationAndProofGenerationRetryBackoffDelay = configs.conflation.l2RequestRetries.backoffDelay,
        executionProofPollingInterval = riscvProverConfig.l2Execution.pollingInterval,
      ),
      conflationMetrics = conflationMetrics,
    )
    ExecutionPipeline(conflationCalculator, conflationService, conflationDeadlineService, coordinator)
  }

  private val rollupStage: RollupStage? = rollupStageDependencies?.let { dependencies ->
    val (rollupConfig, rollupsDao, resumePointSupplier) = dependencies
    val daCodecVersion = DaCodecVersion.entries.find { it.version == rollupConfig.daCodec }
      ?: throw IllegalArgumentException(
        "unsupported conflation.rollup.da-codec=${rollupConfig.daCodec}, " +
          "supported: ${DaCodecVersion.entries.map { it.version }}",
      )
    val rollupProverClient = proverClientFactory.rollupProverClient()
    // Rollups up to the last aggregated block are proven.
    val lastAggregatedBlockNumber = lastProcessedBlocks.lastAggregatedBlock.number
    val highestProvenRollupTracker = HighestULongTracker(lastAggregatedBlockNumber)
    val highestConsecutiveProvenRollupTracker = HighestULongTracker(lastAggregatedBlockNumber)
    conflationMetrics.rollup.provenHighestBlockNumber.addReporter(highestProvenRollupTracker)
    conflationMetrics.rollup.provenHighestConsecutiveBlockNumber.addReporter(highestConsecutiveProvenRollupTracker)
    val rollupProofPoller = RollupProofPoller(
      rollupProverClient = rollupProverClient,
      rollupProofHandler = RollupProofPersistenceHandler(
        rollupsDao = rollupsDao,
        provenRollupEndBlockNumberConsumer = { highestProvenRollupTracker(it) },
        provenConsecutiveRollupEndBlockNumberConsumer = { highestConsecutiveProvenRollupTracker(it) },
        lastFinalizedBlockNumberSupplier = { latestL1FinalizedBlockProvider.getLatestL1FinalizedBlock().toULong() },
      ),
      vertx = vertx,
      config = RollupProofPoller.Config(pollingInterval = riscvProverConfig.rollup.pollingInterval),
      conflationMetrics = conflationMetrics,
    )
    val coordinator = RollupProofGeneratingCoordinator(
      rollupProverClient = rollupProverClient,
      batchesRepository = batchesRepository,
      resumePointSupplier = resumePointSupplier,
      rollupProofPoller = rollupProofPoller,
      // The same L2 node conflation reads, so the blocks encode exactly as the conflated blocks did.
      l2BlocksFetcher = L2BlocksFetcher(l2EthClient::ethGetBlocksByNumberRangeFullTxs),
      daCompressorFactory = when (daCodecVersion) {
        DaCodecVersion.FAKE -> FakeDaCompressorFactory()
        DaCodecVersion.V1 -> ZigDaFactory.bundled
      },
      daStreamFactory = when (daCodecVersion) {
        DaCodecVersion.FAKE -> FakeDaStreamFactory()
        DaCodecVersion.V1 -> ZigDaFactory.bundled
      },
      blobTriggers = ConflationAppHelper.rollupBlobTriggers(
        config = rollupConfig,
        timestampBasedHardForks = configs.conflation.proofAggregation.timestampBasedHardForks,
      ),
      rollupTriggers = ConflationAppHelper.rollupTriggers(rollupConfig, aggregationTargetEndBlockNumbers),
      blockEncoder = BlockRLPEncoder::encode,
      config = RollupProofGeneratingCoordinator.Config(
        pollingInterval = rollupConfig.pollingInterval,
        daCodecVersion = daCodecVersion,
        chainId = chainId,
        blobDeadline = rollupConfig.blobDeadline,
        rollupDeadline = rollupConfig.deadline,
        maxConflationsToFeedPerTick = rollupConfig.maxConflationsToFeedPerTick.toInt(),
      ),
      vertx = vertx,
      conflationMetrics = conflationMetrics,
    )
    RollupStage(coordinator, rollupProofPoller)
  }

  private val rollupAggregationStage: RollupAggregationStage? = rollupAggregationStageDependencies?.let { deps ->
    val (aggregationConfig, rollupsDao, aggregationsRepository, resumePointSupplier) = deps
    val proverClient = proverClientFactory.rollupAggregationProverClient()
    val proofPoller = RollupAggregationProofPoller(
      proverClient = proverClient,
      proofHandler = RollupAggregationProofPersistenceHandler(aggregationsRepository),
      vertx = vertx,
      config = RollupAggregationProofPoller.Config(
        pollingInterval = riscvProverConfig.rollupAggregation.pollingInterval,
      ),
      conflationMetrics = conflationMetrics,
    )
    val coordinator = RollupAggregationProofGeneratingCoordinator(
      proverClient = proverClient,
      rollupsDao = rollupsDao,
      resumePointSupplier = resumePointSupplier,
      calculatorsFactory = { resumePoint ->
        CalculatorsFactory.createForRiscvAggregation(
          lastAggregatedBlockNumber = resumePoint.lastAggregatedBlockNumber,
          lastAggregatedTimestamp = resumePoint.lastAggregatedBlockTimestamp,
          rollupsLimit = aggregationConfig.rollupsLimit,
          blocksLimit = aggregationConfig.blocksLimit,
          aggregationTargetEndBlockNumbers = aggregationTargetEndBlockNumbers,
          timestampBasedHardForks = configs.conflation.proofAggregation.timestampBasedHardForks,
          deadline = aggregationConfig.deadline,
          // As for pre-RISC-V aggregations: L2 counts as idle once no block came for this long.
          deadlineNoL2ActivityTimeout = if (aggregationConfig.waitForNoL2ActivityToTriggerAggregation) {
            configs.conflation.conflationDeadlineLastBlockConfirmationDelay
          } else {
            Duration.ZERO
          },
          safeBlockProvider = FixedLaggingHeadSafeBlockProvider(
            ethApiBlockClient = l2EthClient,
            blocksToFinalization = 0UL,
          ),
          clock = clock,
          conflationMetrics = conflationMetrics,
        )
      },
      proofPoller = proofPoller,
      config = RollupAggregationProofGeneratingCoordinator.Config(pollingInterval = aggregationConfig.pollingInterval),
      vertx = vertx,
    )
    RollupAggregationStage(coordinator, proofPoller)
  }

  init {
    // The conflation service has a single handler, so it fans out to every stage that consumes conflations.
    val conflationHandler: (BlocksConflation) -> SafeFuture<*> = SimpleCompositeSafeFutureHandler(
      listOfNotNull(
        executionPipeline.executionProofCoordinator::handleConflatedBatch,
        rollupStage?.coordinator?.let { it::handleConflatedBatch },
      ),
    )
    executionPipeline.conflationService.onConflatedBatch(conflationHandler)
  }

  // When pipeline is active, on the first block we initialize the calculator's lastBlockNumber
  // to firstBlock - 1. This handles the ByTimestampInclusive cold-start case where the
  // monitor binary-searches to an arbitrary block number rather than lastFinalizedBlock + 1.
  // The listener returns the encoding+newBlock future so the monitor processes blocks
  // sequentially, avoiding any initialization race.
  private var firstBlockSeen = false

  private fun encodeBlock(block: Block): SafeFuture<ByteArray> =
    vertx.executeBlocking(Callable { BlockRLPEncoder.encode(block) }).toSafeFutureNonNull()

  private val blockCreationListener: BlockCreationListener = BlockCreationListener { blockCreated: BlockCreated ->
    val block = blockCreated.block
    encodeBlock(block)
      .thenApply { blockRlp ->
        if (!firstBlockSeen) {
          executionPipeline.conflationCalculator.lastBlockNumber = block.number - 1uL
          firstBlockSeen = true
        }
        executionPipeline.conflationService.newBlock(
          block,
          BlockCounters(
            blockNumber = block.number,
            blockTimestamp = Instant.fromEpochSeconds(block.timestamp.toLong()),
            tracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
            blockRLPEncoded = blockRlp,
            numOfTransactions = block.transactions.size.toUInt(),
            gasUsed = block.gasUsed,
            coinbase = block.miner.encodeHex(),
          ),
        )
      }.whenException { th ->
        log.error("Failed to conflate block={} errorMessage={}", block.number, th.message, th)
      }.thenApply { }
  }

  private fun resolveStartingPoint(): BlockCreationMonitor.StartingPoint {
    val cutover = configs.conflation.riscvStartingBlockTimestampInclusive!!
    val candidateBlock = lastProcessedBlocks.lastConflatedBlock
    val blockTimestamp = Instant.fromEpochSeconds(candidateBlock.timestamp.toLong())

    return if (blockTimestamp < cutover) {
      log.info(
        "Cold start: no RISC-V progress found. " +
          "Will wait for cutover timestamp={}. candidateBlock={} blockTimestamp={}",
        cutover,
        candidateBlock,
        blockTimestamp,
      )
      BlockCreationMonitor.StartingPoint.ByTimestampInclusive(cutover)
    } else {
      log.info(
        "Resuming RISC-V conflation from block {}. blockTimestamp={} cutover={}",
        candidateBlock,
        blockTimestamp,
        cutover,
      )
      BlockCreationMonitor.StartingPoint.ByBlockNumberExclusive(candidateBlock.number.toLong())
    }
  }

  override fun start(): CompletableFuture<Unit> {
    val startingPoint = resolveStartingPoint()
    blockCreationMonitor =
      BlockCreationMonitor(
        vertx = vertx,
        ethApi = l2EthClient,
        startingPoint = startingPoint,
        blockCreationListener = blockCreationListener,
        lastProvenBlockNumberProviderSync = lastProvenBlockNumberProvider,
        config =
        BlockCreationMonitor.Config(
          pollingInterval = configs.conflation.blocksPollingInterval,
          blocksToFinalization = 0L,
          blocksFetchLimit = configs.conflation.l2FetchBlocksLimit.toLong(),
          startingBlockWaitTimeout = Duration.INFINITE,
        ),
        targetCheckpointPauseController = targetCheckpointPauseController,
      )
    return executionPipeline.executionProofCoordinator.start()
      .thenCompose { executionPipeline.conflationDeadlineService.start() }
      .thenCompose { rollupStage?.start() ?: SafeFuture.completedFuture(Unit) }
      .thenCompose { rollupAggregationStage?.start() ?: SafeFuture.completedFuture(Unit) }
      .thenCompose { blockCreationMonitor!!.start() }
      .thenPeek { log.info("ConflationAppV2 started with startingPoint={}", startingPoint) }
  }

  override fun stop(): CompletableFuture<Unit> {
    val monitorStop = blockCreationMonitor?.stop() ?: SafeFuture.completedFuture(Unit)
    val coordinatorStop = executionPipeline.executionProofCoordinator.stop().toSafeFuture()
    val conflationDeadlineStop = executionPipeline.conflationDeadlineService.stop().toSafeFuture()
    val rollupStageStop = rollupStage?.stop() ?: SafeFuture.completedFuture(Unit)
    val rollupAggregationStageStop = rollupAggregationStage?.stop() ?: SafeFuture.completedFuture(Unit)
    return SafeFuture.allOf(
      monitorStop,
      coordinatorStop,
      conflationDeadlineStop,
      rollupStageStop,
      rollupAggregationStageStop,
    )
      .thenApply { log.info("ConflationAppV2 stopped") }
  }

  private class RollupStage(
    val coordinator: RollupProofGeneratingCoordinator,
    val proofPoller: RollupProofPoller,
  ) {
    fun start(): SafeFuture<Unit> = proofPoller.start().thenCompose { coordinator.start() }

    fun stop(): SafeFuture<Unit> = SafeFuture.allOf(coordinator.stop(), proofPoller.stop()).thenApply { }
  }

  private class RollupAggregationStage(
    val coordinator: RollupAggregationProofGeneratingCoordinator,
    val proofPoller: RollupAggregationProofPoller,
  ) {
    fun start(): SafeFuture<Unit> = proofPoller.start().thenCompose { coordinator.start() }

    fun stop(): SafeFuture<Unit> = SafeFuture.allOf(coordinator.stop(), proofPoller.stop()).thenApply { }
  }

  private data class ExecutionPipeline(
    val conflationCalculator: GlobalBlockConflationCalculator,
    val conflationService: ConflationService,
    val conflationDeadlineService: LongRunningService,
    val executionProofCoordinator: ExecutionProofGeneratingCoordinator,
  )
}
