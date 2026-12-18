package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit
import linea.domain.BlockInterval
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger

class AggregationTriggerCalculatorByTargetBlockNumbers(
  private val targetEndBlockNumbers: Set<ULong>,
  private val triggerType: AggregationTriggerType = AggregationTriggerType.TARGET_BLOCK_NUMBER,
  private val log: Logger = LogManager.getLogger(AggregationTriggerCalculatorByTargetBlockNumbers::class.java),
) : SyncAggregationTriggerCalculator<AggregationUnit> {
  private var firstBlobWasConsumed: Boolean = false
  private var inFlightAggregation: AggregationInterval? = null

  internal fun <T : BlockInterval> checkAggregationTrigger(blob: T): AggregationTrigger? {
    log.debug(
      "checking aggregation trigger: blockNumber={} targetEndBlockNumbers={}",
      blob.intervalString(),
      targetEndBlockNumbers.toList().sorted(),
    )
    val endBlockNumbers = targetEndBlockNumbers.sorted()

    if (endBlockNumbers.isEmpty()) {
      return null
    }

    if (blob.endBlockNumber > endBlockNumbers.last()) {
      if (!firstBlobWasConsumed) {
        firstBlobWasConsumed = true
        log.warn(
          "first blob={} is already beyond last target aggregation endBlockNumber={} " +
            "please check configuration",
          blob.intervalString(),
          endBlockNumbers.last(),
        )
      }

      return null
    }

    val overlapedTargetAggregation =
      endBlockNumbers
        .firstOrNull { it >= blob.startBlockNumber && it < blob.endBlockNumber }

    return when {
      overlapedTargetAggregation != null -> {
        log.warn(
          "blob={} overlaps target aggregation with endBlockNumber={}",
          blob.intervalString(),
          overlapedTargetAggregation,
        )
        null
      }

      endBlockNumbers.contains(blob.endBlockNumber) -> {
        AggregationTrigger(
          aggregationTriggerType = triggerType,
          aggregation =
          AggregationInterval(
            startBlockNumber = inFlightAggregation?.startBlockNumber ?: blob.startBlockNumber,
            endBlockNumber = blob.endBlockNumber,
          ),
        )
      }

      else -> {
        null
      }
    }
  }

  @Synchronized
  override fun checkAggregationTrigger(unit: AggregationUnit): AggregationTrigger? =
    checkAggregationTrigger(blob = unit)

  @Synchronized
  override fun newUnit(unit: AggregationUnit) {
    inFlightAggregation =
      if (inFlightAggregation == null) {
        AggregationInterval(unit.startBlockNumber, unit.endBlockNumber)
      } else {
        AggregationInterval(inFlightAggregation!!.startBlockNumber, unit.endBlockNumber)
      }
  }

  @Synchronized
  override fun reset() {
    inFlightAggregation = null
  }
}
