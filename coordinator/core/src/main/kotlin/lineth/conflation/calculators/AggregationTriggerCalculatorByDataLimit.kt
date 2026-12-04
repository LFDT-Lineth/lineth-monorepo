package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit

/**
 * Caps the data an aggregation holds at [maxDataBytesPerAggregation], summing [dataSizeBytes] over its units. Adding a
 * unit that would exceed it cuts the aggregation before that unit, which then starts the next one; reaching it exactly
 * cuts the aggregation with that unit. A single unit larger than the limit can never be aggregated, so it fails the
 * calculator.
 *
 * @param dataSizeBytes the data size of a unit, e.g. a rollup's blob bytes.
 */
class AggregationTriggerCalculatorByDataLimit<in T : AggregationUnit>(
  private val maxDataBytesPerAggregation: ULong,
  private val dataSizeBytes: (T) -> ULong,
) : SyncAggregationTriggerCalculator<T> {
  init {
    require(maxDataBytesPerAggregation > 0UL) { "maxDataBytesPerAggregation must be > 0" }
  }

  private data class InFlightAggregation(val dataBytes: ULong, val aggregation: AggregationInterval)

  private var inFlightAggregation: InFlightAggregation? = null

  @Synchronized
  override fun checkAggregationTrigger(unit: T): AggregationTrigger? {
    val unitDataBytes = dataSizeBytes(unit)
    require(unitDataBytes <= maxDataBytesPerAggregation) {
      "unit holds more data than the aggregation data limit: unit=${unit.intervalString()} " +
        "dataSizeBytes=$unitDataBytes maxDataBytesPerAggregation=$maxDataBytesPerAggregation"
    }
    val current = inFlightAggregation
    val dataBytesWithUnit = (current?.dataBytes ?: 0UL) + unitDataBytes
    return when {
      // Only reachable with an aggregation in flight: the unit alone fits, as required above.
      dataBytesWithUnit > maxDataBytesPerAggregation -> trigger(current!!.aggregation)
      dataBytesWithUnit == maxDataBytesPerAggregation -> trigger(extend(current, unit))
      else -> null
    }
  }

  @Synchronized
  override fun newBlob(unit: T) {
    val current = inFlightAggregation
    inFlightAggregation = InFlightAggregation(
      dataBytes = (current?.dataBytes ?: 0UL) + dataSizeBytes(unit),
      aggregation = extend(current, unit),
    )
  }

  @Synchronized
  override fun reset() {
    inFlightAggregation = null
  }

  private fun extend(current: InFlightAggregation?, unit: T) =
    AggregationInterval(current?.aggregation?.startBlockNumber ?: unit.startBlockNumber, unit.endBlockNumber)

  private fun trigger(aggregation: AggregationInterval) =
    AggregationTrigger(aggregationTriggerType = AggregationTriggerType.DATA_LIMIT, aggregation = aggregation)
}
