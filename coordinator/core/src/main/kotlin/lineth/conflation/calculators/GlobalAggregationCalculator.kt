package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit
import linea.domain.BlobCounters
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.Counter
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import java.util.PriorityQueue
import kotlin.time.Instant

/**
 * Groups consecutive units of type [T] into aggregations, as its triggers decide.
 *
 * @param metricsNames names of this calculator's metrics: two calculators running side by side (pre-RISC-V and RISC-V
 *   during the cutover) need distinct names.
 */
class GlobalAggregationCalculator<T : AggregationUnit>(
  private var lastBlockNumber: ULong,
  private val syncAggregationTrigger: List<SyncAggregationTriggerCalculator<T>>,
  private val deferredAggregationTrigger: List<DeferredAggregationTriggerCalculator<T>>,
  metricsFacade: MetricsFacade,
  private val aggregationSizeMultipleOf: UInt,
  metricsNames: MetricsNames = MetricsNames.BLOBS,
) : AggregationCalculator<T> {
  /**
   * Metric names, as `<prefix><name>`; [unitName] names the units (e.g. "blobs") in the per-unit metrics.
   */
  data class MetricsNames(val prefix: String, val unitName: String) {
    companion object {
      /** The pre-RISC-V calculator's names, unprefixed. */
      val BLOBS = MetricsNames(prefix = "", unitName = "blobs")

      /** The RISC-V calculator's names. */
      val RISCV_ROLLUPS = MetricsNames(prefix = "riscv.", unitName = "rollups")
    }
  }

  private var aggregationHandler: AggregationHandler = AggregationHandler.NOOP_HANDLER

  private val log: Logger = LogManager.getLogger(this::class.java)
  private val pendingUnits = PriorityQueue<T> { u1, u2 ->
    u1.startBlockNumber.compareTo(u2.startBlockNumber)
  }

  private val unitsCounter: Counter = metricsFacade.createCounter(
    category = LineaMetricsCategory.AGGREGATION,
    name = "${metricsNames.prefix}calculator.${metricsNames.unitName}.accepted",
    description = "Number of ${metricsNames.unitName} accepted by aggregation calculator",
  )
  private val batchesCounter: Counter = metricsFacade.createCounter(
    category = LineaMetricsCategory.AGGREGATION,
    name = "${metricsNames.prefix}calculator.batches.accepted",
    description = "Number of batches accepted by aggregation calculator",
  )

  init {
    require(syncAggregationTrigger.size + deferredAggregationTrigger.size > 0) { "Specify at least one trigger" }
    deferredAggregationTrigger.forEach { it.onAggregationTrigger(this::handleAggregationTrigger) }
    // pendingUnits is a non thread-safe PriorityQueue mutated under this object's monitor,
    // so gauges must read it under the same lock
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "${metricsNames.prefix}proofs.ready",
      description = "Number of proofs pending for aggregation",
      measurementSupplier = {
        synchronized(this) { pendingUnits.sumOf { it.proofsCount }.toLong() }
      },
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "${metricsNames.prefix}batches.ready",
      description = "Number of batches pending for aggregation",
      measurementSupplier = {
        synchronized(this) { pendingUnits.sumOf { it.batchesCount }.toLong() }
      },
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "${metricsNames.prefix}${metricsNames.unitName}.ready",
      description = "Number of ${metricsNames.unitName} pending for aggregation",
      measurementSupplier = {
        synchronized(this) { pendingUnits.size }
      },
    )
  }

  private fun processUnit(unit: T) {
    log.trace("Processing unit={}", unit.intervalString())

    pendingUnits.add(unit)
    val aggregationTriggers =
      syncAggregationTrigger.mapNotNull { it.checkAggregationTrigger(unit) }

    if (aggregationTriggers.isNotEmpty()) {
      // Cut at the earliest end: a hard fork ends the aggregation before this unit, which the proof limit or a
      // target end block, firing on the same unit, would include.
      val aggregationTrigger = aggregationTriggers.minBy { it.aggregation.endBlockNumber }
      handleAggregationTrigger(aggregationTrigger)
    } else {
      // Only add the new unit to the trigger calculators if there was no aggregation trigger.
      // If there was an aggregation trigger this unit will be reprocessed after handling the aggregation trigger.
      syncAggregationTrigger.forEach { it.newUnit(unit) }
      deferredAggregationTrigger.forEach { it.newUnit(unit) }
    }
  }

  @Synchronized
  override fun newUnit(unit: T) {
    log.trace("New unit={}", unit.intervalString())

    ensureUnitIsInOrder(unit.startBlockNumber)
    lastBlockNumber = unit.endBlockNumber
    unitsCounter.increment()
    batchesCounter.increment(unit.batchesCount.toDouble())
    processUnit(unit)
  }

  override fun onAggregation(aggregationHandler: AggregationHandler) {
    this.aggregationHandler = aggregationHandler
  }

  @Synchronized
  internal fun handleAggregationTrigger(aggregationTrigger: AggregationTrigger) {
    log.debug("aggregation triggered: aggregationTrigger={}", aggregationTrigger)

    val aggregation = aggregationTrigger.aggregation

    if (pendingUnits.isEmpty() ||
      pendingUnits.find { it.startBlockNumber == aggregation.startBlockNumber } == null ||
      pendingUnits.find { it.endBlockNumber == aggregation.endBlockNumber } == null
    ) {
      val exception = IllegalStateException(
        "Aggregation triggered when pending blobs do not contain blobs within aggregation interval. " +
          "aggregationTrigger=$aggregationTrigger " +
          "pendingBlobs=${pendingUnits.map { it.intervalString() }}",
      )
      log.error(exception.message, exception)
      throw exception
    }

    val unitsInAggregation = mutableListOf<T>()
    while (pendingUnits.isNotEmpty() &&
      pendingUnits.peek().startBlockNumber >= aggregation.startBlockNumber &&
      pendingUnits.peek().endBlockNumber <= aggregation.endBlockNumber
    ) {
      unitsInAggregation.add(pendingUnits.poll())
    }

    val unitsNotInAggregation = mutableListOf<T>()
    while (pendingUnits.isNotEmpty()) {
      unitsNotInAggregation.add(pendingUnits.poll())
    }

    val updatedAggregationSize = getUpdatedAggregationSize(
      unitsInAggregation.size.toUInt(),
      aggregationSizeMultipleOf,
    )

    val unitsInUpdatedAggregation = unitsInAggregation.subList(0, updatedAggregationSize.toInt())
    val unitsNotInUpdatedAggregation = unitsInAggregation.subList(
      updatedAggregationSize.toInt(),
      unitsInAggregation.size,
    )

    val updatedAggregation = AggregationInterval(
      startBlockNumber = unitsInUpdatedAggregation.first().startBlockNumber,
      endBlockNumber = unitsInUpdatedAggregation.last().endBlockNumber,
    )

    log.info(
      "new aggregation: trigger={} aggregation={} updatedAggregation={} " +
        "blobsCount={} batchesCount={} blobs={} aggregationSizeMultiple={}",
      aggregationTrigger.aggregationTriggerType.name,
      aggregation.intervalString(),
      updatedAggregation.intervalString(),
      unitsInUpdatedAggregation.size,
      unitsInUpdatedAggregation.sumOf { it.batchesCount },
      unitsInUpdatedAggregation.map { it.intervalString() },
      aggregationSizeMultipleOf,
    )

    // Reset the trigger calculators now that we have a valid aggregation to handle
    resetTriggerCalculators()

    aggregationHandler.onAggregation(updatedAggregation)

    // Reprocess the remaining units only after handling the current aggregation as the reprocessing can trigger
    // another aggregation
    val unitsToReprocess = (unitsNotInUpdatedAggregation + unitsNotInAggregation).sortedBy { it.startBlockNumber }

    unitsToReprocess.forEach {
      log.trace("Reprocessing unit={}", it.intervalString())
      processUnit(it)
    }
  }

  private fun resetTriggerCalculators() {
    log.trace("Reset on GlobalAggregationCalculator")
    syncAggregationTrigger.forEach { it.reset() }
    deferredAggregationTrigger.forEach { it.reset() }
  }

  private fun ensureUnitIsInOrder(blockNumber: ULong) {
    if (blockNumber != (lastBlockNumber + 1u)) {
      val error = IllegalArgumentException(
        "Blobs to aggregate must be sequential: lastBlockNumber=$lastBlockNumber, startBlockNumber=$blockNumber for " +
          "new blob",
      )
      log.error(error.message)
      throw error
    }
  }

  companion object {
    internal fun getUpdatedAggregationSize(aggregationSize: UInt, aggregationSizeMultipleOf: UInt): UInt {
      return if (aggregationSize > aggregationSizeMultipleOf) {
        aggregationSize - (aggregationSize % aggregationSizeMultipleOf)
      } else {
        aggregationSize
      }
    }

    fun create(
      lastAggregatedBlockNumber: ULong,
      lastAggregatedTimestamp: Instant,
      aggregationTargetEndBlockNumbers: Set<ULong> = emptySet(),
      timestampBasedHardForks: List<Instant> = emptyList(),
      aggregationProofsLimit: UInt,
      aggregationBlobLimit: UInt?,
      aggregationSizeMultipleOf: UInt,
      aggregationDeadlineCalculator: DeferredAggregationTriggerCalculator<BlobCounters>? = null,
      metricsFacade: MetricsFacade,
    ): GlobalAggregationCalculator<BlobCounters> {
      val syncAggregationTriggerCalculators = mutableListOf<SyncAggregationTriggerCalculator<BlobCounters>>(
        AggregationTriggerCalculatorByProofLimit(maxProofsPerAggregation = aggregationProofsLimit),
        AggregationTriggerCalculatorByTargetBlockNumbers(targetEndBlockNumbers = aggregationTargetEndBlockNumbers),
      ).apply {
        aggregationBlobLimit?.let { add(AggregationTriggerCalculatorByBlobLimit(maxBlobsPerAggregation = it)) }
        if (timestampBasedHardForks.isNotEmpty()) {
          add(
            AggregationTriggerCalculatorByTimestampHardFork(
              hardForkTimestamps = timestampBasedHardForks,
              initialTimestamp = lastAggregatedTimestamp,
            ),
          )
        }
      }

      return GlobalAggregationCalculator(
        lastBlockNumber = lastAggregatedBlockNumber,
        syncAggregationTrigger = syncAggregationTriggerCalculators,
        deferredAggregationTrigger = listOfNotNull(aggregationDeadlineCalculator),
        metricsFacade = metricsFacade,
        aggregationSizeMultipleOf = aggregationSizeMultipleOf,
      )
    }
  }
}
