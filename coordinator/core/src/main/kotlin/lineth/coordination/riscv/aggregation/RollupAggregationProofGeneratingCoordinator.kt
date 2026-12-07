package lineth.coordination.riscv.aggregation

import io.vertx.core.Vertx
import linea.clients.RollupAggregationProofRequestV1
import linea.clients.RollupAggregationProverClientV1
import linea.domain.AggregationInterval
import linea.domain.BlockIntervalProofIndex
import linea.timer.TimerSchedule
import linea.timer.VertxPeriodicPollingService
import lineth.conflation.calculators.AggregationHandler
import lineth.conflation.calculators.RiscvAggregationCalculators
import lineth.persistence.RiscvRollupsDao
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletionException
import java.util.concurrent.ConcurrentLinkedDeque
import kotlin.time.Duration
import kotlin.time.Instant

/** Where the rollup aggregation stage resumes: the next aggregation starts after [lastAggregatedBlockNumber]. */
data class RollupAggregationResumePoint(
  val lastAggregatedBlockNumber: ULong,
  val lastAggregatedBlockTimestamp: Instant,
)

/**
 * Builds RISC-V rollup aggregation proof requests from the persisted rollups.
 *
 * Each tick of [action]:
 * 1. until the resume point is known, only waits for it: the [resumePointSupplier] future may take long, so a tick
 *    never blocks on it. Then builds the aggregation calculator with [calculatorsFactory];
 * 2. feeds the next consecutive persisted rollups, at most [Config.maxRollupsToFeedPerTick], to the calculator, which
 *    emits aggregations to [onAggregation];
 * 3. checks the aggregation deadline;
 * 4. submits the pending aggregations in order. An aggregation is dropped from the queue only once its request
 *    succeeds; a request rebuilt after a restart is identical, so an existing proof is reused instead.
 *
 * Ticks never overlap (fixed-delay timer) and the calculator calls back only within a tick, so the queues are only
 * touched by one tick at a time. A calculator error (e.g. a rollup over a limit) stops the stage.
 */
