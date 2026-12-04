package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit

class AggregationTriggerCalculatorByProofLimit(private val maxProofsPerAggregation: UInt) :
  SyncAggregationTriggerCalculator<AggregationUnit> {
  data class InFlightAggregation(
    val proofsCount: UInt,
    val aggregation: AggregationInterval,
  )

  private var inFlightAggregation: InFlightAggregation? = null

  @Synchronized
  override fun checkAggregationTrigger(unit: AggregationUnit): AggregationTrigger? {
    val unitProofCount = unit.proofsCount
    if (unitProofCount > maxProofsPerAggregation) {
      throw IllegalArgumentException(
        "Number of proofs in one blob exceed the aggregation proof limit. " +
          "blob = $unit",
      )
    }

    return if (inFlightAggregation != null) {
      val newProofsCount = inFlightAggregation!!.proofsCount + unitProofCount
      if (newProofsCount > maxProofsPerAggregation) {
        AggregationTrigger(
          aggregationTriggerType = AggregationTriggerType.PROOF_LIMIT,
          aggregation = inFlightAggregation!!.aggregation,
        )
      } else if (newProofsCount == maxProofsPerAggregation) {
        AggregationTrigger(
          aggregationTriggerType = AggregationTriggerType.PROOF_LIMIT,
          aggregation =
          AggregationInterval(
            inFlightAggregation!!.aggregation.startBlockNumber,
            unit.endBlockNumber,
          ),
        )
      } else {
        null
      }
    } else {
      if (unitProofCount == maxProofsPerAggregation) {
        AggregationTrigger(
          aggregationTriggerType = AggregationTriggerType.PROOF_LIMIT,
          aggregation =
          AggregationInterval(
            unit.startBlockNumber,
            unit.endBlockNumber,
          ),
        )
      } else {
        null
      }
    }
  }

  @Synchronized
  override fun newBlob(unit: AggregationUnit) {
    val unitProofCount = unit.proofsCount
    if (unitProofCount > maxProofsPerAggregation) {
      throw IllegalArgumentException(
        "Number of proofs in one blob exceed the aggregation proof limit. " +
          "blob = $unit",
      )
    }
    val newProofsCount = (inFlightAggregation?.proofsCount ?: 0u) + unitProofCount
    if (newProofsCount > maxProofsPerAggregation) {
      throw IllegalStateException("Proof count already overflowed, should have been reset before this new blob")
    } else {
      inFlightAggregation =
        InFlightAggregation(
          proofsCount = newProofsCount,
          aggregation =
          AggregationInterval(
            inFlightAggregation?.aggregation?.startBlockNumber ?: unit.startBlockNumber,
            unit.endBlockNumber,
          ),
        )
    }
  }

  @Synchronized
  override fun reset() {
    inFlightAggregation = null
  }
}
