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
 * 2. feeds the next consecutive persisted rollups the DAO returns to the calculator, which emits aggregations to
 *    [onAggregation]. A failed load is logged and retried on the next tick; the tick still goes on;
 * 3. checks the aggregation deadline;
 * 4. submits the pending aggregations in order, dropping one from the queue only once its request succeeds. Before
 *    creating a request, it looks up the proof response for that same request, e.g. one requested before a restart,
 *    and reuses it instead of requesting the proof again.
 *
 * Ticks never overlap (fixed-delay timer), but they and their future callbacks can run on different threads, so the
 * state is volatile and the queues are concurrent; no two threads touch it at the same time. A calculator error (e.g.
 * a rollup over a limit), whether raised while feeding, checking the deadline or building the calculators, stops the
 * stage: it is logged once and the timer is stopped, as the calculator state can't be trusted any more.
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
  )

  @Volatile
  private var calculators: RiscvAggregationCalculators? = null

  @Volatile
  private var stopedAfterUnrecoverableFailure: Throwable? = null

  @Volatile
  private var lastFedBlockNumber: ULong = 0UL

  @Volatile
  private var pendingResumePoint: SafeFuture<RollupAggregationResumePoint>? = null

  /** Rollups fed to the calculator and not yet in an aggregation, in block order. */
  private val unaggregatedRollups = ConcurrentLinkedDeque<RollupToAggregate>()

  /** Aggregations cut by the calculator and not yet requested, in block order. */
  private val pendingAggregations = ConcurrentLinkedDeque<List<RollupToAggregate>>()

  /**
   * Called by the calculator during [feed] or the deadline check: only moves the aggregation's rollups to the queue.
   * The rollups are checked before any is removed, so a mismatch, which stops the stage, leaves the queue intact.
   */
  override fun onAggregation(aggregation: AggregationInterval) {
    val rollups = unaggregatedRollups.takeWhile { it.endBlockNumber <= aggregation.endBlockNumber }
    check(
      rollups.isNotEmpty() &&
        rollups.first().startBlockNumber == aggregation.startBlockNumber &&
        rollups.last().endBlockNumber == aggregation.endBlockNumber,
    ) {
      "aggregation=${aggregation.intervalString()} does not match the fed " +
        "rollups=${rollups.map { it.intervalString() }}"
    }
    repeat(rollups.size) { unaggregatedRollups.removeFirst() }
    log.info("rollup aggregation cut: aggregation={} rollups={}", aggregation.intervalString(), rollups.size)
    pendingAggregations.addLast(rollups)
  }

  override fun action(): SafeFuture<*> {
    // The timer is stopped on a calculator error; this only guards a tick started again afterwards.
    if (stopedAfterUnrecoverableFailure != null) return SafeFuture.completedFuture(Unit)
    val calculators = ensureInitialized() ?: return SafeFuture.completedFuture(Unit)
    return loadNextRollups()
      .thenApply { rollups -> feed(calculators, rollups) }
      .thenCompose { checkDeadline(calculators) }
      .thenCompose { submitPendingAggregations() }
      // The calculator error that stopped the stage is already logged.
      .exceptionally { error -> if (error.unwrapped() === stopedAfterUnrecoverableFailure) Unit else throw error }
  }

  /**
   * The calculators, once built. Requests the resume point once and builds them when it is known; a failed request is
   * logged and retried on the next tick. Failing to build them (e.g. an invalid limit) stops the stage.
   */
  private fun ensureInitialized(): RiscvAggregationCalculators? {
    calculators?.let { return it }
    val resumePoint = pendingResumePoint ?: resumePointSupplier().also { pendingResumePoint = it }
    if (!resumePoint.isDone) return null
    pendingResumePoint = null
    val known = runCatching { resumePoint.join() }.getOrElse { error ->
      val cause = error.unwrapped()
      log.error("rollup aggregation stage not started, resume point failed, retrying: errorMessage={}", cause.message)
      return null
    }
    lastFedBlockNumber = known.lastAggregatedBlockNumber
    log.info("rollup aggregation stage resumed: resumePoint={}", known)
    val built = try {
      calculatorsFactory(known)
    } catch (e: Exception) {
      stopOnCalculatorError(e)
      return null
    }
    built.aggregationCalculator.onAggregation(this)
    calculators = built
    return built
  }

  /**
   * The next persisted rollups after [lastFedBlockNumber], in order and without gaps. A failed load gives no rollups,
   * so the deadline check and the submission still run; the next tick loads again.
   */
  private fun loadNextRollups(): SafeFuture<List<RollupToAggregate>> =
    rollupsDao.getConsecutiveRollupsFromBlockNumber(
      startingBlockNumberInclusive = lastFedBlockNumber + 1UL,
      endBlockCreatedBefore = Instant.DISTANT_FUTURE,
    )
      .thenApply { records -> records.map { it.toRollupToAggregate() } }
      .exceptionally { error ->
        log.warn(
          "rollup aggregation stage could not load rollups, will retry: fromBlockNumber={} errorMessage={}",
          lastFedBlockNumber + 1UL,
          error.message,
        )
        emptyList()
      }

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
   * Checks the deadline. The deadline trigger retries a failed latest L2 block read itself, so a failed check comes
   * from the calculator cutting the aggregation, and stops the stage.
   */
  private fun checkDeadline(calculators: RiscvAggregationCalculators): SafeFuture<Unit> {
    val deadlineTrigger = calculators.deadlineTrigger ?: return SafeFuture.completedFuture(Unit)
    return deadlineTrigger.checkAggregation().whenException { error -> stopOnCalculatorError(error) }
  }

  private fun <T> runOrStop(block: () -> T): T =
    try {
      block()
    } catch (e: Exception) {
      stopOnCalculatorError(e)
      throw e
    }

  private fun stopOnCalculatorError(error: Throwable) {
    val cause = error.unwrapped()
    stopedAfterUnrecoverableFailure = cause
    // Called from within action(): stop() returns the in-flight tick, this one, so awaiting it would deadlock.
    stop()
    log.error(
      "aggregation calculator failed, stopping the rollup aggregation stage: errorMessage={}",
      cause.message,
      cause,
    )
  }

  private fun submitPendingAggregations(): SafeFuture<Unit> {
    val next = pendingAggregations.peekFirst() ?: return SafeFuture.completedFuture(Unit)
    return submitAggregation(next).handleComposed { _, error ->
      if (error != null) {
        // Logged here and retried on the next tick, before the aggregations after it.
        log.warn(
          "rollup aggregation proof request failed, will retry: aggregation={}..{} errorMessage={}",
          next.first().startBlockNumber,
          next.last().endBlockNumber,
          error.message,
        )
        SafeFuture.completedFuture(Unit)
      } else {
        check(pendingAggregations.removeFirst() === next)
        submitPendingAggregations()
      }
    }
  }

  private fun submitAggregation(rollups: List<RollupToAggregate>): SafeFuture<Unit> {
    val request = RollupAggregationProofRequestV1(rollupProofs = rollups.map { it.toProofIndex() })
    val proofIndex = proverClient.getProofIndex(request)
    // The proof response for this same request may already exist, e.g. from before a restart: reuse it.
    return proverClient.isProofAlreadyDone(proofIndex)
      .thenCompose { done ->
        if (done) SafeFuture.completedFuture(proofIndex) else proverClient.createProofRequest(request)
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

private fun Throwable.unwrapped(): Throwable = (this as? CompletionException)?.cause ?: this
