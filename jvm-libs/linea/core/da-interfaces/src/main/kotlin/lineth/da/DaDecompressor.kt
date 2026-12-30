package lineth.da

/**
 * Reads the RISC-V DA stream back, with one codec version.
 *
 * [decompress] and [close] may be called from any thread; calls on one decompressor run one at a time.
 */
interface DaDecompressor : AutoCloseable {
  val version: DaCodecVersion

  /**
   * Decompresses the segments that the consecutive packed [blobs] carry ([DaConstants.BLOB_BYTES] each, sealed by a
   * [DaStream] of the same [version]). The segments start at the last [parentSharedBlobCarryOverTailBytes] payload
   * bytes of the first blob and end [finalSharedBlobCarryOverTailBytes] before the end of the last blob's payload, the
   * [SegmentEnd.unusedTailBytes] of the ends of the range, and tile that range exactly.
   *
   * Any input yields blocks or a [DaDecompressorException]. A result guarantees the format: canonical blob packing,
   * segments that tile the range, frames in the DA form, and every payload one RLP list of one or more RLP lists. The
   * fields and transactions of each block are bytes as the payload holds them, passed on unchecked. The caller checks
   * the blobs against their KZG commitments or versioned hashes and takes both tails from a finalized rollup, whose
   * proof attests that the blocks are the chain's.
   *
   * @return one element per block, in order, each an RLP list as the payload holds it. For a stream a [DaStream]
   *   sealed it is `[timestamp, blockHash, prevRandao, [transaction…], [from…]]`, where a transaction is as the
   *   compressor kept it, without signature and chain ID, and `from` is its sender.
   */
  fun decompress(
    blobs: List<ByteArray>,
    parentSharedBlobCarryOverTailBytes: UInt = 0u,
    finalSharedBlobCarryOverTailBytes: UInt = 0u,
  ): List<ByteArray>
}

/** Creates [DaDecompressor]s. */
fun interface DaDecompressorFactory {
  fun create(version: DaCodecVersion): DaDecompressor
}

enum class DaDecompressorErrorType {
  INVALID_ARGUMENT,
  INVALID_DICTIONARY,

  /** The blobs break the format of the DA stream over the given range: the packing, a segment, a frame or a payload. */
  INVALID_STREAM,
  OUT_OF_MEMORY,

  /** A frame, or the frames of the range together, declare more content than the decompressor's limits. */
  LIMIT_EXCEEDED,

  /** A failure of the binding itself: a library that fails to load, speaks another ABI, or returns an unknown status. */
  INTERNAL,
}

class DaDecompressorException(
  val errorType: DaDecompressorErrorType,
  message: String,
  cause: Throwable? = null,
) : RuntimeException("$errorType: $message", cause)
