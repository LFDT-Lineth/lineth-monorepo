package lineth.da

/**
 * Reads the RISC-V DA stream back, with one codec version.
 *
 * Not thread-safe: [decompress] must be confined to one thread.
 */
interface DaDecompressor : AutoCloseable {
  val version: DaCodecVersion

  /**
   * Decompresses the segments that the consecutive packed [blobs] carry ([DaConstants.BLOB_BYTES] each, sealed by a
   * [DaStream] of the same [version]). The segments start at the last [parentSharedBlobCarryOverTailBytes] payload
   * bytes of the first blob and end [finalSharedBlobCarryOverTailBytes] before the end of the last blob's payload, the
   * [SegmentEnd.unusedTailBytes] of the ends of the range, and tile that range exactly.
   *
   * @return the blocks of every conflation, in order, one element per block: the RLP
   *   `[timestamp, blockHash, prevRandao, [transaction…], [from…]]`, where a transaction is as the compressor kept it,
   *   without signature and chain ID, and `from` is its sender.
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

  /** A failure of the binding itself: a library that fails to load, speaks another ABI, or returns an unknown status. */
  INTERNAL,
}

class DaDecompressorException(
  val errorType: DaDecompressorErrorType,
  message: String,
  cause: Throwable? = null,
) : RuntimeException("$errorType: $message", cause)
