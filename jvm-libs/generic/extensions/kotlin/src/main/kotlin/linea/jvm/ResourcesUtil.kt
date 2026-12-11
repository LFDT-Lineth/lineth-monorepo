package linea.jvm

import java.io.File
import java.nio.file.Files
import java.nio.file.Path

object ResourcesUtil {

  /**
   * Moves jar resource files to a temporary directory.
   * @param resourcePath The path to the resource file inside the jar
   * @param classLoader to use to find the resource. It's recommended to use SomeClass::class.java.classLoader
   *  where SomeClass is a class in the same jar as the resource file, otherwise the resource might not be found.
   * @param tmpDirPrefix The prefix to use for the temporary directory.
   */
  @JvmStatic
  fun copyResourceToTmpDir(
    resourcePath: String,
    classLoader: ClassLoader,
    tmpDirPrefix: String = "linea-resources-",
  ): Path {
    val fileDestination = File(
      Files.createTempDirectory(tmpDirPrefix)
        .resolve(Path.of(resourcePath).fileName)
        .toString(),
    )
    val resourceInputStream = classLoader.getResourceAsStream(resourcePath)
      ?: throw IllegalStateException("Resource not found: $resourcePath")
    Files.copy(
      resourceInputStream,
      fileDestination.toPath(),
    )
    return fileDestination.toPath()
  }

  /**
   * The jar path `<os>-<arch>/lib<name>.<extension>` of a native library for the running platform, or null on a
   * platform without one.
   */
  @JvmStatic
  fun nativeLibraryResource(name: String): String? {
    val os = System.getProperty("os.name").lowercase()
    val arch = System.getProperty("os.arch").lowercase()
    val (osDir, extension) = when {
      "linux" in os -> "linux" to "so"
      "mac" in os || "darwin" in os -> "darwin" to "dylib"
      else -> return null
    }
    val archDir = when (arch) {
      "amd64", "x86_64" -> "x86-64"
      "aarch64", "arm64" -> "aarch64"
      else -> return null
    }
    return "$osDir-$archDir/lib$name.$extension"
  }

  /**
   * Copies the native library [name] that the jar of [classLoader] bundles for the running platform, at
   * [nativeLibraryResource], to a temporary directory. [missing] makes the failure for an absent library, given where it
   * was looked for: its resource path, or `<os>/<arch>` for a platform outside the supported ones.
   */
  @JvmStatic
  fun copyNativeLibraryToTmpDir(
    name: String,
    classLoader: ClassLoader,
    tmpDirPrefix: String,
    missing: (where: String) -> RuntimeException,
  ): Path {
    val resource = nativeLibraryResource(name)
      ?: throw missing("${System.getProperty("os.name").lowercase()}/${System.getProperty("os.arch").lowercase()}")
    if (classLoader.getResource(resource) == null) throw missing(resource)
    return copyResourceToTmpDir(resource, classLoader, tmpDirPrefix)
  }
}
