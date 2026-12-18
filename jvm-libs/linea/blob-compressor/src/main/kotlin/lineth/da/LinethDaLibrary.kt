package lineth.da

import linea.jvm.NativeLibrary
import linea.jvm.StatusConvention
import java.lang.foreign.Arena
import java.lang.foreign.MemoryLayout
import java.lang.foreign.MemorySegment
import java.lang.foreign.StructLayout
import java.lang.foreign.ValueLayout.ADDRESS
import java.lang.foreign.ValueLayout.JAVA_BYTE
import java.lang.foreign.ValueLayout.JAVA_INT
import java.lang.foreign.ValueLayout.JAVA_LONG
import java.nio.file.Path

/** The structs of `lineth_da.h`, laid out as the C compiler does. */
internal object NativeLayouts {
  private fun bytes(size: Long) = MemoryLayout.sequenceLayout(size, JAVA_BYTE)

  /** `lineth_da_bytes`: a borrowed byte range. */
  val bytes: StructLayout = MemoryLayout.structLayout(ADDRESS.withName("ptr"), JAVA_LONG.withName("len"))

  /** `lineth_da_compressed`. */
  val compressed: StructLayout = MemoryLayout.structLayout(ADDRESS.withName("frame"), JAVA_LONG.withName("frame_len"))

  /** `lineth_da_segment_end`. */
  val segmentEnd: StructLayout = MemoryLayout.structLayout(
    JAVA_LONG.withName("conflation_end_block"),
    JAVA_INT.withName("unused_tail_bytes"),
    MemoryLayout.paddingLayout(4),
  )

  /** `lineth_da_sealed_blob`. */
  val sealedBlob: StructLayout = MemoryLayout.structLayout(
    bytes(DaConstants.BLOB_BYTES.toLong()).withName("blob"),
    bytes(32).withName("chunk_hash"),
    bytes(DaConstants.KZG_POINT_BYTES.toLong()).withName("kzg_commitment"),
    bytes(DaConstants.KZG_POINT_BYTES.toLong()).withName("kzg_proof"),
    bytes(32).withName("prev_data_rolling_hash"),
    bytes(32).withName("data_rolling_hash"),
    JAVA_INT.withName("payload_bytes"),
    JAVA_INT.withName("segment_end_count"),
    ADDRESS.withName("segment_ends"),
  )

  /** `lineth_da_sealed_blobs`. */
  val sealedBlobs: StructLayout = MemoryLayout.structLayout(ADDRESS.withName("blobs"), JAVA_LONG.withName("count"))

  /** `lineth_da_stream_position`. */
  val streamPosition: StructLayout = MemoryLayout.structLayout(
    bytes(32).withName("data_rolling_hash"),
    bytes(32).withName("parent_blob_data_rolling_hash"),
    JAVA_INT.withName("shared_blob_carry_over_tail_bytes"),
    MemoryLayout.paddingLayout(4),
    ADDRESS.withName("shared_blob"),
  )
}

/** `lineth_da_status`: `OK` is 0, and the failures follow in the order of [DaStreamErrorType]. */
internal fun daStreamException(status: Int, message: String): DaStreamException {
  val type = DaStreamErrorType.entries.getOrNull(status - 1)
    ?: return DaStreamException(DaStreamErrorType.INTERNAL, "unknown status $status: $message")
  return DaStreamException(type, message)
}

internal fun closed(cause: Throwable?) = DaStreamException(DaStreamErrorType.INVALID_ARGUMENT, "closed", cause)

/**
 * One loaded `lineth_da` library: its symbols bound as downcall handles, after a check that it speaks the ABI this
 * binding is written for.
 */
internal class LinethDaLibrary private constructor(path: Path) {
  private val native = NativeLibrary(path) { message, cause ->
    DaStreamException(DaStreamErrorType.INTERNAL, message, cause)
  }

