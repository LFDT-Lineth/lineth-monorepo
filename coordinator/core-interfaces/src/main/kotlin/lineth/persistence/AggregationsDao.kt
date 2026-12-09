package lineth.persistence

import linea.clients.RollupAggregationProofResponseV1
import linea.domain.AggregationG
import linea.domain.AggregationV2
import linea.domain.BlobAndBatchCounters
import linea.domain.ProofToFinalize
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

interface AggregationsDaoG<T> {
  fun saveNewAggregation(aggregation: AggregationG<T>): SafeFuture<Unit>

  fun getProofsToFinalize(
    fromBlockNumber: Long,
    finalEndBlockCreatedBefore: Instant,
    maximumNumberOfProofs: Int,
  ): SafeFuture<List<T>>

  fun findHighestConsecutiveEndBlockNumber(fromBlockNumber: Long? = null): SafeFuture<Long?>

  fun findAggregationProofByEndBlockNumber(endBlockNumber: Long): SafeFuture<T?>

  fun deleteAggregationsUpToEndBlockNumber(endBlockNumberInclusive: Long): SafeFuture<Int>

  fun deleteAggregationsAfterBlockNumber(startingBlockNumberInclusive: Long): SafeFuture<Int>
}

interface AggregationsDao : AggregationsDaoG<ProofToFinalize> {
  /**
   * This method should:
   *    1. Get block number of the last aggregation in `PROVING` or `PROVEN` status. Let's call it
   *    "last_aggregated_block_number"
   *    2. Get all consecutive blobs starting from last_aggregated_block_number, but no more than a defined limit
   *    This logic will be similar to the existing `PostgresBatchesRepository.getConsecutiveBatchesFromBlockNumber`
   *    3. Join this information to the batches table and get all the execution proofs for the same block range.
   *    We also only want consecutive execution proofs here, same as for blobs. Consecutive takes priority i.e:
   *    If there are compression proofs available in the blobs table for range [1, 100] and execution is proven for:
   *    [1, 50], [52, 101] (execution for 51 is not proven yet), then we want to return range [1, 50] for both
   *    compression and execution proofs
   *    4. Enrich blobs data with:
   *      * the number of conflated batches per blob
   *      * firstBlockTimestamp
   *      * lastBlockTimestamp
   *      * Not sure yet about blockMetaData, we'll revisit it later
   */

  /**
   * Find all PROVEN consecutive blobs and makes sure all correspondent batches are proven as well.
   * If multiple batches/blobs with different versions are proven, selects the most recent version.
   */
  fun findConsecutiveProvenBlobs(fromBlockNumber: Long): SafeFuture<List<BlobAndBatchCounters>>
}

interface AggregationsDaoV2 : AggregationsDaoG<RollupAggregationProofResponseV1> {
  /**
   * Same aggregations as [getProofsToFinalize], with their records, e.g. [AggregationV2.startBlockTimestamp],
   * rather than only their proofs.
   */
  fun getAggregationsToFinalize(
    fromBlockNumber: Long,
    finalEndBlockCreatedBefore: Instant,
    maximumNumberOfProofs: Int,
  ): SafeFuture<List<AggregationV2>>
}
