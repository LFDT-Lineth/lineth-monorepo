package lineth.conflation.calculators

import linea.domain.AggregationUnit
import linea.domain.BlobsToAggregate

class AggregationTriggerCalculatorByBlobLimit(private val maxBlobsPerAggregation: UInt) :
  SyncAggregationTriggerCalculator<AggregationUnit> {
  data class InFlightAggregation(
    val blobsCount: UInt,
    val blobsToAggregate: BlobsToAggregate,
  )

  private var inFlightAggregation: InFlightAggregation? = null

  private fun willReachBlobLimitWithOneMoreBlob(): Boolean {
    val blobCount = (inFlightAggregation?.blobsCount ?: 0u) + 1u
    return blobCount >= maxBlobsPerAggregation
  }

  @Synchronized
  override fun checkAggregationTrigger(unit: AggregationUnit): AggregationTrigger? {
    return if (willReachBlobLimitWithOneMoreBlob()) {
      AggregationTrigger(
        aggregationTriggerType = AggregationTriggerType.BLOB_LIMIT,
        aggregation =
        BlobsToAggregate(
          inFlightAggregation?.blobsToAggregate?.startBlockNumber
            ?: unit.startBlockNumber,
          unit.endBlockNumber,
        ),
      )
    } else {
      null
    }
  }

  @Synchronized
  override fun newBlob(unit: AggregationUnit) {
    val blobCount = (inFlightAggregation?.blobsCount ?: 0u) + 1u
    if (willReachBlobLimitWithOneMoreBlob()) {
      throw IllegalArgumentException(
        "Aggregation blob limit overflow: maxBlobsPerAggregation=$maxBlobsPerAggregation " +
          "blobsCount=$blobCount " +
          "blob=${unit.intervalString()}",
      )
    }
    inFlightAggregation =
      InFlightAggregation(
        blobsCount = blobCount,
        blobsToAggregate =
        BlobsToAggregate(
          inFlightAggregation?.blobsToAggregate?.startBlockNumber
            ?: unit.startBlockNumber,
          unit.endBlockNumber,
        ),
      )
  }

  @Synchronized
  override fun reset() {
    inFlightAggregation = null
  }
}
