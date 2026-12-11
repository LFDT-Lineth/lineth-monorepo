package lineth.da

import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test

class ZigDaFactoryTest {
  private val genesis = ByteArray(32)

  @Test
  fun `every native codec version is served as a compressor and a stream`() {
    nativeCodecVersions.forEach { version ->
      ZigDaFactory.bundled.create(version, chainId = 59_144UL).use {
        assertThat(it.version).isEqualTo(version)
      }
      ZigDaFactory.bundled.open(version, DaStreamPosition.fresh(genesis)).use {
        assertThat(it.version).isEqualTo(version)
      }
    }
  }

  @Test
  fun `a version outside the native ones is refused`() {
    (DaCodecVersion.entries - nativeCodecVersions.toSet()).forEach { version ->
      expectError(DaStreamErrorType.INVALID_ARGUMENT, "no bundled library for $version") {
        ZigDaFactory.bundled.open(version, DaStreamPosition.fresh(genesis))
      }
    }
  }
}
