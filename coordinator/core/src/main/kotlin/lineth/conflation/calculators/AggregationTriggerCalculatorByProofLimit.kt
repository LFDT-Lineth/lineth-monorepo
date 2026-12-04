package lineth.conflation.calculators

import linea.domain.AggregationUnit
import linea.domain.BlobsToAggregate

class AggregationTriggerCalculatorByProofLimit(private val maxProofsPerAggregation: UInt) :
  SyncAggregationTriggerCalculator<AggregationUnit> {
  data class InFlightAggregation(
    val proofsCount: UInt,
    val blobsToAggregate: BlobsToAggregate,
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
          aggregation = inFlightAggregation!!.blobsToAggregate,
        )
      } else if (newProofsCount == maxProofsPerAggregation) {
        AggregationTrigger(
          aggregationTriggerType = AggregationTriggerType.PROOF_LIMIT,
          aggregation =
          BlobsToAggregate(
            inFlightAggregation!!.blobsToAggregate.startBlockNumber,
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
          BlobsToAggregate(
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
          blobsToAggregate =
          BlobsToAggregate(
            inFlightAggregation?.blobsToAggregate?.startBlockNumber ?: unit.startBlockNumber,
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
