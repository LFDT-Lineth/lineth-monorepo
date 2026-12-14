package lineth.conflation.calculators

import linea.LongRunningService
import linea.domain.AggregationInterval
import linea.domain.AggregationUnit
import linea.timer.Timer
import linea.timer.TimerFactory
import linea.timer.TimerSchedule
import lineth.conflation.SafeBlockProvider
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class AggregationTriggerCalculatorByDeadline(
  private val config: Config,
  private val clock: Clock = Clock.System,
  private val latestBlockProvider: SafeBlockProvider,
) : DeferredAggregationTriggerCalculator<AggregationUnit> {
  data class Config(
    val aggregationDeadline: Duration,
    val noL2ActivityTimeout: Duration,
    val waitForNoL2ActivityToTriggerAggregation: Boolean = noL2ActivityTimeout > Duration.ZERO,
  )

  data class InFlightAggregation(
    val aggregationStartTimeStamp: Instant,
    val aggregation: AggregationInterval,
  )

  private var inFlightAggregation: InFlightAggregation? = null
  private var aggregationTriggerHandler = AggregationTriggerHandler.NOOP_HANDLER
  private val log: Logger = LogManager.getLogger(this::class.java)

  private fun checkDeadlineTriggerCriteria(inFlightAggregation: InFlightAggregation?): SafeFuture<Boolean> {
    val now = clock.now()
    log.trace(
      "checking deadline: inflightAggregation={} timeElapsed={} deadline={}",
      inFlightAggregation,
      inFlightAggregation?.aggregationStartTimeStamp?.let { now.minus(it) } ?: 0.seconds,
      config.aggregationDeadline,
    )
    if (inFlightAggregation == null) {
      return SafeFuture.completedFuture(false)
    }

    val deadlineReached = now > inFlightAggregation.aggregationStartTimeStamp.plus(config.aggregationDeadline)

    if (!deadlineReached) {
      return SafeFuture.completedFuture(false)
    }

    if (!config.waitForNoL2ActivityToTriggerAggregation) {
      return SafeFuture.completedFuture(true)
    }

    // we need to check for NO L2 activity. A failed safe block request only means "not reached yet": the next check
    // retries it, and a failed check then only comes from handling the trigger.
    return latestBlockProvider.getLatestSafeBlockHeader().thenApply {
      val noActivityOnL2 = clock.now().minus(config.noL2ActivityTimeout) > it.timestamp
      log.debug(
        "Aggregation deadline checking trigger criteria lastBlockNumber={} latestL2SafeBlock={} noActivityOnL2={}",
        inFlightAggregation.aggregation.endBlockNumber,
        it.number,
        noActivityOnL2,
      )
      if (it.number == inFlightAggregation.aggregation.endBlockNumber && noActivityOnL2) {
        true
      } else {
        false
      }
    }.exceptionally { th ->
      log.warn(
        "SafeBlock request failed. Will retry aggregation deadline on next tick errorMessage={}",
        th.message,
        th,
      )
      false
    }
  }

  @Synchronized
  fun checkAggregation(): SafeFuture<Unit> {
    val inFlightAggregationBeforeCheck = this.inFlightAggregation
    return checkDeadlineTriggerCriteria(inFlightAggregationBeforeCheck)
      .thenApply { deadlineTigger ->
        // inFlightAggregation can be updated while we were waiting for the latest safe block
        // trigger blob/proof limiting if criteria met
        if (deadlineTigger &&
          inFlightAggregationBeforeCheck != null &&
          this.inFlightAggregation == inFlightAggregationBeforeCheck
        ) {
          val aggregation = inFlightAggregationBeforeCheck.aggregation
          log.info("aggregation deadline reached at block={}", aggregation.endBlockNumber)
          aggregationTriggerHandler.onAggregationTrigger(
            AggregationTrigger(
              aggregationTriggerType = AggregationTriggerType.TIME_LIMIT,
              aggregation = aggregation,
            ),
          )
        }
      }
  }

  @Synchronized
  override fun newUnit(unit: AggregationUnit) {
    if (inFlightAggregation == null) {
      inFlightAggregation =
        InFlightAggregation(
          aggregationStartTimeStamp = unit.startBlockTimestamp,
          aggregation = AggregationInterval(unit.startBlockNumber, unit.endBlockNumber),
        )
    } else {
      val current = checkNotNull(inFlightAggregation)
      inFlightAggregation =
        InFlightAggregation(
          aggregationStartTimeStamp = current.aggregationStartTimeStamp,
          aggregation =
          AggregationInterval(
            current.aggregation.startBlockNumber,
            unit.endBlockNumber,
          ),
        )
    }
  }

  override fun onAggregationTrigger(aggregationTriggerHandler: AggregationTriggerHandler) {
    this.aggregationTriggerHandler = aggregationTriggerHandler
  }

  @Synchronized
  override fun reset() {
    log.trace("Reset on AggregationTriggerCalculatorByDeadline")
    inFlightAggregation = null
  }
}

class AggregationTriggerCalculatorByDeadlineRunner(
  private val timerFactory: TimerFactory,
  private val deadlineCheckInterval: Duration,
  private val aggregationTriggerByDeadline: AggregationTriggerCalculatorByDeadline,
) : DeferredAggregationTriggerCalculator<AggregationUnit> by aggregationTriggerByDeadline, LongRunningService {
  private val log: Logger = LogManager.getLogger(this::class.java)

  private var timer: Timer? = null

  @Synchronized
  override fun start(): CompletableFuture<Unit> {
    if (timer == null) {
      timer = timerFactory.createTimer(
        name = "aggregation-deadline-checker",
        initialDelay = deadlineCheckInterval,
        period = deadlineCheckInterval,
        timerSchedule = TimerSchedule.FIXED_DELAY,
        errorHandler = { error ->
          log.error("Error in checking for aggregation deadline: errorMessage={}", error.message, error)
        },
        task = { aggregationTriggerByDeadline.checkAggregation().get() },
      ).also { it.start() }
    }
    return SafeFuture.completedFuture(Unit)
  }

  @Synchronized
  override fun stop(): CompletableFuture<Unit> {
    timer?.stop()
    timer = null
    return SafeFuture.completedFuture(Unit)
  }
}
