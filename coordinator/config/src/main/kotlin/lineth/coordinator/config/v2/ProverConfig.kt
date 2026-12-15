package lineth.coordinator.config.v2

import linea.ethapi.SystemContracts
import java.nio.file.Path
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

data class ProversConfig(
  val currentProver: ProverConfig,
  val nextProver: ProverConfig? = null,
  val switchBlockNumberInclusive: ULong?,
  val switchBlockTimestamp: Instant?,
  val enableRequestFilesCleanup: Boolean = false,
) {
  val hasRiscvProverConfig: Boolean = (currentProver.riscvConfig ?: nextProver?.riscvConfig) != null
}

data class ProverConfig(
  val preRiscvConfig: PreRiscvProverConfig? = null,
  val riscvConfig: RiscvProverConfig? = null,
) {
  init {
    require((preRiscvConfig != null) != (riscvConfig != null)) {
      "Either preRiscvConfig or riscvConfig must be configured but not both"
    }
  }
}

data class PreRiscvProverConfig(
  val execution: FileBasedProverConfig,
  val blobCompression: FileBasedProverConfig,
  val proofAggregation: FileBasedProverConfig,
)

/**
 * RISC-V prover settings shared by all proof types. [FileBasedRiscvProverConfig.fileBased] is required only
 * when [transport] is [FILE_TRANSPORT]; other transports are provided by a custom `ProverClientFactoryBuilder`.
 */
data class RiscvProverConfig(
  val l2Execution: FileBasedRiscvProverConfig,
  val rollup: FileBasedRiscvProverConfig,
  val rollupAggregation: FileBasedRiscvProverConfig,
  val transport: String = FILE_TRANSPORT,
) {
  init {
    require(!isFileTransport || listOf(l2Execution, rollup, rollupAggregation).all { it.fileBased != null }) {
      "fileBased config is required for transport=$FILE_TRANSPORT"
    }
  }

  val isFileTransport: Boolean get() = transport.equals(FILE_TRANSPORT, ignoreCase = true)

  companion object {
    const val FILE_TRANSPORT = "file"
  }
}

/**
 * RISC-V prover settings of one proof type. [programId] is the guest of [forkName]. For l2-execution,
 * [systemContracts] are those of [forkName], and [laterForks] lists the forks that follow it.
 */
data class FileBasedRiscvProverConfig(
  val fileBased: FileBasedProverConfig?,
  val programId: String,
  val provingSystemVersion: String,
  val forkName: String,
  val laterForks: List<GuestForkConfig> = emptyList(),
  val systemContracts: SystemContracts? = null,
  val pollingInterval: Duration = fileBased?.pollingInterval ?: DEFAULT_POLLING_INTERVAL,
) {
  /** The l2-execution fork in effect at [timestamp]: [forkName] until the first of [laterForks] activates. */
  fun forkAt(timestamp: Instant): GuestForkConfig =
    laterForks.lastOrNull { it.activationTimestamp <= timestamp }
      ?: GuestForkConfig(
        forkName,
        Instant.DISTANT_PAST,
        programId,
        requireNotNull(systemContracts) { "l2-execution system contracts are not configured" },
      )

  fun requireFileBased(): FileBasedProverConfig =
    requireNotNull(fileBased) {
      "Prover transport is not supported by the file-based prover client factory; " +
        "provide a ProverClientFactoryBuilder that handles it"
    }

  companion object {
    val DEFAULT_POLLING_INTERVAL: Duration = 15.seconds
  }
}

/** An L2 EVM fork, from [activationTimestamp] on, the guest program that proves its blocks and its system contracts. */
data class GuestForkConfig(
  val forkName: String,
  val activationTimestamp: Instant,
  val programId: String,
  val systemContracts: SystemContracts,
)

data class FileBasedProverConfig(
  val requestsDirectory: Path,
  val responsesDirectory: Path,
  val inprogressProvingSuffixPattern: String,
  val inprogressRequestWritingSuffix: String,
  val pollingInterval: Duration,
  val pollingTimeout: Duration,
)
