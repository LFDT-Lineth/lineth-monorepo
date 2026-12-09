package linea.clients

import linea.domain.BlockIntervalProofIndex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.nio.ByteBuffer
import java.util.concurrent.CopyOnWriteArrayList

/**
 * In-memory [RollupAggregationProverClientV1]. Submitted requests are recorded in [requests];
 * [responseProvider] decides whether a proof is ready (null = not ready yet).
 */
class FakeRollupAggregationProverClient(
  var responseProvider: (BlockIntervalProofIndex) -> RollupAggregationProofResponseV1? =
    ::dummyRollupAggregationProofResponse,
) : RollupAggregationProverClientV1 {
  val requests: MutableList<RollupAggregationProofRequestV1> = CopyOnWriteArrayList()

  override fun getProofIndex(proofRequest: RollupAggregationProofRequestV1): BlockIntervalProofIndex {
    return BlockIntervalProofIndex(
      startBlockNumber = proofRequest.startBlockNumber,
      endBlockNumber = proofRequest.endBlockNumber,
      startBlockTimestamp = proofRequest.startBlockTimestamp,
      hash = ByteBuffer.allocate(32)
        .putLong(proofRequest.startBlockNumber.toLong())
        .putLong(proofRequest.endBlockNumber.toLong())
        .array(),
    )
  }

  override fun createProofRequest(proofRequest: RollupAggregationProofRequestV1): SafeFuture<BlockIntervalProofIndex> {
    requests.add(proofRequest)
    return SafeFuture.completedFuture(getProofIndex(proofRequest))
  }

  override fun findProofResponse(proofIndex: BlockIntervalProofIndex): SafeFuture<RollupAggregationProofResponseV1?> {
    return SafeFuture.completedFuture(responseProvider(proofIndex))
  }

  override fun isProofAlreadyDone(proofIndex: BlockIntervalProofIndex): SafeFuture<Boolean> {
    return findProofResponse(proofIndex).thenApply { it != null }
  }

  override fun requestProof(
    proofRequest: RollupAggregationProofRequestV1,
  ): SafeFuture<RollupAggregationProofResponseV1> {
    return createProofRequest(proofRequest).thenApply { requireNotNull(responseProvider(it)) }
  }

  override fun removeRequests(startBlockNumberGte: Long?): SafeFuture<Unit> {
    requests.removeIf { startBlockNumberGte == null || it.startBlockNumber.toLong() >= startBlockNumberGte }
    return SafeFuture.completedFuture(Unit)
  }
}

/** A rollup aggregation proof response covering exactly [proofIndex]'s blocks. */
fun dummyRollupAggregationProofResponse(proofIndex: BlockIntervalProofIndex): RollupAggregationProofResponseV1 =
  createRollupAggregationProofResponseV1(
    startBlockNumber = proofIndex.startBlockNumber,
    endBlockNumber = proofIndex.endBlockNumber,
    startBlockTime = proofIndex.startBlockTimestamp,
  )
