package lineth.da

/**
 * [DaDecompressor]s over the native `lineth_da_decompressor` library: [bundled] serves the libraries this jar ships,
 * each with the dictionary of its version.
 */
class ZigDaDecompressorFactory private constructor(
  private val bundle: DaCodecBundle<LinethDaDecompressorLibrary>,
) : DaDecompressorFactory {

  override fun create(version: DaCodecVersion): DaDecompressor =
    ZigDaDecompressor(version, bundle.library(version), bundle.dictionary(version))

  companion object {
    internal val bundle = DaCodecBundle(
      ZigDaDecompressorFactory::class.java.classLoader,
      "lineth_da_decompressor",
      { LinethDaDecompressorLibrary.load(it) },
    ) { DaDecompressorException(DaDecompressorErrorType.INVALID_ARGUMENT, it) }

    /** The libraries bundled in this jar, each extracted and loaded once. */
    val bundled = ZigDaDecompressorFactory(bundle)
  }
}
