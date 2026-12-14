package lineth.da

/**
 * [DaCompressor]s over the native `lineth_da` library: [bundled] serves the libraries this jar ships, each with the
 * dictionary of its version.
 */
class ZigDaCompressorFactory private constructor(
  private val bundle: DaCodecBundle<LinethDaLibrary>,
) : DaCompressorFactory {

  override fun create(version: DaCodecVersion, chainId: ULong): DaCompressor =
    ZigDaCompressor(version, bundle.library(version), bundle.dictionary(version), chainId)

  companion object {
    /** The libraries bundled in this jar, each extracted and loaded once. */
    val bundled = ZigDaCompressorFactory(LinethDaLibrary.bundle)
  }
}
