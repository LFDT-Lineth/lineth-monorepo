package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit

/**
 * Caps the number of blocks an aggregation spans at [maxBlocksPerAggregation]. Adding a unit that would exceed it cuts
 * the aggregation before that unit, which then starts the next one; reaching it exactly cuts the aggregation with that
 * unit. A single unit spanning more blocks than the limit can never be aggregated, so it fails the calculator.
 */
class AggregationTriggerCalculatorByBlocksLimit(
  private val maxBlocksPerAggregation: UInt,
) : SyncAggregationTriggerCalculator<AggregationUnit> {
  init {
    require(maxBlocksPerAggregation > 0u) { "maxBlocksPerAggregation must be > 0" }
  }

  private var inFlightAggregation: AggregationInterval? = null

  @Synchronized
  override fun checkAggregationTrigger(unit: AggregationUnit): AggregationTrigger? {
    val limit = maxBlocksPerAggregation.toULong()
    require(unit.endBlockNumber - unit.startBlockNumber + 1UL <= limit) {
      "unit spans more blocks than the aggregation blocks limit: unit=${unit.intervalString()} " +
        "maxBlocksPerAggregation=$maxBlocksPerAggregation"
    }
    val current = inFlightAggregation
    val startBlockNumber = current?.startBlockNumber ?: unit.startBlockNumber
    val blocksWithUnit = unit.endBlockNumber - startBlockNumber + 1UL
    return when {
      // Only reachable with an aggregation in flight: the unit alone fits, as required above.
      blocksWithUnit > limit -> trigger(current!!)
      blocksWithUnit == limit -> trigger(AggregationInterval(startBlockNumber, unit.endBlockNumber))
      else -> null
    }
  }

  @Synchronized
  override fun newUnit(unit: AggregationUnit) {
    inFlightAggregation = AggregationInterval(
      inFlightAggregation?.startBlockNumber ?: unit.startBlockNumber,
      unit.endBlockNumber,
    )
  }

  @Synchronized
  override fun reset() {
    inFlightAggregation = null
  }

  private fun trigger(aggregation: AggregationInterval) =
    AggregationTrigger(aggregationTriggerType = AggregationTriggerType.BLOCKS_LIMIT, aggregation = aggregation)
}
