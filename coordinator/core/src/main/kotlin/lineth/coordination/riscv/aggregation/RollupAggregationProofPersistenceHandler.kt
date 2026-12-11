package lineth.coordination.riscv.aggregation

import linea.clients.RollupAggregationProofResponseV1
import linea.domain.AggregationV2
import lineth.persistence.AggregationsRepositoryV2
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * Persists each rollup aggregation proof as the aggregation the coordinator requested, once it checked the proof
 * covers exactly the requested blocks. The rest of the proof's public inputs is not checked here: the
 * rollup-aggregation guest and L1 finalization enforce it.
 */
class RollupAggregationProofPersistenceHandler(
  private val aggregationsRepository: AggregationsRepositoryV2,
) : RollupAggregationProofHandler {
  override fun acceptNewAggregationProof(
    proof: RollupAggregationProofResponseV1,
    context: RollupAggregationProofPoller.ProofContext,
  ): SafeFuture<*> {
    val requested = context.proofIndex
    if (proof.startBlockNumber != requested.startBlockNumber || proof.endBlockNumber != requested.endBlockNumber) {
      return SafeFuture.failedFuture<Unit>(
        IllegalStateException(
          "rollup aggregation proof does not cover the requested blocks: " +
            "requested=${requested.intervalString()} proven=${proof.intervalString()}",
        ),
      )
    }
    return aggregationsRepository.saveNewAggregation(
      AggregationV2(
        startBlockNumber = requested.startBlockNumber,
        endBlockNumber = requested.endBlockNumber,
        startBlockTimestamp = requested.startBlockTimestamp,
        batchCount = context.batchesCount.toULong(),
        aggregationProof = proof,
      ),
    )
  }
}
