package lineth.da

import linea.jvm.offsetOf
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatCode
import org.junit.jupiter.api.Test
import java.nio.file.Path

class LinethDaDecompressorLibraryTest {
  @Test
  fun `the struct layout has the size of the header`() {
    assertThat(DecompressorNativeLayouts.decompressed.byteSize()).isEqualTo(32)
  }

  @Test
  fun `the fields sit where the C compiler puts them`() {
    assertThat(DecompressorNativeLayouts.decompressed.offsetOf("block_rlps_len")).isEqualTo(8)
    assertThat(DecompressorNativeLayouts.decompressed.offsetOf("block_rlp_lens")).isEqualTo(16)
    assertThat(DecompressorNativeLayouts.decompressed.offsetOf("block_count")).isEqualTo(24)
  }

  @Test
  fun `the bundled library has the ABI version of the binding`() {
    nativeCodecVersions.forEach { version ->
      assertThatCode {
        LinethDaDecompressorLibrary.load(ZigDaDecompressorFactory.bundle.libraryFile(version))
      }.doesNotThrowAnyException()
    }
  }

  @Test
  fun `a library of another ABI version is refused at load`() {
    val bundled = ZigDaDecompressorFactory.bundle.libraryFile(DaCodecVersion.V1)

    expectError(DaDecompressorErrorType.INTERNAL, "ABI version ${LinethDaDecompressorLibrary.ABI_VERSION}") {
      LinethDaDecompressorLibrary.load(bundled, abiVersion = LinethDaDecompressorLibrary.ABI_VERSION + 1)
    }
  }

  @Test
  fun `a path that holds no library is refused at load`() {
    expectError(DaDecompressorErrorType.INTERNAL, "cannot load the library") {
      LinethDaDecompressorLibrary.load(Path.of("/no/such/liblineth_da_decompressor.so"))
    }
  }
}
