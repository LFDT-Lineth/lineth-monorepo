package linea.jvm

import java.lang.foreign.Arena
import java.lang.foreign.FunctionDescriptor
import java.lang.foreign.Linker
import java.lang.foreign.MemoryLayout
import java.lang.foreign.MemoryLayout.PathElement
import java.lang.foreign.MemorySegment
import java.lang.foreign.StructLayout
import java.lang.foreign.SymbolLookup
import java.lang.foreign.ValueLayout.JAVA_BYTE
import java.lang.foreign.ValueLayout.JAVA_INT
import java.lang.invoke.MethodHandle
import java.nio.file.Path

fun StructLayout.offsetOf(field: String): Long = byteOffset(PathElement.groupElement(field))

fun MemorySegment.putBytes(offset: Long, source: ByteArray) {
  MemorySegment.copy(source, 0, this, JAVA_BYTE, offset, source.size)
}

fun MemorySegment.getBytes(offset: Long, size: Int): ByteArray = asSlice(offset, size.toLong()).toArray(JAVA_BYTE)

/**
 * A native object that a library creates and frees, held through a shared arena: [create] returns its address, and
 * [close] frees it with [free] once. A call through [whileOpen] after [close] is refused with the [Throwable] that
 * [closed] makes. Callers serialize [close] with their calls.
 */
class NativeHandle(
  create: () -> MemorySegment,
  free: (MemorySegment) -> Unit,
  private val closed: (cause: Throwable?) -> Throwable,
) : AutoCloseable {
  private val arena = Arena.ofShared()
  private val address: MemorySegment = try {
    create().reinterpret(0, arena, free)
  } catch (e: Throwable) {
    arena.close()
    throw e
  }

  /**
   * Runs a call that passes the address to native code. An address whose arena is closed is refused by the Foreign
   * Function & Memory API before native code runs, which surfaces here as the [Throwable] that [closed] makes.
   */
  fun <T> whileOpen(call: (address: MemorySegment) -> T): T {
    if (!address.scope().isAlive) throw closed(null)
    try {
      return call(address)
    } catch (e: IllegalStateException) {
      if (!address.scope().isAlive) throw closed(e)
      throw e
    }
  }

  override fun close() {
    if (address.scope().isAlive) arena.close()
  }
}

/**
 * The error convention of a C ABI whose functions return a status, zero for success, and write the message of a
 * failure, NUL-terminated, into a buffer that the caller passes with its capacity. [failure] makes the exception of a
 * failed status and its message.
 */
class StatusConvention(private val failure: (status: Int, message: String) -> RuntimeException) {
  /** Calls [native] with a message buffer allocated from [arena], and throws the [failure] of a status other than zero. */
  fun call(arena: Arena, native: (message: MemorySegment) -> Int) {
    val message = arena.allocate(MESSAGE_BYTES)
    val status = native(message)
    if (status != OK) throw failure(status, message.getString(0))
  }

  private companion object {
    const val OK = 0
    const val MESSAGE_BYTES = 1024L
  }
}

/**
 * A loaded native library whose symbols bind as downcall handles. Every failure is reported through [failure], given
 * a message and its cause.
 */
class NativeLibrary(
  private val path: Path,
  private val failure: (message: String, cause: Throwable?) -> RuntimeException,
) {
  private val linker = Linker.nativeLinker()
  private val lookup = try {
    SymbolLookup.libraryLookup(path, Arena.global())
  } catch (e: IllegalArgumentException) {
    throw failure("cannot load the library $path", e)
  }

  fun bind(name: String, result: MemoryLayout?, vararg arguments: MemoryLayout): MethodHandle {
    val symbol = lookup.find(name).orElseThrow { failure("the library $path has no symbol $name", null) }
    val descriptor =
      if (result == null) FunctionDescriptor.ofVoid(*arguments) else FunctionDescriptor.of(result, *arguments)
    return linker.downcallHandle(symbol, descriptor)
  }

  /** The ABI version that the library's [symbol], a function returning it, reports. */
  fun abiVersion(symbol: String): Int = bind(symbol, JAVA_INT).invoke() as Int

  /** Checks that the library's [symbol], a function returning its ABI version, reports [expected]. */
  fun requireAbiVersion(symbol: String, expected: Int) {
    val actual = abiVersion(symbol)
    if (actual != expected) {
      throw failure("the library $path has ABI version $actual, the binding is written for $expected", null)
    }
  }
}
