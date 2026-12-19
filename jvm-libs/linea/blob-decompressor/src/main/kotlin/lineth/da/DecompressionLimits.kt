package lineth.da

/**
 * The content a decompressor accepts, as declared by the frames before they are decompressed: [maxFrameContentBytes]
 * bounds one frame and [maxDecompressedBytes] bounds the frames of one call together. Each is from 1 to [Int.MAX_VALUE],
 * the largest array the JVM holds: a block lies within one frame's content and takes at least one byte of the call's,
 * so every block and the block count of a result fit an array.
 */
data class DecompressionLimits(
  val maxFrameContentBytes: Long = 1L shl 26,
  val maxDecompressedBytes: Long = 1L shl 29,
) {
  init {
    mapOf("maxFrameContentBytes" to maxFrameContentBytes, "maxDecompressedBytes" to maxDecompressedBytes)
      .forEach { (name, limit) ->
        if (limit !in 1..Int.MAX_VALUE.toLong()) {
          throw DaDecompressorException(
            DaDecompressorErrorType.INVALID_ARGUMENT,
            "$name has to be from 1 to ${Int.MAX_VALUE}, got $limit",
          )
        }
      }
  }
}
