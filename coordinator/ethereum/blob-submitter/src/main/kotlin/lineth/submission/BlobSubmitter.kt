package lineth.submission

import linea.domain.BlobData
import linea.domain.BlobRecord
import linea.domain.BlobSubmittedEvent
import linea.domain.BlockInterval
import linea.domain.CommonDomainFunctions
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.function.Consumer
import kotlin.time.Instant

interface BlobSubmitter {
  fun submitBlobs(blobsChunks: List<List<BlobRecord>>): SafeFuture<List<String>>

  fun submitBlobCall(blobRecords: List<BlobRecord>): SafeFuture<*>
}

interface BlobSubmitterV2 {
  /**
   * Submits [blobs] in stream order and returns the hashes of the transactions sent. An implementation may hold back
   * trailing blobs, to submit them on a later call packed with the blobs after them.
   */
  fun submitBlobs(blobs: List<BlobToSubmit>): SafeFuture<List<String>>

  /** eth_calls the first transaction that [submitBlobs] would send for [blobs]. */
  fun submitBlobCall(blobs: List<BlobToSubmit>): SafeFuture<*>
}

/**
 * A blob of a RISC-V rollup to submit, with the block interval and timestamps of that rollup.
 * A blob shared by two rollups belongs to the earlier one, the one it ends.
 *
 * @property endsRollup whether this is the rollup's last blob: once submitted, the rollup's blobs are all on L1.
 * @property endsAggregation whether this blob ends an aggregation. Its data rolling hash is the aggregation's
 * `endDataRollingHash`, which must be stored on L1 to finalize: the contract only stores the data rolling hash of a
 * transaction's last blob, so a transaction must not include blobs after this one.
 */
data class BlobToSubmit(
  val blobData: BlobData,
  override val startBlockNumber: ULong,
  override val endBlockNumber: ULong,
  val startBlockTimestamp: Instant,
  val endBlockTimestamp: Instant,
  val endsRollup: Boolean,
  val endsAggregation: Boolean,
) : BlockInterval {
  init {
    require(!endsAggregation || endsRollup) {
      "a blob that ends an aggregation must also end its rollup: rollup=${intervalString()}"
    }
  }
}

/**
 * Splits [blobs] into the blobs of each transaction: in stream order, with at most [maxBlobsPerTransaction] blobs,
 * and never including blobs after one that ends an aggregation.
 */
fun groupIntoTransactions(blobs: List<BlobToSubmit>, maxBlobsPerTransaction: Int): List<List<BlobToSubmit>> {
  require(maxBlobsPerTransaction > 0) { "maxBlobsPerTransaction=$maxBlobsPerTransaction must be greater than 0" }
  val transactions = mutableListOf<List<BlobToSubmit>>()
  var current = mutableListOf<BlobToSubmit>()
  for (blob in blobs) {
    current += blob
    if (current.size == maxBlobsPerTransaction || blob.endsAggregation) {
      transactions += current
      current = mutableListOf()
    }
  }
  if (current.isNotEmpty()) {
    transactions += current
  }
  return transactions
}

/** Emits an event for the last rollup whose blobs are all submitted with [txBlobs], if any. */
internal fun emitBlobSubmittedEvent(
  txBlobs: List<BlobToSubmit>,
  blobSubmittedEventConsumer: Consumer<BlobSubmittedEvent>,
  submissionTimestamp: Instant,
) {
  txBlobs.lastOrNull { it.endsRollup }?.let { lastRollupBlob ->
    blobSubmittedEventConsumer.accept(
      BlobSubmittedEvent(
        endBlockNumber = lastRollupBlob.endBlockNumber,
        endBlockTimestamp = lastRollupBlob.endBlockTimestamp,
        submissionTimestamp = submissionTimestamp,
      ),
    )
  }
}

/** The blocks of the rollups that [txBlobs] belong to. */
internal fun rollupsIntervalString(txBlobs: List<BlobToSubmit>): String =
  CommonDomainFunctions.blockIntervalString(txBlobs.first().startBlockNumber, txBlobs.last().endBlockNumber)
