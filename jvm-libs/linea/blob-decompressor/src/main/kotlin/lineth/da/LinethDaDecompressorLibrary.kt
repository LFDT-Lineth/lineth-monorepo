package lineth.da

import linea.jvm.NativeLibrary
import linea.jvm.StatusConvention
import java.lang.foreign.Arena
import java.lang.foreign.MemoryLayout
import java.lang.foreign.MemorySegment
import java.lang.foreign.StructLayout
import java.lang.foreign.ValueLayout.ADDRESS
import java.lang.foreign.ValueLayout.JAVA_INT
import java.lang.foreign.ValueLayout.JAVA_LONG
import java.nio.file.Path

/** The structs of `lineth_da_decompressor.h`, laid out as the C compiler does. */
internal object DecompressorNativeLayouts {
  /** `lineth_da_decompressed`. */
  val decompressed: StructLayout = MemoryLayout.structLayout(
    ADDRESS.withName("block_rlps"),
    JAVA_LONG.withName("block_rlps_len"),
    ADDRESS.withName("block_rlp_lens"),
    JAVA_LONG.withName("block_count"),
  )
}

/** The `lineth_da_decompressor_status` values of the header. */
private const val STATUS_INVALID_ARGUMENT = 1
private const val STATUS_INVALID_DICTIONARY = 2
private const val STATUS_INVALID_STREAM = 3
private const val STATUS_OUT_OF_MEMORY = 4
private const val STATUS_LIMIT_EXCEEDED = 5

internal fun daDecompressorException(status: Int, message: String): DaDecompressorException {
  val type = when (status) {
    STATUS_INVALID_ARGUMENT -> DaDecompressorErrorType.INVALID_ARGUMENT
    STATUS_INVALID_DICTIONARY -> DaDecompressorErrorType.INVALID_DICTIONARY
    STATUS_INVALID_STREAM -> DaDecompressorErrorType.INVALID_STREAM
    STATUS_OUT_OF_MEMORY -> DaDecompressorErrorType.OUT_OF_MEMORY
    STATUS_LIMIT_EXCEEDED -> DaDecompressorErrorType.LIMIT_EXCEEDED
    else -> return DaDecompressorException(DaDecompressorErrorType.INTERNAL, "unknown status $status: $message")
  }
  return DaDecompressorException(type, message)
}

/**
 * One loaded `lineth_da_decompressor` library: its symbols bound as downcall handles, after a check that it speaks the
 * ABI this binding is written for.
 */
internal class LinethDaDecompressorLibrary private constructor(path: Path) {
  private val native = NativeLibrary(path) { message, cause ->
    DaDecompressorException(DaDecompressorErrorType.INTERNAL, message, cause)
  }

  private val decompressorNewHandle =
    native.bind(
      "lineth_da_decompressor_new",
      JAVA_INT,
      ADDRESS,
      JAVA_LONG,
      JAVA_LONG,
      JAVA_LONG,
      ADDRESS,
      ADDRESS,
      JAVA_LONG,
    )
  private val decompressorFreeHandle = native.bind("lineth_da_decompressor_free", null, ADDRESS)
  private val decompressHandle = native.bind(
    "lineth_da_decompress",
    JAVA_INT,
    ADDRESS,
    ADDRESS,
    JAVA_LONG,
    JAVA_INT,
    JAVA_INT,
    ADDRESS,
    ADDRESS,
    JAVA_LONG,
  )
  private val decompressedFreeHandle = native.bind("lineth_da_decompressed_free", null, ADDRESS)

  private val status = StatusConvention(::daDecompressorException)

  fun decompressorNew(
    call: Arena,
    dictionary: MemorySegment,
    dictionaryLen: Long,
    maxFrameContentBytes: Long,
    maxDecompressedBytes: Long,
    out: MemorySegment,
  ) = status.call(call) { message ->
    decompressorNewHandle.invoke(
      dictionary,
      dictionaryLen,
      maxFrameContentBytes,
      maxDecompressedBytes,
      out,
      message,
      message.byteSize(),
    ) as Int
  }

  fun decompressorFree(decompressor: MemorySegment) {
    decompressorFreeHandle.invoke(decompressor)
  }

  fun decompress(
    call: Arena,
    decompressor: MemorySegment,
    blobs: MemorySegment,
    blobCount: Long,
    parentSharedBlobCarryOverTailBytes: Int,
    finalSharedBlobCarryOverTailBytes: Int,
    out: MemorySegment,
  ) = status.call(call) { message ->
    decompressHandle.invoke(
      decompressor,
      blobs,
      blobCount,
      parentSharedBlobCarryOverTailBytes,
      finalSharedBlobCarryOverTailBytes,
      out,
      message,
      message.byteSize(),
    ) as Int
  }

  fun decompressedFree(decompressed: MemorySegment) {
    decompressedFreeHandle.invoke(decompressed)
  }

  /** The `LINETH_DA_DECOMPRESSOR_ABI_VERSION` the library was built with. */
  fun abiVersion(): Int = native.abiVersion(ABI_VERSION_SYMBOL)

  companion object {
    /** The `LINETH_DA_DECOMPRESSOR_ABI_VERSION` of the header this binding is written for. */
    const val ABI_VERSION = 1

    private const val ABI_VERSION_SYMBOL = "lineth_da_decompressor_abi_version"

    /**
     * The `lineth_da_decompressor` libraries and dictionaries this jar bundles, each library extracted and loaded once.
     */
    internal val bundle = DaCodecBundle(
      LinethDaDecompressorLibrary::class.java.classLoader,
      "lineth_da_decompressor",
      { load(it) },
    ) { DaDecompressorException(DaDecompressorErrorType.INVALID_ARGUMENT, it) }

    fun load(path: Path, abiVersion: Int = ABI_VERSION): LinethDaDecompressorLibrary =
      LinethDaDecompressorLibrary(path).also { it.native.requireAbiVersion(ABI_VERSION_SYMBOL, abiVersion) }
  }
}
