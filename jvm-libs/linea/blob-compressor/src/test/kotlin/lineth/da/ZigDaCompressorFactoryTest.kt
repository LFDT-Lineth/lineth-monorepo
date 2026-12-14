package lineth.da

import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test

class ZigDaCompressorFactoryTest {
  @Test
  fun `every native codec version is served as a compressor`() {
    nativeCodecVersions.forEach { version ->
      ZigDaCompressorFactory.bundled.create(version, chainId = 59_144UL).use {
        assertThat(it.version).isEqualTo(version)
      }
    }
  }

  @Test
  fun `a version outside the native ones is refused`() {
    (DaCodecVersion.entries - nativeCodecVersions.toSet()).forEach { version ->
      expectError(DaStreamErrorType.INVALID_ARGUMENT, "no bundled library for $version") {
        ZigDaCompressorFactory.bundled.create(version, chainId = 59_144UL)
      }
    }
  }
}
