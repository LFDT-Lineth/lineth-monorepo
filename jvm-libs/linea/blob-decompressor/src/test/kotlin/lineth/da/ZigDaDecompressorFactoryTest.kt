package lineth.da

import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test

class ZigDaDecompressorFactoryTest {
  @Test
  fun `every native codec version is served as a decompressor`() {
    nativeCodecVersions.forEach { version ->
      ZigDaDecompressorFactory.bundled().create(version).use {
        assertThat(it.version).isEqualTo(version)
      }
    }
  }

  @Test
  fun `a version outside the native ones is refused`() {
    (DaCodecVersion.entries - nativeCodecVersions.toSet()).forEach { version ->
      expectError(DaDecompressorErrorType.INVALID_ARGUMENT, "no bundled library for $version") {
        ZigDaDecompressorFactory.bundled().create(version)
      }
    }
  }
}
