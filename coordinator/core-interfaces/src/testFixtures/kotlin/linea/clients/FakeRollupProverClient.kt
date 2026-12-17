package linea.clients

import linea.domain.BlockIntervalProofIndex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.nio.ByteBuffer
import java.util.concurrent.CopyOnWriteArrayList

/**
 * In-memory [RollupProverClientV1]. Submitted requests are recorded in [requests];
 * [responseProvider] decides whether a proof is ready (null = not ready yet).
 */
class FakeRollupProverClient(
  var responseProvider: (BlockIntervalProofIndex) -> RollupProofResponseV1? = ::dummyRollupProofResponse,
) : RollupProverClientV1 {
  val requests: MutableList<RollupProofRequestV1> = CopyOnWriteArrayList()

  override fun getProofIndex(proofRequest: RollupProofRequestV1): BlockIntervalProofIndex {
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

  override fun createProofRequest(proofRequest: RollupProofRequestV1): SafeFuture<BlockIntervalProofIndex> {
    requests.add(proofRequest)
    return SafeFuture.completedFuture(getProofIndex(proofRequest))
  }

  override fun findProofResponse(proofIndex: BlockIntervalProofIndex): SafeFuture<RollupProofResponseV1?> {
    return SafeFuture.completedFuture(responseProvider(proofIndex))
  }

  override fun isProofAlreadyDone(proofIndex: BlockIntervalProofIndex): SafeFuture<Boolean> {
    return findProofResponse(proofIndex).thenApply { it != null }
  }

  override fun requestProof(proofRequest: RollupProofRequestV1): SafeFuture<RollupProofResponseV1> {
    return createProofRequest(proofRequest).thenApply { requireNotNull(responseProvider(it)) }
  }

  override fun removeRequests(startBlockNumberGte: Long?): SafeFuture<Unit> {
    requests.removeIf { startBlockNumberGte == null || it.startBlockNumber.toLong() >= startBlockNumberGte }
    return SafeFuture.completedFuture(Unit)
  }
}

/** A rollup proof response for [proofIndex]. Its [RollupProofResponseV1.guestOutput] is opaque filler. */
fun dummyRollupProofResponse(proofIndex: BlockIntervalProofIndex): RollupProofResponseV1 =
  RollupProofResponseV1(
    startBlockNumber = proofIndex.startBlockNumber,
    proof = byteArrayOf(0x01),
    guestOutput = byteArrayOf(0x02),
    programVk = ByteArray(32),
  )
