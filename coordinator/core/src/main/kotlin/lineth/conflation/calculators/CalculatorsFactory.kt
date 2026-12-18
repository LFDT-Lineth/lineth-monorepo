package lineth.conflation.calculators

import linea.DisabledService
import linea.LongRunningService
import linea.blob.BlobCompressor
import linea.domain.BlobCounters
import linea.timer.TimerFactory
import lineth.conflation.ConflationSafeBlockNumberProvider
import lineth.conflation.ConflationService
import lineth.conflation.SafeBlockProvider
import lineth.coordination.conflation.ConflationServiceImpl
import lineth.coordination.riscv.aggregation.RollupToAggregate
import lineth.metrics.ConflationMetrics
import net.consensys.linea.traces.TracesCounters
import net.consensys.linea.traces.TracesCountersV5
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import java.util.concurrent.ConcurrentSkipListSet
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Instant

data class ConflationCalculators(
  val blockConflationCalculator: BlockConflationCalculator,
  val aggregationCalculator: AggregationCalculator<BlobCounters>,
  val service: LongRunningService,
)

data class AggregationCalculators(
  val aggregationCalculator: AggregationCalculator<BlobCounters>,
  val service: LongRunningService,
)

/** The RISC-V batch calculator and service; [deadlineService] runs the deadline timer, disabled without a deadline. */
data class RiscvConflationCalculators(
  val conflationCalculator: GlobalBlockConflationCalculator,
  val conflationService: ConflationService,
  val deadlineService: LongRunningService,
)

/**
 * The RISC-V aggregation calculator, and its deadline trigger when a deadline is set. The deadline is not run on a
 * timer: the aggregation stage calls [AggregationTriggerCalculatorByDeadline.checkAggregation] on each of its ticks.
 */
data class RiscvAggregationCalculators(
  val aggregationCalculator: GlobalAggregationCalculator<RollupToAggregate>,
  val deadlineTrigger: AggregationTriggerCalculatorByDeadline?,
)

object CalculatorsFactory {
  fun create(
    blobCompressor: BlobCompressor,
    tracesCountersLimit: TracesCounters,
    blocksLimit: UInt?,
    lastAggregatedBlockNumber: ULong,
    lastAggregatedTimestamp: Instant,
    lastConflatedBlockNumber: ULong = lastAggregatedBlockNumber,
    lastConflatedTimestamp: Instant = lastAggregatedTimestamp,
    timestampBasedHardForks: List<Instant> = emptyList(),
    blobBatchesLimit: UInt? = null,
    aggregationTargetEndBlockNumbers: Set<ULong> = emptySet(),
    aggregationProofsLimit: UInt,
    aggregationBlobLimit: UInt?,
    aggregationSizeMultipleOf: UInt,
    conflationMetrics: ConflationMetrics,
    conflationDeadlineCheckInterval: Duration = Duration.ZERO,
    conflationDeadline: Duration? = null,
    conflationDeadlineLastBlockConfirmationDelay: Duration = Duration.ZERO,
    aggregationDeadline: Duration? = null,
    aggregationDeadlineCheckInterval: Duration? = null,
    aggregationDeadlineNoL2ActivityTimeout: Duration? = null,
    extraSyncCalculators: List<ConflationTriggerCalculator> = emptyList(),
    lastBlockTimestampExclusive: Instant? = null,
    timerFactory: TimerFactory,
    safeBlockProvider: SafeBlockProvider,
    clock: Clock,
    log: Logger = LogManager.getLogger(GlobalBlockConflationCalculator::class.java),
  ): ConflationCalculators {
    val aggregationTargetEndBlockNumbersUpdatable: MutableSet<ULong> =
      ConcurrentSkipListSet(aggregationTargetEndBlockNumbers)
    val blobCalculator = ConflationTriggerCalculatorByDataCompressed(blobCompressor = blobCompressor)
    val syncCalculators = createConflationTriggerCalculators(
      tracesCountersLimit = tracesCountersLimit,
      blocksLimit = blocksLimit,
      timestampBasedHardForks = timestampBasedHardForks,
      compressedBlobCalculator = blobCalculator,
      lastConflatedTimestamp = lastConflatedTimestamp,
      aggregationTargetEndBlockNumbers = aggregationTargetEndBlockNumbersUpdatable,
      logger = log,
      conflationMetrics = conflationMetrics,
    ).also {
      it.filterIsInstance<ConflationTriggerCalculatorByHardForkTimestamp>().forEach { calculator ->
        log.info("Added timestamp-based hard fork calculator={} ", calculator)
      }
    }

    val conflationDeadlineCalculator = conflationDeadline?.let {
      createConflationDeadlineCalculator(
        deadline = it,
        checkInterval = conflationDeadlineCheckInterval,
        lastBlockConfirmationDelay = conflationDeadlineLastBlockConfirmationDelay,
        lastConflatedBlockNumber = lastConflatedBlockNumber,
        safeBlockProvider = safeBlockProvider,
        clock = clock,
      )
    }

    val globalCalculator = GlobalBlockConflationCalculator(
      lastBlockNumber = lastConflatedBlockNumber,
      syncCalculators = syncCalculators + extraSyncCalculators,
      deferredTriggerConflationCalculators = listOfNotNull(conflationDeadlineCalculator),
      emptyTracesCounters = tracesCountersLimit.emptyTracesCounters,
      lastBlockTimestampExclusive = lastBlockTimestampExclusive,
      log = log,
    )

    val blockConflationCalculator = GlobalBlobAwareConflationCalculator(
      conflationCalculator = globalCalculator,
      blobCalculator = blobCalculator,
      conflationMetrics = conflationMetrics,
      batchesLimit = blobBatchesLimit ?: (aggregationProofsLimit - 1U),
      aggregationTargetEndBlocks = aggregationTargetEndBlockNumbersUpdatable,
      log = log,
    )

    val aggCalc = createAggregationCalculator(
      lastAggregatedBlockNumber = lastAggregatedBlockNumber,
      lastAggregatedTimestamp = lastAggregatedTimestamp,
      aggregationTargetEndBlockNumbers = aggregationTargetEndBlockNumbersUpdatable,
      timestampBasedHardForks = timestampBasedHardForks,
      aggregationProofsLimit = aggregationProofsLimit,
      aggregationBlobLimit = aggregationBlobLimit,
      aggregationSizeMultipleOf = aggregationSizeMultipleOf,
      aggregationDeadline = aggregationDeadline,
      aggregationDeadlineCheckInterval = aggregationDeadlineCheckInterval,
      aggregationDeadlineNoL2ActivityTimeout = aggregationDeadlineNoL2ActivityTimeout,
      safeBlockProvider = safeBlockProvider,
      timerFactory = timerFactory,
      conflationMetrics = conflationMetrics,
      clock = clock,
    )

    // ----------------------------------------
    // Conflation + Aggregation joint
    // ----------------------------------------
    val service = run {
      val confService: LongRunningService = conflationDeadlineCalculator
        ?: DisabledService("Conflation Deadline")
      LongRunningService.compose(confService, aggCalc.service)
    }

    return ConflationCalculators(
      blockConflationCalculator = blockConflationCalculator,
      aggregationCalculator = aggCalc.aggregationCalculator,
      service = service,
    )
  }

