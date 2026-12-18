package lineth.da

/** [DaStream]s over the native `lineth_da` library: [bundled] serves the libraries this jar ships. */
class ZigDaStreamFactory private constructor(
  private val bundle: DaCodecBundle<LinethDaLibrary>,
) : DaStreamFactory {

  override fun open(version: DaCodecVersion, initialState: DaStreamPosition): DaStream =
    ZigDaStream(version, bundle.library(version), initialState)

  companion object {
    /** The libraries bundled in this jar, each extracted and loaded once. */
    val bundled = ZigDaStreamFactory(LinethDaLibrary.bundle)
  }
}
