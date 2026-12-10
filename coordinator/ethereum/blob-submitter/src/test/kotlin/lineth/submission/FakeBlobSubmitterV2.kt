package lineth.submission

import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.kotlin.encodeHex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.random.Random

/**
 * [BlobSubmitterV2] that records its calls and, like the contract, stores the data rolling hash of each transaction's
 * last blob in [contract], so a later [L1DataRollingHashBasedAlreadySubmittedBlobsFilter] sees the submitted blobs.
 */
class FakeBlobSubmitterV2(
  private val contract: FakeLinethRollupSmartContractClientReadOnly,
  private val targetBlobsPerTransaction: UInt,
) : BlobSubmitterV2 {
  val ethCalls: MutableList<List<BlobToSubmit>> = CopyOnWriteArrayList()
  val submissions: MutableList<List<BlobToSubmit>> = CopyOnWriteArrayList()

  @Volatile
  var ethCallError: Throwable? = null

  override fun submitBlobs(blobs: List<BlobToSubmit>): SafeFuture<List<String>> {
    submissions += blobs
    val txHashes = groupIntoTransactions(blobs, targetBlobsPerTransaction.toInt()).map { txBlobs ->
      contract.storeDataRollingHash(txBlobs.last().blobData.dataRollingHash)
      Random.nextBytes(32).encodeHex()
    }
    return SafeFuture.completedFuture(txHashes)
  }

  override fun submitBlobCall(blobs: List<BlobToSubmit>): SafeFuture<*> {
    ethCalls += blobs
    return ethCallError?.let { SafeFuture.failedFuture<Unit>(it) } ?: SafeFuture.completedFuture(Unit)
  }
}