  private fun createAggregationCalculator(
    lastAggregatedBlockNumber: ULong,
    lastAggregatedTimestamp: Instant,
    aggregationTargetEndBlockNumbers: Set<ULong> = emptySet(),
    timestampBasedHardForks: List<Instant> = emptyList(),
    aggregationProofsLimit: UInt,
    aggregationBlobLimit: UInt?,
    aggregationSizeMultipleOf: UInt,
    aggregationDeadline: Duration? = null,
    aggregationDeadlineCheckInterval: Duration? = null,
    aggregationDeadlineNoL2ActivityTimeout: Duration? = null,
    safeBlockProvider: SafeBlockProvider,
    timerFactory: TimerFactory,
    conflationMetrics: ConflationMetrics,
    clock: Clock,
  ): AggregationCalculators {
    val aggregationDeadlineCalculator = aggregationDeadline?.let {
      require(aggregationDeadlineNoL2ActivityTimeout != null) {
        "aggregationDeadlineNoL2ActivityTimeout must be set when aggregationDeadline is set"
      }
      require(aggregationDeadlineCheckInterval != null) {
        "aggregationDeadlineCheckInterval must be defined when aggregationDeadline is set"
      }
      val aggregationCalculatorByDeadline = AggregationTriggerCalculatorByDeadline(
        config =
        AggregationTriggerCalculatorByDeadline.Config(
          aggregationDeadline = aggregationDeadline,
          noL2ActivityTimeout = aggregationDeadlineNoL2ActivityTimeout,
        ),
        clock = clock,
        latestBlockProvider = safeBlockProvider,
      )
      AggregationTriggerCalculatorByDeadlineRunner(
        timerFactory = timerFactory,
        deadlineCheckInterval = aggregationDeadlineCheckInterval,
        aggregationTriggerByDeadline = aggregationCalculatorByDeadline,
      )
    }

    val aggregationCalculator = GlobalAggregationCalculator.create(
      lastAggregatedBlockNumber = lastAggregatedBlockNumber,
      lastAggregatedTimestamp = lastAggregatedTimestamp,
      aggregationTargetEndBlockNumbers = aggregationTargetEndBlockNumbers,
      timestampBasedHardForks = timestampBasedHardForks,
      aggregationProofsLimit = aggregationProofsLimit,
      aggregationBlobLimit = aggregationBlobLimit,
      aggregationSizeMultipleOf = aggregationSizeMultipleOf,
      aggregationDeadlineCalculator = aggregationDeadlineCalculator,
      conflationMetrics = conflationMetrics,
    )

    return AggregationCalculators(
      aggregationCalculator = aggregationCalculator,
      service = aggregationDeadlineCalculator ?: DisabledService("Aggregation Deadline"),
    )
  }

