package linea.jvm

import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.lang.foreign.Arena
import java.lang.foreign.MemoryLayout
import java.lang.foreign.ValueLayout.ADDRESS
import java.lang.foreign.ValueLayout.JAVA_INT
import java.lang.foreign.ValueLayout.JAVA_LONG
import java.nio.file.Path

class ForeignFunctionsTest {
  private val layout = MemoryLayout.structLayout(
    ADDRESS.withName("ptr"),
    JAVA_LONG.withName("len"),
    JAVA_INT.withName("flags"),
    MemoryLayout.paddingLayout(4),
  )

  private class Refused(message: String, cause: Throwable?) : RuntimeException(message, cause)

  private fun refused(message: String, cause: Throwable?) = Refused(message, cause)

  private fun refusedClosed(cause: Throwable?) = Refused("closed", cause)

  @Test
  fun `fields sit at the offsets of the C layout`() {
    assertThat(layout.offsetOf("ptr")).isEqualTo(0)
    assertThat(layout.offsetOf("len")).isEqualTo(8)
    assertThat(layout.offsetOf("flags")).isEqualTo(16)
  }

  @Test
  fun `bytes written to a segment are read back`() {
    Arena.ofConfined().use { arena ->
      val segment = arena.allocate(16)

      segment.putBytes(4, byteArrayOf(1, 2, 3))

      assertThat(segment.getBytes(3, 5)).containsExactly(0, 1, 2, 3, 0)
    }
  }

  @Test
  fun `a call through an open handle gets the created address`() {
    val address = Arena.global().allocate(8)
    NativeHandle({ address }, {}, ::refusedClosed).use { handle ->
      handle.whileOpen { assertThat(it.address()).isEqualTo(address.address()) }
    }
  }

  @Test
  fun `closing a handle frees its address exactly once`() {
    var frees = 0
    val handle = NativeHandle({ Arena.global().allocate(8) }, { frees++ }, ::refusedClosed)

    handle.close()
    handle.close()

    assertThat(frees).isEqualTo(1)
  }

  @Test
  fun `a call after close is refused`() {
    val handle = NativeHandle({ Arena.global().allocate(8) }, {}, ::refusedClosed)
    handle.close()

    assertThatThrownBy { handle.whileOpen {} }
      .isInstanceOf(Refused::class.java)
      .hasMessage("closed")
  }

  @Test
  fun `a failed create propagates and frees nothing`() {
    var frees = 0

    assertThatThrownBy { NativeHandle({ throw Refused("no object", null) }, { frees++ }, ::refusedClosed) }
      .isInstanceOf(Refused::class.java)
      .hasMessage("no object")
    assertThat(frees).isZero()
  }

  @Test
  fun `a status of zero returns and the native gets a message buffer with a capacity`() {
    val status = StatusConvention { code, message -> Refused("$code: $message", null) }
    var capacity = 0L

    Arena.ofConfined().use { arena ->
      status.call(arena) { message ->
        capacity = message.byteSize()
        0
      }
    }

    assertThat(capacity).isPositive()
  }

  @Test
  fun `a status other than zero throws the failure with the message the native wrote`() {
    val status = StatusConvention { code, message -> Refused("$code: $message", null) }

    Arena.ofConfined().use { arena ->
      assertThatThrownBy {
        status.call(arena) { message ->
          message.setString(0, "bad dictionary")
          3
        }
      }
        .isInstanceOf(Refused::class.java)
        .hasMessage("3: bad dictionary")
    }
  }

  @Test
  fun `a path that holds no library is refused`() {
    assertThatThrownBy { NativeLibrary(Path.of("/no/such/libnothing.so"), ::refused) }
      .isInstanceOf(Refused::class.java)
      .hasMessage("cannot load the library /no/such/libnothing.so")
  }

  @Test
  fun `a missing symbol and a different ABI version are refused`() {
    val path = systemLibrary()
    val library = NativeLibrary(path, ::refused)

    assertThatThrownBy { library.bind("no_such_symbol", JAVA_INT) }
      .isInstanceOf(Refused::class.java)
      .hasMessage("the library $path has no symbol no_such_symbol")
    assertThatThrownBy { library.requireAbiVersion(INT_SYMBOL, -1) }
      .isInstanceOf(Refused::class.java)
      .hasMessageContaining("the binding is written for -1")
  }

  @Test
  fun `a bound symbol is called, and its value is the ABI version the library reports and accepts`() {
    val library = NativeLibrary(systemLibrary(), ::refused)

    val reported = library.bind(INT_SYMBOL, JAVA_INT).invoke() as Int

    assertThat(library.abiVersion(INT_SYMBOL)).isEqualTo(reported)
    library.requireAbiVersion(INT_SYMBOL, reported)
  }

  /** A library of the running JDK; `JLI_GetStdArgc` is a function without arguments that returns an int. */
  private fun systemLibrary(): Path {
    val extension = if ("mac" in System.getProperty("os.name").lowercase()) "dylib" else "so"
    return Path.of(System.getProperty("java.home"), "lib", "libjli.$extension")
  }

  private companion object {
    const val INT_SYMBOL = "JLI_GetStdArgc"
  }
}
