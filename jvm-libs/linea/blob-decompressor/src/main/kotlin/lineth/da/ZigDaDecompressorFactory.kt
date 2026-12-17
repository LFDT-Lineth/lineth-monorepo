package lineth.da

/**
 * [DaDecompressor]s over the native `lineth_da_decompressor` library: [bundled] serves the libraries this jar ships,
 * each with the dictionary of its version.
 */
class ZigDaDecompressorFactory private constructor(
  private val bundle: DaCodecBundle<LinethDaDecompressorLibrary>,
  private val limits: DecompressionLimits,
) : DaDecompressorFactory {

  override fun create(version: DaCodecVersion): DaDecompressor =
    ZigDaDecompressor(version, bundle.library(version), bundle.dictionary(version), limits)

  companion object {
    /** The libraries bundled in this jar, each extracted and loaded once, with decompressors bound by [limits]. */
    fun bundled(limits: DecompressionLimits = DecompressionLimits()): ZigDaDecompressorFactory =
      ZigDaDecompressorFactory(LinethDaDecompressorLibrary.bundle, limits)
  }
}