  fun createForRiscv(
    lastConflatedBlockNumber: ULong,
    lastConflatedTimestamp: Instant,
    blocksPerBatch: UInt?,
    uncompressedDataLimit: ULong?,
    gasLimit: ULong?,
    txCountLimit: ULong?,
    deadline: Duration?,
    deadlineCheckInterval: Duration,
    deadlineLastBlockConfirmationDelay: Duration,
    conflationMetrics: ConflationMetrics,
    safeBlockNumberProvider: ConflationSafeBlockNumberProvider,
    safeBlockProvider: SafeBlockProvider,
    clock: Clock,
    timestampBasedHardForks: List<Instant>,
    extraSyncCalculators: List<ConflationTriggerCalculator>,
    aggregationTargetEndBlockNumbers: Set<ULong>,
    log: Logger = LogManager.getLogger(GlobalBlockConflationCalculator::class.java),
  ): RiscvConflationCalculators {
    val syncCalculators = createConflationTriggerCalculators(
      tracesCountersLimit = null,
      blocksLimit = blocksPerBatch,
      timestampBasedHardForks = timestampBasedHardForks,
      compressedBlobCalculator = null,
      lastConflatedTimestamp = lastConflatedTimestamp,
      aggregationTargetEndBlockNumbers = ConcurrentSkipListSet(aggregationTargetEndBlockNumbers),
      logger = log,
      conflationMetrics = conflationMetrics,
    ).also {
      it.filterIsInstance<ConflationTriggerCalculatorByHardForkTimestamp>().forEach { calculator ->
        log.info("Added timestamp-based hard fork calculator={} ", calculator)
      }
    }
    val deadlineCalculator = deadline?.let {
      createConflationDeadlineCalculator(
        deadline = it,
        checkInterval = deadlineCheckInterval,
        lastBlockConfirmationDelay = deadlineLastBlockConfirmationDelay,
        lastConflatedBlockNumber = lastConflatedBlockNumber,
        safeBlockProvider = safeBlockProvider,
        clock = clock,
      )
    }
    val conflationCalculator = GlobalBlockConflationCalculator(
      lastBlockNumber = lastConflatedBlockNumber,
      syncCalculators = syncCalculators +
        listOfNotNull(
          uncompressedDataLimit?.let(::ConflationTriggerCalculatorByUncompressedDataLimit),
          gasLimit?.let(::ConflationTriggerCalculatorByGasLimit),
          txCountLimit?.let(::ConflationTriggerCalculatorByTxCountLimit),
        ) +
        listOf(ConflationTriggerCalculatorByCoinbase()) +
        extraSyncCalculators,
      deferredTriggerConflationCalculators = listOfNotNull(deadlineCalculator),
      emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
    )
    val conflationService = ConflationServiceImpl(
      calculator = conflationCalculator,
      safeBlockNumberProvider = safeBlockNumberProvider,
      conflationMetrics = conflationMetrics,
    )
    return RiscvConflationCalculators(
      conflationCalculator = conflationCalculator,
      conflationService = conflationService,
      deadlineService = deadlineCalculator ?: DisabledService("Conflation Deadline"),
    )
  }

  private fun createConflationDeadlineCalculator(
    deadline: Duration,
    checkInterval: Duration,
    lastBlockConfirmationDelay: Duration,
    lastConflatedBlockNumber: ULong,
    safeBlockProvider: SafeBlockProvider,
    clock: Clock,
  ): DeadlineConflationTriggerCalculatorRunner {
    require(checkInterval > Duration.ZERO) { "conflationDeadlineCheckInterval must be > 0 when a deadline is set" }
    return DeadlineConflationTriggerCalculatorRunner(
      conflationDeadlineCheckInterval = checkInterval,
      delegate = ConflationTriggerCalculatorByTimeDeadline(
        config = ConflationTriggerCalculatorByTimeDeadline.Config(
          conflationDeadline = deadline,
          conflationDeadlineLastBlockConfirmationDelay = lastBlockConfirmationDelay,
        ),
        lastBlockNumber = lastConflatedBlockNumber,
        clock = clock,
        latestBlockProvider = safeBlockProvider,
      ),
    )
  }

