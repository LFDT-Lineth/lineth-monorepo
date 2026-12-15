package lineth.coordinator.config.v2.toml

import linea.config.docs.ConfigDoc
import linea.config.docs.ConfigSection
import linea.ethapi.SystemContracts
import lineth.coordinator.config.v2.FileBasedProverConfig
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.GuestForkConfig
import lineth.coordinator.config.v2.PreRiscvProverConfig
import lineth.coordinator.config.v2.ProverConfig
import lineth.coordinator.config.v2.ProversConfig
import lineth.coordinator.config.v2.RiscvProverConfig
import java.nio.file.Path
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

data class ProverToml(
  @param:ConfigDoc(
    description = "Prover type: pre_riscv or riscv.",
    default = "pre_riscv",
  )
  val type: ProverType = ProverType.PRE_RISCV,
  @param:ConfigDoc(
    description = "Proof transport: `file` or a transport registered through a ProverClientFactoryBuilder. " +
      "Only `file` is supported for pre_riscv provers.",
    default = "file",
  )
  val transport: String = RiscvProverConfig.FILE_TRANSPORT,
  @param:ConfigSection("Execution (block) prover request/response directories.")
  val execution: FileBasedProverConfigToml? = null,
  @param:ConfigSection("Blob compression prover request/response directories.")
  val blobCompression: FileBasedProverConfigToml? = null,
  @param:ConfigSection("Proof aggregation prover request/response directories.")
  val proofAggregation: FileBasedProverConfigToml? = null,
  @param:ConfigSection("L2 execution RISC-V prover config.")
  val l2Execution: L2ExecutionProverConfigToml? = null,
  @param:ConfigSection("Rollup RISC-V prover config.")
  val rollup: FileBasedProverConfigToml? = null,
  @param:ConfigSection("Rollup aggregation RISC-V prover config.")
  val rollupAggregation: FileBasedProverConfigToml? = null,
  @param:ConfigDoc(
    description = "Filename suffix appended while the coordinator is still writing a request file, " +
      "so provers ignore partially-written requests.",
    default = ".inprogress_coordinator_writing",
  )
  val fsInprogressRequestWritingSuffix: String = ".inprogress_coordinator_writing",
  @param:ConfigDoc(
    description = "Regex matching filenames a prover has claimed and is working on, so the " +
      "coordinator treats them as in-progress.",
    default = "\\.inprogress\\.prover.*",
  )
  val fsInprogressProvingSuffixPattern: String = "\\.inprogress\\.prover.*",
  @param:ConfigDoc(
    description = "Interval between scans of the prover response directories for new responses.",
    default = "PT15S",
  )
  val fsPollingInterval: Duration = 15.seconds,
  @param:ConfigDoc(
    description = "Maximum time to wait for a prover response before timing out. Defaults to no timeout.",
    default = "infinite",
  )
  val fsPollingTimeout: Duration = Duration.INFINITE,
  @param:ConfigDoc(
    description = "L2 EVM fork of the blocks before the first of `l2-execution.forks`, included in RISC-V " +
      "execution proof requests: \"Osaka\" or \"Amsterdam\".",
    example = "Osaka",
  )
  val forkName: String? = null,
  @param:ConfigDoc(
    description = "Version for the RISC-V proving system.",
    example = "0xabcdef1234567890",
  )
  val provingSystemVersion: String? = null,
  @param:ConfigDoc(
    description = "Whether to delete request files after their responses are processed.",
    default = "false",
  )
  val enableRequestFilesCleanup: Boolean = false,
  @param:ConfigDoc(
    description = "Inclusive L2 block number at which to switch from this prover to the `new` prover. " +
      "Mutually exclusive with switchBlockTimestamp.",
    example = "1000000",
  )
  val switchBlockNumberInclusive: ULong? = null,
  @param:ConfigDoc(
    description = "Timestamp at which to switch from this prover to the `new` prover. " +
      "Mutually exclusive with switchBlockNumberInclusive.",
    example = "2024-01-01T00:00:00Z",
  )
  val switchBlockTimestamp: Instant? = null,
  @param:ConfigSection("Next prover version to switch over to at the configured switch block/timestamp.")
  val new: ProverToml? = null,
) {
  enum class ProverType(val displayName: String) {
    PRE_RISCV("pre_riscv"),
    RISCV("riscv"),
  }

  data class FileBasedProverConfigToml(
    @param:ConfigDoc(
      description = "Directory the coordinator writes prover request files to. Required when transport is `file`.",
      example = "/data/prover/v3/execution/requests",
    )
    val fsRequestsDirectory: String? = null,
    @param:ConfigDoc(
      description = "Directory the coordinator reads prover response files from. Required when transport is `file`.",
      example = "/data/prover/v3/execution/responses",
    )
    val fsResponsesDirectory: String? = null,
    @param:ConfigDoc(
      description = "Guest program identifier for the RISC-V prover.",
      example = "0xabcdef1234567890",
    )
    val programId: String? = null,
  )

  data class L2ExecutionProverConfigToml(
    @param:ConfigDoc(
      description = "Directory the coordinator writes prover request files to. Required when transport is `file`.",
      example = "/data/prover/v3/execution/requests",
    )
    val fsRequestsDirectory: String? = null,
    @param:ConfigDoc(
      description = "Directory the coordinator reads prover response files from. Required when transport is `file`.",
      example = "/data/prover/v3/execution/responses",
    )
    val fsResponsesDirectory: String? = null,
    @param:ConfigDoc(
      description = "Guest program identifier of the l2-execution guest of `fork-name`.",
      example = "0xabcdef1234567890",
    )
    val programId: String? = null,
    @param:ConfigDoc(
      description = "System contracts of `fork-name`, keyed by their `eth_config` names. Required for riscv, " +
        "except in `prover.new` when the current prover is riscv too: the new prover keeps the current ones. " +
        "At startup the coordinator checks them, and those of `forks`, against the node's `eth_config`.",
      example = "{ BEACON_ROOTS_ADDRESS = \"0x000f3df6d732807ef1319fb7b8bb8522d0beac02\", ... }",
    )
    val systemContracts: Map<String, String>? = null,
    @param:ConfigDoc(
      description = "The L2 EVM forks after `fork-name`, in activation order, each with `fork-name`, " +
        "`activation-timestamp`, the `program-id` of its guest and its `system-contracts`. " +
        "A conflation is proven by the guest of the fork in effect at its first block. " +
        "Each activation timestamp must also be in " +
        "`conflation.proof-aggregation.timestamp-based-hard-forks`, so no conflation spans a fork.",
      default = "[]",
    )
    val forks: List<GuestForkToml> = emptyList(),
  ) {
    fun toFileBasedProverConfigToml(): FileBasedProverConfigToml =
      FileBasedProverConfigToml(fsRequestsDirectory, fsResponsesDirectory, programId)
  }

  data class GuestForkToml(
    val forkName: String,
    val activationTimestamp: Instant,
    val programId: String,
    val systemContracts: Map<String, String>,
  )

  val isFileTransport: Boolean get() = transport.equals(RiscvProverConfig.FILE_TRANSPORT, ignoreCase = true)

  init {
    require(transport.isNotBlank()) { "transport must not be blank" }
  }

  private fun toFileBasedProverConfig(proverConfigToml: FileBasedProverConfigToml): FileBasedProverConfig =
    FileBasedProverConfig(
      requestsDirectory = Path.of(proverConfigToml.fsRequestsDirectory!!),
      responsesDirectory = Path.of(proverConfigToml.fsResponsesDirectory!!),
      inprogressProvingSuffixPattern = fsInprogressProvingSuffixPattern,
      inprogressRequestWritingSuffix = fsInprogressRequestWritingSuffix,
      pollingInterval = fsPollingInterval,
      pollingTimeout = fsPollingTimeout,
    )

  private fun toRiscvProverConfig(
    blockToml: FileBasedProverConfigToml,
    programId: String,
    forkName: String,
  ): FileBasedRiscvProverConfig =
    FileBasedRiscvProverConfig(
      fileBased = if (isFileTransport) toFileBasedProverConfig(blockToml) else null,
      programId = programId,
      provingSystemVersion = provingSystemVersion!!,
      forkName = forkName,
      pollingInterval = fsPollingInterval,
    )

  private fun toPreRiscvProverConfig(t: ProverToml): PreRiscvProverConfig =
    PreRiscvProverConfig(
      execution = t.toFileBasedProverConfig(t.execution!!),
      blobCompression = t.toFileBasedProverConfig(t.blobCompression!!),
      proofAggregation = t.toFileBasedProverConfig(t.proofAggregation!!),
    )

  private fun toProverConfig(t: ProverToml): RiscvProverConfig =
    RiscvProverConfig(
      l2Execution = t.toRiscvProverConfig(
        t.l2Execution!!.toFileBasedProverConfigToml(),
        t.l2Execution.programId!!,
        t.forkName!!,
      )
        .copy(
          laterForks = t.l2Execution.forks.map {
            GuestForkConfig(it.forkName, it.activationTimestamp, it.programId, parseSystemContracts(it.systemContracts))
          },
          systemContracts = parseSystemContracts(t.l2Execution.systemContracts!!),
        ),
      rollup = t.toRiscvProverConfig(t.rollup!!, t.rollup.programId!!, t.forkName),
      rollupAggregation =
      t.toRiscvProverConfig(t.rollupAggregation!!, t.rollupAggregation.programId!!, t.forkName),
      transport = t.transport,
    )

  private fun requireFsDirectories(vararg blocks: FileBasedProverConfigToml) {
    require(blocks.all { it.fsRequestsDirectory != null && it.fsResponsesDirectory != null }) {
      "fs-requests-directory and fs-responses-directory are required for transport=" +
        RiscvProverConfig.FILE_TRANSPORT
    }
  }

  fun validateProverToml(proverToml: ProverToml) {
    when (proverToml.type) {
      ProverType.PRE_RISCV -> {
        require(
          proverToml.execution != null &&
            proverToml.blobCompression != null && proverToml.proofAggregation != null,
        ) {
          "Prover type of PRE-RISCV must configure execution, blobCompression, and proofAggregation"
        }
        require(proverToml.isFileTransport) {
          "Prover type of PRE-RISCV only supports transport=${RiscvProverConfig.FILE_TRANSPORT}"
        }
        requireFsDirectories(proverToml.execution, proverToml.blobCompression, proverToml.proofAggregation)
      }
      ProverType.RISCV -> {
        require(
          proverToml.l2Execution != null &&
            proverToml.rollup != null && proverToml.rollupAggregation != null,
        ) {
          "Prover type of RISCV must configure l2Execution, rollup, and rollupAggregation"
        }
        require(
          proverToml.l2Execution.programId != null &&
            proverToml.rollup.programId != null && proverToml.rollupAggregation.programId != null,
        ) {
          "Prover type of RISCV must configure programId for l2Execution, rollup, and rollupAggregation"
        }
        require(proverToml.forkName != null && proverToml.provingSystemVersion != null) {
          "Prover type of RISCV must configure forkName and provingSystemVersion"
        }
        require(proverToml.l2Execution.systemContracts != null) {
          "Prover type of RISCV must configure systemContracts for l2Execution"
        }
        validateForks(proverToml.l2Execution.forks)
        if (proverToml.isFileTransport) {
          requireFsDirectories(
            proverToml.l2Execution.toFileBasedProverConfigToml(),
            proverToml.rollup,
            proverToml.rollupAggregation,
          )
        }
      }
    }
  }

  private fun validateForks(forks: List<GuestForkToml>) {
    forks.zipWithNext().forEach { (previous, next) ->
      require(next.activationTimestamp > previous.activationTimestamp) {
        "l2Execution.forks must be in strictly increasing activation-timestamp order: " +
          "${next.forkName} at ${next.activationTimestamp} follows ${previous.forkName} at " +
          "${previous.activationTimestamp}"
      }
    }
  }

  private fun parseSystemContracts(systemContracts: Map<String, String>): SystemContracts =
    requireNotNull(SystemContracts.fromEthConfig(systemContracts)) {
      "system-contracts must define every one of ${SystemContracts.ETH_CONFIG_KEYS}, " +
        "except both Amsterdam builder contracts before Amsterdam: $systemContracts"
    }

  /** The activation timestamps of the l2-execution forks of this prover and of [new]. */
  val l2ExecutionForkActivationTimestamps: List<Instant>
    get() = listOfNotNull(this, new).flatMap { prover ->
      prover.l2Execution?.forks.orEmpty().map { it.activationTimestamp }
    }

  fun reified(): ProversConfig {
    val mergedSwitchBlockNumberInclusive = switchBlockNumberInclusive ?: new?.switchBlockNumberInclusive
    val mergedSwitchBlockTimestamp = switchBlockTimestamp ?: new?.switchBlockTimestamp
    require(!(mergedSwitchBlockNumberInclusive != null && mergedSwitchBlockTimestamp != null)) {
      "Only one of switchBlockNumberInclusive and switchBlockTimestamp may be set in [prover] config"
    }
    if (mergedSwitchBlockTimestamp != null || mergedSwitchBlockNumberInclusive != null) {
      requireNotNull(this.new) {
        "prover.new must be configured if either switchBlockNumberInclusive or switchBlockTimestamp is set"
      }
    }
    if (this.type == ProverType.RISCV && this.new != null) {
      require(this.new.type == ProverType.RISCV) {
        "Prover type of new must be RISCV if the current prover type is RISCV"
      }
      require(this.l2Execution?.forks.isNullOrEmpty() && this.new.l2Execution?.forks.isNullOrEmpty()) {
        "l2Execution.forks cannot be combined with a switch from a RISC-V prover to another one: " +
          "list every fork in l2Execution.forks instead"
      }
      require(this.new.forkName == this.forkName) {
        "new.forkName must be forkName in a switch from a RISC-V prover to another one: " +
          "it changes the guests, not the fork. List a new fork in l2Execution.forks instead"
      }
      require(this.new.l2Execution?.systemContracts == null) {
        "new.l2Execution.systemContracts cannot be set in a switch from a RISC-V prover to another one: " +
          "the system contracts belong to the EVM fork, so the new prover keeps those of l2Execution"
      }
    }
    // A switch between RISC-V provers changes the guests, not the EVM fork: the new prover keeps the system contracts.
    val next = if (this.type == ProverType.RISCV && this.new?.l2Execution != null) {
      this.new.copy(l2Execution = this.new.l2Execution.copy(systemContracts = this.l2Execution?.systemContracts))
    } else {
      this.new
    }
    validateProverToml(this)
    next?.run(::validateProverToml)

    fun buildGenericProverConfig(proverToml: ProverToml): ProverConfig {
      return ProverConfig(
        preRiscvConfig = if (proverToml.type == ProverType.PRE_RISCV) {
          toPreRiscvProverConfig(proverToml)
        } else {
          null
        },
        riscvConfig = if (proverToml.type == ProverType.RISCV) {
          toProverConfig(proverToml)
        } else {
          null
        },
      )
    }

    return ProversConfig(
      currentProver = buildGenericProverConfig(this),
      nextProver = next?.let { buildGenericProverConfig(it) },
      switchBlockNumberInclusive = mergedSwitchBlockNumberInclusive,
      switchBlockTimestamp = mergedSwitchBlockTimestamp,
      enableRequestFilesCleanup = this.enableRequestFilesCleanup,
    )
  }
}
