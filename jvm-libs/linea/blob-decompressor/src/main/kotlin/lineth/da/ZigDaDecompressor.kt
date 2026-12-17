package lineth.da

import linea.jvm.NativeHandle
import linea.jvm.getBytes
import linea.jvm.offsetOf
import linea.jvm.putBytes
import java.lang.foreign.Arena
import java.lang.foreign.MemorySegment
import java.lang.foreign.ValueLayout.ADDRESS
import java.lang.foreign.ValueLayout.JAVA_LONG

private fun closed(cause: Throwable?) = DaDecompressorException(
  DaDecompressorErrorType.INVALID_ARGUMENT,
  "closed",
  cause,
)

/**
 * A `lineth_da_decompressor` behind a [NativeHandle]: closing the handle frees the native decompressor. Its methods are
 * synchronized: calls from several threads run one at a time.
 */
internal class ZigDaDecompressor(
  override val version: DaCodecVersion,
  private val library: LinethDaDecompressorLibrary,
  dictionary: ByteArray,
  limits: DecompressionLimits,
) : DaDecompressor {
  private val handle = NativeHandle({ create(dictionary, limits) }, library::decompressorFree, ::closed)

  private fun create(dictionary: ByteArray, limits: DecompressionLimits): MemorySegment =
    Arena.ofConfined().use { call ->
      val dictionaryCopy = call.allocate(dictionary.size.toLong())
      dictionaryCopy.putBytes(0, dictionary)
      val out = call.allocate(ADDRESS)
      library.decompressorNew(
        call,
        dictionaryCopy,
        dictionary.size.toLong(),
        limits.maxFrameContentBytes,
        limits.maxDecompressedBytes,
        out,
      )
      out.get(ADDRESS, 0)
    }

  @Synchronized
  override fun decompress(
    blobs: List<ByteArray>,
    parentSharedBlobCarryOverTailBytes: UInt,
    finalSharedBlobCarryOverTailBytes: UInt,
  ): List<ByteArray> = handle.whileOpen { decompressor ->
    blobs.forEachIndexed { index, blob ->
      if (blob.size != DaConstants.BLOB_BYTES) {
        throw DaDecompressorException(
          DaDecompressorErrorType.INVALID_ARGUMENT,
          "blob $index must be ${DaConstants.BLOB_BYTES} bytes, got ${blob.size}",
        )
      }
    }
    Arena.ofConfined().use { call ->
      val packed = call.allocate(blobs.size.toLong() * DaConstants.BLOB_BYTES)
      blobs.forEachIndexed { index, blob -> packed.putBytes(index.toLong() * DaConstants.BLOB_BYTES, blob) }
      val layout = DecompressorNativeLayouts.decompressed
      val out = call.allocate(layout)
      try {
        library.decompress(
          call,
          decompressor,
          packed,
          blobs.size.toLong(),
          parentSharedBlobCarryOverTailBytes.toInt(),
          finalSharedBlobCarryOverTailBytes.toInt(),
          out,
        )
        readBlocks(out)
      } finally {
        library.decompressedFree(out)
      }
    }
  }

  private fun readBlocks(decompressed: MemorySegment): List<ByteArray> {
    val layout = DecompressorNativeLayouts.decompressed
    val blockCount = decompressed.get(JAVA_LONG, layout.offsetOf("block_count"))
    val rlps = decompressed.get(ADDRESS, layout.offsetOf("block_rlps"))
      .reinterpret(decompressed.get(JAVA_LONG, layout.offsetOf("block_rlps_len")))
    val lens = decompressed.get(ADDRESS, layout.offsetOf("block_rlp_lens"))
      .reinterpret(blockCount * JAVA_LONG.byteSize())
    var offset = 0L
    return List(Math.toIntExact(blockCount)) { index ->
      val len = Math.toIntExact(lens.getAtIndex(JAVA_LONG, index.toLong()))
      rlps.getBytes(offset, len).also { offset += len }
    }
  }

  @Synchronized
  override fun close() = handle.close()
}