  /**
   * The aggregation calculator of the RISC-V rollup aggregation stage, resuming after [lastAggregatedBlockNumber]. It
   * aggregates [RollupToAggregate]s and cuts aggregations by the rollups and blocks limits, at the target end blocks
   * and timestamp-based hard forks, and at the deadline when one is set.
   *
   * TODO: a coinbase change also changes the dynamic chain configuration that every rollup of an aggregation must
   *  share, so it must end the aggregation too. Until then, the operator adds the last block before a coinbase change
   *  to the aggregation target end blocks.
   *
   * @param lastAggregatedTimestamp the last aggregated block's timestamp, so a hard fork already behind doesn't cut.
   * @param deadlineNoL2ActivityTimeout with a positive value, the deadline also waits until L2 produced no block for
   *   that long.
   */
  fun createForRiscvAggregation(
    lastAggregatedBlockNumber: ULong,
    lastAggregatedTimestamp: Instant,
    rollupsLimit: UInt,
    blocksLimit: UInt,
    aggregationTargetEndBlockNumbers: Set<ULong>,
    timestampBasedHardForks: List<Instant>,
    deadline: Duration?,
    deadlineNoL2ActivityTimeout: Duration,
    safeBlockProvider: SafeBlockProvider,
    clock: Clock,
    conflationMetrics: ConflationMetrics,
  ): RiscvAggregationCalculators {
    val syncTriggers = buildList<SyncAggregationTriggerCalculator<RollupToAggregate>> {
      add(AggregationTriggerCalculatorByProofLimit(maxProofsPerAggregation = rollupsLimit))
      add(AggregationTriggerCalculatorByBlocksLimit(maxBlocksPerAggregation = blocksLimit))
      add(AggregationTriggerCalculatorByTargetBlockNumbers(targetEndBlockNumbers = aggregationTargetEndBlockNumbers))
      if (timestampBasedHardForks.isNotEmpty()) {
        add(
          AggregationTriggerCalculatorByTimestampHardFork(
            hardForkTimestamps = timestampBasedHardForks,
            initialTimestamp = lastAggregatedTimestamp,
          ),
        )
      }
    }
    val deadlineTrigger = deadline?.let {
      AggregationTriggerCalculatorByDeadline(
        config = AggregationTriggerCalculatorByDeadline.Config(
          aggregationDeadline = it,
          noL2ActivityTimeout = deadlineNoL2ActivityTimeout,
        ),
        clock = clock,
        latestBlockProvider = safeBlockProvider,
      )
    }
    return RiscvAggregationCalculators(
      aggregationCalculator = GlobalAggregationCalculator(
        lastBlockNumber = lastAggregatedBlockNumber,
        syncAggregationTrigger = syncTriggers,
        deferredAggregationTrigger = listOfNotNull(deadlineTrigger),
        conflationMetrics = conflationMetrics,
        aggregationSizeMultipleOf = 1u,
        unitMetrics = conflationMetrics.aggregation.rollups,
      ),
      deadlineTrigger = deadlineTrigger,
    )
  }

  private fun createConflationTriggerCalculators(
    tracesCountersLimit: TracesCounters?,
    blocksLimit: UInt?,
    timestampBasedHardForks: List<Instant> = emptyList(),
    compressedBlobCalculator: ConflationTriggerCalculatorByDataCompressed?,
    lastConflatedTimestamp: Instant,
    aggregationTargetEndBlockNumbers: MutableSet<ULong>,
    logger: Logger,
    conflationMetrics: ConflationMetrics,
  ): List<ConflationTriggerCalculator> {
    val calculators: MutableList<ConflationTriggerCalculator> = mutableListOf(
      ConflationTriggerCalculatorByTargetBlockNumbers(targetEndBlockNumbers = aggregationTargetEndBlockNumbers),
    )
    if (tracesCountersLimit != null) {
      calculators.add(
        ConflationTriggerCalculatorByExecutionTraces(
          tracesCountersLimit = tracesCountersLimit,
          emptyTracesCounters = tracesCountersLimit.emptyTracesCounters,
          conflationMetrics = conflationMetrics,
          log = logger,
        ),
      )
    }
    if (compressedBlobCalculator != null) {
      calculators.add(compressedBlobCalculator)
    }
    if (blocksLimit != null) {
      calculators.add(ConflationTriggerCalculatorByBlockLimit(blockLimit = blocksLimit))
    }
    if (timestampBasedHardForks.isNotEmpty()) {
      calculators.add(
        ConflationTriggerCalculatorByHardForkTimestamp(
          hardForkTimestamps = timestampBasedHardForks,
          initialTimestamp = lastConflatedTimestamp,
        ),
      )
    }
    return calculators
  }
}
