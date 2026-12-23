package lineth.da

import linea.jvm.ResourcesUtil
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.net.URLClassLoader
import java.nio.file.Files
import java.nio.file.Path

class DaCodecBundleTest {
  private val libraryBytes = "bundled library".toByteArray()
  private val dictionaryBytes = byteArrayOf(1, 2, 3, 4)

  private class Missing(message: String) : RuntimeException(message)

  private fun jar(library: Boolean = true, dictionary: Boolean = true): ClassLoader {
    val root = Files.createTempDirectory("da-codec-bundle-")
    if (library) {
      val resource = ResourcesUtil.nativeLibraryResource("example_jna_${DaCodecVersion.V1.version}")!!
      Files.createDirectories(root.resolve(resource).parent)
      Files.write(root.resolve(resource), libraryBytes)
    }
    if (dictionary) {
      val resource = root.resolve("compressor-dictionaries/${DaCodecVersion.V1.dictionary}.bin")
      Files.createDirectories(resource.parent)
      Files.write(resource, dictionaryBytes)
    }
    return URLClassLoader(arrayOf(root.toUri().toURL()), null)
  }

  private fun bundle(classLoader: ClassLoader, load: (Path) -> String = { Files.readString(it) }) =
    DaCodecBundle(classLoader, "example", load, ::Missing)

  @Test
  fun `a library is loaded once per version`() {
    var loads = 0
    val bundle = bundle(jar()) {
      loads++
      Files.readString(it)
    }

    val first = bundle.library(DaCodecVersion.V1)
    val second = bundle.library(DaCodecVersion.V1)

    assertThat(first).isEqualTo("bundled library")
    assertThat(second).isSameAs(first)
    assertThat(loads).isEqualTo(1)
  }

  @Test
  fun `the library file is a copy of the bundled library`() {
    val file = bundle(jar()).libraryFile(DaCodecVersion.V1)

    assertThat(Files.readAllBytes(file)).isEqualTo(libraryBytes)
  }

  @Test
  fun `the dictionary is the bundled dictionary`() {
    assertThat(bundle(jar()).dictionary(DaCodecVersion.V1)).isEqualTo(dictionaryBytes)
  }

  @Test
  fun `a version without a dictionary is refused`() {
    assertThatThrownBy { bundle(jar()).dictionary(DaCodecVersion.FAKE) }
      .isInstanceOf(Missing::class.java)
      .hasMessage("${DaCodecVersion.FAKE} has no dictionary")
  }

  @Test
  fun `an absent dictionary is refused`() {
    assertThatThrownBy { bundle(jar(dictionary = false)).dictionary(DaCodecVersion.V1) }
      .isInstanceOf(Missing::class.java)
      .hasMessage(
        "no bundled dictionary for ${DaCodecVersion.V1}: compressor-dictionaries/${DaCodecVersion.V1.dictionary}.bin",
      )
  }

  @Test
  fun `an absent library is refused`() {
    assertThatThrownBy { bundle(jar(library = false)).library(DaCodecVersion.V1) }
      .isInstanceOf(Missing::class.java)
      .hasMessageStartingWith("no bundled library for ${DaCodecVersion.V1}: ")
  }
}
