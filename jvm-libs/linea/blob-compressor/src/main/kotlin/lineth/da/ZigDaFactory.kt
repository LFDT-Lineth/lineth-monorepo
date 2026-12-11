package lineth.da

/**
 * [DaCompressor]s and [DaStream]s over the native `lineth_da` library: [bundled] serves the libraries this jar ships,
 * each with the dictionary of its version.
 */
class ZigDaFactory private constructor(
  private val bundle: DaCodecBundle<LinethDaLibrary>,
) : DaCompressorFactory, DaStreamFactory {

  override fun create(version: DaCodecVersion, chainId: ULong): DaCompressor =
    ZigDaCompressor(version, bundle.library(version), bundle.dictionary(version), chainId)

  override fun open(version: DaCodecVersion, initialState: DaStreamPosition): DaStream =
    ZigDaStream(version, bundle.library(version), initialState)

  companion object {
    internal val bundle =
      DaCodecBundle(ZigDaFactory::class.java.classLoader, "lineth_da", { LinethDaLibrary.load(it) }) {
        DaStreamException(DaStreamErrorType.INVALID_ARGUMENT, it)
      }

    /** The libraries bundled in this jar, each extracted and loaded once. */
    val bundled = ZigDaFactory(bundle)
  }
}
