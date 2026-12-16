package lineth.coordinator.config.v2.toml

import linea.config.docs.ConfigDoc
import linea.config.docs.ConfigSection
import linea.ethapi.SystemContracts
import lineth.coordinator.config.v2.FileBasedProverConfig
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.GuestConfig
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
    description = "L2 EVM fork of the blocks before the first `guest-upgrades` entry that sets a `fork-name`, " +
      "included in RISC-V execution proof requests: \"Osaka\" or \"Amsterdam\". Left out in a `prover.new` that " +
      "follows a riscv prover, which keeps the guests.",
    example = "Osaka",
  )
  val forkName: String? = null,
  @param:ConfigDoc(
    description = "Version for the RISC-V proving system.",
    example = "0xabcdef1234567890",
  )
  val provingSystemVersion: String? = null,
  @param:ConfigDoc(
    description = "RISC-V only. The guest changes after the guests of `l2-execution`, `rollup` and " +
      "`rollup-aggregation`, in activation order. Each entry has an `activation-timestamp` and sets at least one of " +
      "`l2-execution-program-id`, `rollup-program-id` and `rollup-aggregation-program-id`; a guest it leaves out " +
      "stays the same. An entry that starts a new L2 EVM fork also sets its `fork-name`, its `system-contracts` " +
      "and `l2-execution-program-id`. Each proof is requested from the guests in effect at its first block, so " +
      "every activation timestamp must also be in `conflation.proof-aggregation.timestamp-based-hard-forks`. " +
      "Guests are released apart from the prover: a `prover.new` that follows a riscv prover upgrades the prover " +
      "and keeps these guests.",
    default = "[]",
  )
  val guestUpgrades: List<GuestUpgradeToml> = emptyList(),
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
      "Mutually exclusive with switchBlockNumberInclusive. Required, and must be a " +
      "`conflation.proof-aggregation.timestamp-based-hard-forks` entry, in a switch between riscv provers.",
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
      description = "Guest program identifier of the l2-execution guest, until a `guest-upgrades` entry changes it. " +
        "Left out in a `prover.new` that follows a riscv prover, which keeps the guests.",
      example = "0xabcdef1234567890",
    )
    val programId: String? = null,
    @param:ConfigDoc(
      description = "System contracts of `fork-name`, keyed by their `eth_config` names. Required for riscv, " +
        "except in a `prover.new` that follows a riscv prover, which keeps the guests. " +
        "At startup the coordinator checks them, and those of the forks in `guest-upgrades`, against the node's " +
        "`eth_config`.",
      example = "{ BEACON_ROOTS_ADDRESS = \"0x000f3df6d732807ef1319fb7b8bb8522d0beac02\", ... }",
    )
    val systemContracts: Map<String, String>? = null,
  ) {
    fun toFileBasedProverConfigToml(): FileBasedProverConfigToml =
      FileBasedProverConfigToml(fsRequestsDirectory, fsResponsesDirectory, programId)
  }

  data class GuestUpgradeToml(
    @param:ConfigDoc(
      description = "Timestamp of the first block proven with the guests of this entry. Must be later than the " +
        "previous entry's and listed in `conflation.proof-aggregation.timestamp-based-hard-forks`.",
      example = "2027-03-01T00:00:00Z",
    )
    val activationTimestamp: Instant,
    @param:ConfigDoc(
      description = "Guest program identifier of the l2-execution guest from `activation-timestamp`. " +
        "Required when the entry sets `fork-name`. Left out, the l2-execution guest stays the same.",
      example = "0xabcdef1234567890",
    )
    val l2ExecutionProgramId: String? = null,
    @param:ConfigDoc(
      description = "Guest program identifier of the rollup guest from `activation-timestamp`. " +
        "Left out, the rollup guest stays the same.",
      example = "0xabcdef1234567890",
    )
    val rollupProgramId: String? = null,
    @param:ConfigDoc(
      description = "Guest program identifier of the rollup-aggregation guest from `activation-timestamp`. " +
        "Left out, the rollup-aggregation guest stays the same.",
      example = "0xabcdef1234567890",
    )
    val rollupAggregationProgramId: String? = null,
    @param:ConfigDoc(
      description = "L2 EVM fork that starts at `activation-timestamp`: \"Osaka\" or \"Amsterdam\". Set together " +
        "with `system-contracts` and `l2-execution-program-id`. Left out, the fork stays the same.",
      example = "Amsterdam",
    )
    val forkName: String? = null,
    @param:ConfigDoc(
      description = "System contracts of `fork-name`, keyed by their `eth_config` names. Set together with " +
        "`fork-name`. At startup the coordinator checks them against the node's `eth_config`.",
      example = "{ BEACON_ROOTS_ADDRESS = \"0x000f3df6d732807ef1319fb7b8bb8522d0beac02\", ... }",
    )
    val systemContracts: Map<String, String>? = null,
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

  private fun toProverConfig(t: ProverToml): RiscvProverConfig {
    val l2Execution = t.toRiscvProverConfig(
      t.l2Execution!!.toFileBasedProverConfigToml(),
      t.l2Execution.programId!!,
      t.forkName!!,
    ).copy(systemContracts = parseSystemContracts(t.l2Execution.systemContracts!!))
    return RiscvProverConfig(
      l2Execution = l2Execution.withLaterGuests(t.guestUpgrades, GuestUpgradeToml::l2ExecutionProgramId),
      rollup = t.toRiscvProverConfig(t.rollup!!, t.rollup.programId!!, t.forkName)
        .withLaterGuests(t.guestUpgrades, GuestUpgradeToml::rollupProgramId),
      rollupAggregation = t.toRiscvProverConfig(t.rollupAggregation!!, t.rollupAggregation.programId!!, t.forkName)
        .withLaterGuests(t.guestUpgrades, GuestUpgradeToml::rollupAggregationProgramId),
      transport = t.transport,
    )
  }

  /** Every [upgrades] entry, as the guest of this proof type it puts in effect: what it leaves out stays the same. */
  private fun FileBasedRiscvProverConfig.withLaterGuests(
    upgrades: List<GuestUpgradeToml>,
    programIdOf: (GuestUpgradeToml) -> String?,
  ): FileBasedRiscvProverConfig {
    val laterGuests = upgrades.runningFold(guestAt(Instant.DISTANT_PAST)) { previous, upgrade ->
      GuestConfig(
        activationTimestamp = upgrade.activationTimestamp,
        programId = programIdOf(upgrade) ?: previous.programId,
        forkName = upgrade.forkName ?: previous.forkName,
        systemContracts = previous.systemContracts?.let { current ->
          upgrade.systemContracts?.let(::parseSystemContracts) ?: current
        },
      )
    }.drop(1)
    return copy(laterGuests = laterGuests)
  }

  private fun requireFsDirectories(vararg blocks: FileBasedProverConfigToml) {
    require(blocks.all { it.fsRequestsDirectory != null && it.fsResponsesDirectory != null }) {
      "fs-requests-directory and fs-responses-directory are required for transport=" +
        RiscvProverConfig.FILE_TRANSPORT
    }
  }

  fun validateProverToml(proverToml: ProverToml) {
    when (proverToml.type) {
      ProverType.PRE_RISCV -> {
        require(proverToml.guestUpgrades.isEmpty()) {
          "Prover type of PRE-RISCV cannot configure guestUpgrades: guests are a RISC-V concept"
        }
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
        validateGuestUpgrades(proverToml.forkName, proverToml.guestUpgrades)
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

  private fun validateGuestUpgrades(forkName: String, upgrades: List<GuestUpgradeToml>) {
    upgrades.zipWithNext().forEach { (previous, next) ->
      require(next.activationTimestamp > previous.activationTimestamp) {
        "guestUpgrades must be in strictly increasing activation-timestamp order: " +
          "${next.activationTimestamp} follows ${previous.activationTimestamp}"
      }
    }
    var currentForkName = forkName
    upgrades.forEach { upgrade ->
      val at = upgrade.activationTimestamp
      require(
        listOfNotNull(
          upgrade.l2ExecutionProgramId,
          upgrade.rollupProgramId,
          upgrade.rollupAggregationProgramId,
        ).isNotEmpty(),
      ) {
        "guestUpgrades entry at $at must set at least one of l2ExecutionProgramId, rollupProgramId and " +
          "rollupAggregationProgramId"
      }
      require((upgrade.forkName == null) == (upgrade.systemContracts == null)) {
        "guestUpgrades entry at $at must set forkName and systemContracts together: the system contracts belong " +
          "to the EVM fork"
      }
      if (upgrade.forkName != null) {
        require(upgrade.forkName != currentForkName) {
          "guestUpgrades entry at $at sets forkName=${upgrade.forkName}, the fork already in effect"
        }
        require(upgrade.l2ExecutionProgramId != null) {
          "guestUpgrades entry at $at starts fork ${upgrade.forkName}, so it must set l2ExecutionProgramId: " +
            "each fork has its own l2-execution guest"
        }
        currentForkName = upgrade.forkName
      }
    }
  }

  private fun parseSystemContracts(systemContracts: Map<String, String>): SystemContracts =
    requireNotNull(SystemContracts.fromEthConfig(systemContracts)) {
      "system-contracts must define every one of ${SystemContracts.ETH_CONFIG_KEYS}, " +
        "except both Amsterdam builder contracts before Amsterdam: $systemContracts"
    }

  /** The activation timestamps of the guest upgrades of this prover and of [new]. */
  val guestUpgradeActivationTimestamps: List<Instant>
    get() = listOfNotNull(this, new).flatMap { prover -> prover.guestUpgrades.map { it.activationTimestamp } }

  /**
   * A switch between RISC-V provers upgrades the prover, not the guests, which are released on their own: [newProver]
   * proves with the guests of this prover, guestUpgrades included, and leaves them out.
   */
  private fun withGuestsOfThisProver(newProver: ProverToml, switchTimestamp: Instant?): ProverToml {
    require(newProver.type == ProverType.RISCV) {
      "Prover type of new must be RISCV if the current prover type is RISCV"
    }
    require(switchTimestamp != null) {
      "A switch between RISC-V provers must set switchBlockTimestamp, so it can be a timestamp-based hard fork"
    }
    val newGuestSettings = listOfNotNull(
      newProver.forkName,
      newProver.l2Execution?.programId,
      newProver.l2Execution?.systemContracts,
      newProver.rollup?.programId,
      newProver.rollupAggregation?.programId,
    )
    require(newGuestSettings.isEmpty() && newProver.guestUpgrades.isEmpty()) {
      "prover.new upgrades the RISC-V prover, not its guests: leave out its forkName, programIds, systemContracts " +
        "and guestUpgrades, which it keeps from prover. Schedule guest changes in prover.guestUpgrades"
    }
    return newProver.copy(
      forkName = forkName,
      guestUpgrades = guestUpgrades,
      l2Execution = (newProver.l2Execution ?: L2ExecutionProverConfigToml())
        .copy(programId = l2Execution?.programId, systemContracts = l2Execution?.systemContracts),
      rollup = (newProver.rollup ?: FileBasedProverConfigToml()).copy(programId = rollup?.programId),
      rollupAggregation = (newProver.rollupAggregation ?: FileBasedProverConfigToml())
        .copy(programId = rollupAggregation?.programId),
    )
  }

  /** The switch timestamp of a switch between RISC-V provers, which must be a timestamp-based hard fork. */
  val riscvProverSwitchTimestamp: Instant?
    get() = (switchBlockTimestamp ?: new?.switchBlockTimestamp)
      .takeIf { type == ProverType.RISCV && new?.type == ProverType.RISCV }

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
    val next = if (this.type == ProverType.RISCV && this.new != null) {
      withGuestsOfThisProver(this.new, mergedSwitchBlockTimestamp)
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
