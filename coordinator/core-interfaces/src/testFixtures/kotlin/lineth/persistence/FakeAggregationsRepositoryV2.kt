package lineth.persistence

import linea.clients.RollupAggregationProofResponseV1
import linea.domain.AggregationG
import linea.error.DuplicatedRecordException
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.ConcurrentSkipListMap
import kotlin.time.Instant

/** In-memory [AggregationsRepositoryV2], keyed by start block. Saving an aggregation already stored fails. */
class FakeAggregationsRepositoryV2 : AggregationsRepositoryV2 {
  val aggregations = ConcurrentSkipListMap<ULong, AggregationG<RollupAggregationProofResponseV1>>()

  override fun saveNewAggregation(aggregation: AggregationG<RollupAggregationProofResponseV1>): SafeFuture<Unit> {
    if (aggregations.putIfAbsent(aggregation.startBlockNumber, aggregation) != null) {
      return SafeFuture.failedFuture(DuplicatedRecordException("aggregation=${aggregation.intervalString()}"))
    }
    return SafeFuture.completedFuture(Unit)
  }

  private fun consecutiveRun(fromBlockNumber: ULong): List<AggregationG<RollupAggregationProofResponseV1>> =
    generateSequence(aggregations[fromBlockNumber]) { aggregations[it.endBlockNumber + 1UL] }.toList()

  override fun getProofsToFinalize(
    fromBlockNumber: Long,
    finalEndBlockCreatedBefore: Instant,
    maximumNumberOfProofs: Int,
  ): SafeFuture<List<RollupAggregationProofResponseV1>> =
    getAggregationsToFinalize(fromBlockNumber, finalEndBlockCreatedBefore, maximumNumberOfProofs)
      .thenApply { aggregations -> aggregations.mapNotNull { it.aggregationProof } }

  /**
   * As [lineth.persistence.conflation.PostgresAggregationsDaoG]: an aggregation ending at exactly
   * [finalEndBlockCreatedBefore] is included. One without a proof is skipped.
   */
  override fun getAggregationsToFinalize(
    fromBlockNumber: Long,
    finalEndBlockCreatedBefore: Instant,
    maximumNumberOfProofs: Int,
  ): SafeFuture<List<AggregationG<RollupAggregationProofResponseV1>>> =
    SafeFuture.completedFuture(
      consecutiveRun(fromBlockNumber.toULong())
        .filter { aggregation ->
          aggregation.aggregationProof?.let { it.publicInputs.endBlockTimestamp <= finalEndBlockCreatedBefore } ?: false
        }
        .take(maximumNumberOfProofs),
    )

  override fun findHighestConsecutiveEndBlockNumber(fromBlockNumber: Long?): SafeFuture<Long?> {
    val from = fromBlockNumber?.toULong() ?: aggregations.firstEntry()?.key
    return SafeFuture.completedFuture(from?.let { consecutiveRun(it).lastOrNull()?.endBlockNumber?.toLong() })
  }

  override fun findAggregationProofByEndBlockNumber(
    endBlockNumber: Long,
  ): SafeFuture<RollupAggregationProofResponseV1?> =
    SafeFuture.completedFuture(
      aggregations.values.firstOrNull { it.endBlockNumber == endBlockNumber.toULong() }?.aggregationProof,
    )

  override fun deleteAggregationsUpToEndBlockNumber(endBlockNumberInclusive: Long): SafeFuture<Int> {
    val deleted = aggregations.values.filter { it.endBlockNumber <= endBlockNumberInclusive.toULong() }
    deleted.forEach { aggregations.remove(it.startBlockNumber) }
    return SafeFuture.completedFuture(deleted.size)
  }

  override fun deleteAggregationsAfterBlockNumber(startingBlockNumberInclusive: Long): SafeFuture<Int> {
    val deleted = aggregations.tailMap(startingBlockNumberInclusive.toULong(), true).size
    aggregations.tailMap(startingBlockNumberInclusive.toULong(), true).clear()
    return SafeFuture.completedFuture(deleted)
  }
}
