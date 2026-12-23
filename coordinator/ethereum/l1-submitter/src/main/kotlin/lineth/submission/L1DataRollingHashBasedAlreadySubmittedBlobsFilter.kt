package lineth.submission

import linea.contract.l1.LinethSmartContractClientReadOnly
import linea.domain.BlobData
import net.consensys.linea.async.AsyncFilter
import tech.pegasys.teku.infrastructure.async.SafeFuture

class L1DataRollingHashBasedAlreadySubmittedBlobsFilter(
  private val linethSmartContractClientReadOnly: LinethSmartContractClientReadOnly,
) : AsyncFilter<BlobData> {

  /**
   * Filters out blobs that have already been submitted to the smart contract.
   * Blobs are expected to be chained by rolling hash, in stream order.
   * The smart contract stores the data rolling hash only of the last blob in a transaction:
   * tx with multiple blobs: b1, b2, b3 -> dataRollingHashExists(b3.dataRollingHash) = true
   *
   * So every blob up to the last one whose data rolling hash is found on L1 is filtered out:
   * if blobs=[b1, b2, b3, b4, b5, b6] and b3 is found, the result will be [b4, b5, b6]
   */
  override fun invoke(items: List<BlobData>): SafeFuture<List<BlobData>> {
    val submittedBlobIndexFutures = items.mapIndexed { index, blobData ->
      linethSmartContractClientReadOnly
        .dataRollingHashExists(dataRollingHash = blobData.dataRollingHash)
        .thenApply { isSubmittedOnL1 -> if (isSubmittedOnL1) index else null }
    }

    return SafeFuture.collectAll(submittedBlobIndexFutures.stream())
      .thenApply { submittedBlobIndexes ->
        submittedBlobIndexes.filterNotNull().maxOrNull()
          ?.let { highestSubmittedBlobIndex -> items.drop(highestSubmittedBlobIndex + 1) }
          ?: items
      }
  }
}
