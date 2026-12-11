package lineth.da

import linea.jvm.ResourcesUtil
import java.nio.file.Path
import java.util.concurrent.ConcurrentHashMap

/**
 * The native artifacts a jar bundles for the DA codec versions, at the paths the native-library download writes: the
 * library [libraryName] of each version for the running platform, loaded once per version by [load], and the
 * dictionary of each version under `compressor-dictionaries/`. [missing] makes the failure for an absent artifact, given
 * its description.
 */
class DaCodecBundle<L : Any>(
  private val classLoader: ClassLoader,
  private val libraryName: String,
  private val load: (Path) -> L,
  private val missing: (message: String) -> RuntimeException,
) {
  private val libraries = ConcurrentHashMap<DaCodecVersion, L>()

  /** The library of [version], extracted and loaded on first use. */
  fun library(version: DaCodecVersion): L = libraries.computeIfAbsent(version) { load(libraryFile(it)) }

  /** The library of [version] for the running platform, copied to a temporary directory. */
  fun libraryFile(version: DaCodecVersion): Path = ResourcesUtil.copyNativeLibraryToTmpDir(
    "${libraryName}_jna_${version.version}",
    classLoader,
    "${libraryName.replace('_', '-')}-",
  ) { where -> missing("no bundled library for $version: $where") }

  /** The dictionary of [version]. */
  fun dictionary(version: DaCodecVersion): ByteArray {
    val name = version.dictionary ?: throw missing("$version has no dictionary")
    val resource = "$DICTIONARIES_DIR/$name.bin"
    return classLoader.getResourceAsStream(resource)?.use { it.readAllBytes() }
      ?: throw missing("no bundled dictionary for $version: $resource")
  }

  private companion object {
    const val DICTIONARIES_DIR = "compressor-dictionaries"
  }
}