class RollupAggregationProofGeneratingCoordinator(
  private val proverClient: RollupAggregationProverClientV1,
  private val rollupsDao: RiscvRollupsDao,
  private val resumePointSupplier: () -> SafeFuture<RollupAggregationResumePoint>,
  private val calculatorsFactory: (RollupAggregationResumePoint) -> RiscvAggregationCalculators,
  private val proofPoller: RollupAggregationProofPoller,
  private val config: Config,
  vertx: Vertx,
  private val log: Logger = LogManager.getLogger(RollupAggregationProofGeneratingCoordinator::class.java),
) : AggregationHandler,
  VertxPeriodicPollingService(
    vertx = vertx,
    name = "RollupAggregationProofGeneratingCoordinator",
    pollingIntervalMs = config.pollingInterval.inWholeMilliseconds,
    log = log,
    timerSchedule = TimerSchedule.FIXED_DELAY,
  ) {

  data class Config(
    val pollingInterval: Duration,
    val maxRollupsToFeedPerTick: Int = 100,
  )

  @Volatile
  private var calculators: RiscvAggregationCalculators? = null

  @Volatile
  private var failure: Throwable? = null

  @Volatile
  private var lastFedBlockNumber: ULong = 0UL

  private var pendingResumePoint: SafeFuture<RollupAggregationResumePoint>? = null

  /** Rollups fed to the calculator and not yet in an aggregation, in block order. */
  private val unaggregatedRollups = ConcurrentLinkedDeque<RollupToAggregate>()

  /** Aggregations cut by the calculator and not yet requested, in block order. */
  private val pendingAggregations = ConcurrentLinkedDeque<List<RollupToAggregate>>()

  /** Called by the calculator during [feed] or the deadline check: only moves the aggregation's rollups to the queue. */
  override fun onAggregation(aggregation: AggregationInterval) {
    val rollups = buildList {
      while (unaggregatedRollups.peekFirst()?.let { it.endBlockNumber <= aggregation.endBlockNumber } == true) {
        add(unaggregatedRollups.removeFirst())
      }
    }
    check(
      rollups.isNotEmpty() &&
        rollups.first().startBlockNumber == aggregation.startBlockNumber &&
        rollups.last().endBlockNumber == aggregation.endBlockNumber,
    ) {
      "aggregation=${aggregation.intervalString()} does not match the fed " +
        "rollups=${rollups.map { it.intervalString() }}"
    }
    log.info("rollup aggregation cut: aggregation={} rollups={}", aggregation.intervalString(), rollups.size)
    pendingAggregations.addLast(rollups)
  }

  override fun action(): SafeFuture<*> {
    failure?.let {
      log.error("rollup aggregation stage stopped after a calculator error: errorMessage={}", it.message)
      return SafeFuture.completedFuture(Unit)
    }
    val calculators = ensureInitialized() ?: return SafeFuture.completedFuture(Unit)
    return loadNextRollups()
      .thenApply { rollups -> feed(calculators, rollups) }
      .thenCompose { checkDeadline(calculators) }
      .thenCompose { submitPendingAggregations() }
  }

  /**
   * The calculators, once built. Requests the resume point once and builds them when it is known; a failed request is
   * logged and retried on the next tick.
   */
  private fun ensureInitialized(): RiscvAggregationCalculators? {
    calculators?.let { return it }
    val resumePoint = pendingResumePoint ?: resumePointSupplier().also { pendingResumePoint = it }
    if (!resumePoint.isDone) return null
    pendingResumePoint = null
    val known = runCatching { resumePoint.join() }.getOrElse { error ->
      val cause = (error as? CompletionException)?.cause ?: error
      log.error("rollup aggregation stage not started, resume point failed, retrying: errorMessage={}", cause.message)
      return null
    }
    lastFedBlockNumber = known.lastAggregatedBlockNumber
    log.info("rollup aggregation stage resumed: resumePoint={}", known)
    return calculatorsFactory(known).also { built ->
      built.aggregationCalculator.onAggregation(this)
      calculators = built
    }
  }

  /** The next persisted rollups after [lastFedBlockNumber], in order and without gaps. */
  private fun loadNextRollups(): SafeFuture<List<RollupToAggregate>> =
    rollupsDao.getConsecutiveRollupsFromBlockNumber(
      startingBlockNumberInclusive = lastFedBlockNumber + 1UL,
      endBlockCreatedBefore = Instant.DISTANT_FUTURE,
    ).thenApply { records -> records.take(config.maxRollupsToFeedPerTick).map { it.toRollupToAggregate() } }

  private fun feed(calculators: RiscvAggregationCalculators, rollups: List<RollupToAggregate>) {
    runOrStop {
      rollups.forEach { rollup ->
        check(rollup.startBlockNumber == lastFedBlockNumber + 1UL) {
          "rollup=${rollup.intervalString()} does not follow lastFedBlockNumber=$lastFedBlockNumber"
        }
        unaggregatedRollups.addLast(rollup)
        calculators.aggregationCalculator.newUnit(rollup)
        lastFedBlockNumber = rollup.endBlockNumber
      }
    }
  }

  /**
   * Checks the deadline. With the no-L2-activity wait, the check reads the latest L2 block and can fail; it is then
   * logged and checked again on the next tick, and the pending aggregations are still submitted.
   */
  private fun checkDeadline(calculators: RiscvAggregationCalculators): SafeFuture<Unit> {
    val deadlineTrigger = calculators.deadlineTrigger ?: return SafeFuture.completedFuture(Unit)
    return deadlineTrigger.checkAggregation().exceptionally { error ->
      log.warn("rollup aggregation deadline check failed, will retry: errorMessage={}", error.message)
    }
  }

  private fun <T> runOrStop(block: () -> T): T =
    try {
      block()
    } catch (e: Exception) {
      failure = e
      log.error("aggregation calculator failed, stopping the rollup aggregation stage: errorMessage={}", e.message, e)
      throw e
    }

  private fun submitPendingAggregations(): SafeFuture<Unit> {
    val next = pendingAggregations.peekFirst() ?: return SafeFuture.completedFuture(Unit)
    return submitAggregation(next)
      .whenException { th ->
        log.warn(
          "rollup aggregation proof request failed, will retry: aggregation={}..{} errorMessage={}",
          next.first().startBlockNumber,
          next.last().endBlockNumber,
          th.message,
        )
      }
      .thenCompose {
        check(pendingAggregations.removeFirst() === next)
        submitPendingAggregations()
      }
  }

  private fun submitAggregation(rollups: List<RollupToAggregate>): SafeFuture<Unit> {
    val request = RollupAggregationProofRequestV1(rollupProofs = rollups.map { it.toProofIndex() })
    val proofIndex = proverClient.getProofIndex(request)
    // A request rebuilt after a restart is identical, so its proof may already exist.
    return proverClient.findProofResponse(proofIndex)
      .thenCompose { existing ->
        if (existing != null) SafeFuture.completedFuture(proofIndex) else proverClient.createProofRequest(request)
      }
      .thenApply { requested -> trackProofInProgress(requested, rollups) }
  }

  private fun trackProofInProgress(proofIndex: BlockIntervalProofIndex, rollups: List<RollupToAggregate>) {
    log.info(
      "rollup aggregation proof request created: aggregation={} rollups={}",
      proofIndex.intervalString(),
      rollups.size,
    )
    proofPoller.addProofInProgress(
      RollupAggregationProofPoller.ProofContext(
        proofIndex = proofIndex,
        batchesCount = rollups.sumOf { it.batchesCount },
      ),
    )
  }
}
