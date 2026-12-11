package lineth.da

import linea.jvm.NativeHandle
import linea.jvm.offsetOf
import linea.jvm.putBytes
import java.lang.foreign.Arena
import java.lang.foreign.MemorySegment
import java.lang.foreign.ValueLayout.ADDRESS
import java.lang.foreign.ValueLayout.JAVA_BYTE
import java.lang.foreign.ValueLayout.JAVA_LONG
import java.util.concurrent.locks.ReentrantReadWriteLock
import kotlin.concurrent.read
import kotlin.concurrent.write

/**
 * A `lineth_da_compressor` behind a [NativeHandle]: closing the handle frees the native compressor.
 *
 * [compress] runs on any number of threads at once, as the library allows; [close] waits for the calls in flight,
 * then frees, and a repeated or concurrent [close] is a no-op.
 */
internal class ZigDaCompressor(
  override val version: DaCodecVersion,
  private val library: LinethDaLibrary,
  dictionary: ByteArray,
  chainId: ULong,
) : DaCompressor {
  private val lifecycle = ReentrantReadWriteLock()
  private val handle = NativeHandle({ create(dictionary, chainId) }, library::compressorFree, ::closed)

  private fun create(dictionary: ByteArray, chainId: ULong): MemorySegment =
    Arena.ofConfined().use { call ->
      val dictionaryCopy = call.allocate(dictionary.size.toLong())
      dictionaryCopy.putBytes(0, dictionary)
      val out = call.allocate(ADDRESS)
      library.compressorNew(call, dictionaryCopy, dictionary.size.toLong(), chainId.toLong(), out)
      out.get(ADDRESS, 0)
    }

  override fun compress(blockRlps: List<ByteArray>): ByteArray = lifecycle.read {
    handle.whileOpen { compressLocked(it, blockRlps) }
  }

  private fun compressLocked(address: MemorySegment, blockRlps: List<ByteArray>): ByteArray =
    Arena.ofConfined().use { call ->
      val inputs = call.allocate(NativeLayouts.bytes, blockRlps.size.toLong())
      val inputSize = NativeLayouts.bytes.byteSize()
      blockRlps.forEachIndexed { index, rlp ->
        val copy = call.allocate(rlp.size.toLong())
        copy.putBytes(0, rlp)
        inputs.set(ADDRESS, index * inputSize + NativeLayouts.bytes.offsetOf("ptr"), copy)
        inputs.set(JAVA_LONG, index * inputSize + NativeLayouts.bytes.offsetOf("len"), rlp.size.toLong())
      }
      val out = call.allocate(NativeLayouts.compressed)
      try {
        library.compress(call, address, inputs, blockRlps.size.toLong(), out)
        val frameLen = out.get(JAVA_LONG, NativeLayouts.compressed.offsetOf("frame_len"))
        out.get(ADDRESS, NativeLayouts.compressed.offsetOf("frame"))
          .reinterpret(frameLen)
          .toArray(JAVA_BYTE)
      } finally {
        library.compressedFree(out)
      }
    }

  override fun close() = lifecycle.write { handle.close() }
}