  private val compressorNewHandle =
    native.bind("lineth_da_compressor_new", JAVA_INT, ADDRESS, JAVA_LONG, JAVA_LONG, ADDRESS, ADDRESS, JAVA_LONG)
  private val compressorFreeHandle = native.bind("lineth_da_compressor_free", null, ADDRESS)
  private val compressHandle =
    native.bind("lineth_da_compress", JAVA_INT, ADDRESS, ADDRESS, JAVA_LONG, ADDRESS, ADDRESS, JAVA_LONG)
  private val compressedFreeHandle = native.bind("lineth_da_compressed_free", null, ADDRESS)
  private val streamOpenHandle = native.bind("lineth_da_stream_open", JAVA_INT, ADDRESS, ADDRESS, ADDRESS, JAVA_LONG)
  private val streamCloseHandle = native.bind("lineth_da_stream_close", null, ADDRESS)
  private val streamAppendHandle = native.bind(
    "lineth_da_stream_append",
    JAVA_INT,
    ADDRESS,
    ADDRESS,
    JAVA_LONG,
    JAVA_LONG,
    ADDRESS,
    ADDRESS,
    JAVA_LONG,
  )
  private val streamFlushHandle = native.bind("lineth_da_stream_flush", JAVA_INT, ADDRESS, ADDRESS, ADDRESS, JAVA_LONG)
  private val sealedBlobsFreeHandle = native.bind("lineth_da_sealed_blobs_free", null, ADDRESS)

  private val status = StatusConvention(::daStreamException)

  fun compressorNew(call: Arena, dictionary: MemorySegment, dictionaryLen: Long, chainId: Long, out: MemorySegment) =
    status.call(call) { message ->
      compressorNewHandle.invoke(dictionary, dictionaryLen, chainId, out, message, message.byteSize()) as Int
    }

  fun compressorFree(compressor: MemorySegment) {
    compressorFreeHandle.invoke(compressor)
  }

  fun compress(call: Arena, compressor: MemorySegment, blockRlps: MemorySegment, blockCount: Long, out: MemorySegment) =
    status.call(call) { message ->
      compressHandle.invoke(compressor, blockRlps, blockCount, out, message, message.byteSize()) as Int
    }

  fun compressedFree(compressed: MemorySegment) {
    compressedFreeHandle.invoke(compressed)
  }

  fun streamOpen(call: Arena, position: MemorySegment, out: MemorySegment) = status.call(call) { message ->
    streamOpenHandle.invoke(position, out, message, message.byteSize()) as Int
  }

  fun streamClose(stream: MemorySegment) {
    streamCloseHandle.invoke(stream)
  }

  fun streamAppend(
    call: Arena,
    stream: MemorySegment,
    frame: MemorySegment,
    frameLen: Long,
    conflationEndBlock: Long,
    out: MemorySegment,
  ) = status.call(call) { message ->
    streamAppendHandle.invoke(stream, frame, frameLen, conflationEndBlock, out, message, message.byteSize()) as Int
  }

  fun streamFlush(call: Arena, stream: MemorySegment, out: MemorySegment) = status.call(call) { message ->
    streamFlushHandle.invoke(stream, out, message, message.byteSize()) as Int
  }

  fun sealedBlobsFree(sealed: MemorySegment) {
    sealedBlobsFreeHandle.invoke(sealed)
  }

  /** The `LINETH_DA_ABI_VERSION` the library was built with. */
  fun abiVersion(): Int = native.abiVersion(ABI_VERSION_SYMBOL)

  companion object {
    /** The `LINETH_DA_ABI_VERSION` of the header this binding is written for. */
    const val ABI_VERSION = 1

    private const val ABI_VERSION_SYMBOL = "lineth_da_abi_version"

    /** The `lineth_da` libraries and dictionaries this jar bundles, each library extracted and loaded once. */
    internal val bundle = DaCodecBundle(LinethDaLibrary::class.java.classLoader, "lineth_da", { load(it) }) {
      DaStreamException(DaStreamErrorType.INVALID_ARGUMENT, it)
    }

    fun load(path: Path, abiVersion: Int = ABI_VERSION): LinethDaLibrary =
      LinethDaLibrary(path).also { it.native.requireAbiVersion(ABI_VERSION_SYMBOL, abiVersion) }
  }
}
