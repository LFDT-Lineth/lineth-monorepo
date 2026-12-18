package lineth.da

/** The codec versions the native libraries implement: every version with a dictionary. */
val nativeCodecVersions: List<DaCodecVersion> = DaCodecVersion.entries.filter { it.dictionary != null }
