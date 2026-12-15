package lineth.coordinator.config.v2

import linea.ethapi.SystemContracts
import lineth.coordinator.config.v2.toml.ProverToml
import lineth.coordinator.config.v2.toml.ProverToml.FileBasedProverConfigToml
import lineth.coordinator.config.v2.toml.ProverToml.L2ExecutionProverConfigToml
import lineth.coordinator.config.v2.toml.parseConfig
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import java.nio.file.Path
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class ProverParsingTest {
  companion object {
    val osakaSystemContracts = mapOf(
      "BEACON_ROOTS_ADDRESS" to "0x000f3df6d732807ef1319fb7b8bb8522d0beac02",
      "HISTORY_STORAGE_ADDRESS" to "0x0000f90827f1c53a10cb7a02335b175320002935",
      "DEPOSIT_CONTRACT_ADDRESS" to "0x00000000219ab540356cbb839cbe05303d7705fa",
      "WITHDRAWAL_REQUEST_PREDEPLOY_ADDRESS" to "0x00000961ef480eb55e80d19ad83579a64c007002",
      "CONSOLIDATION_REQUEST_PREDEPLOY_ADDRESS" to "0x0000bbddc7ce488642fb579f8b00f3a590007251",
    )
    val amsterdamSystemContracts = osakaSystemContracts +
      mapOf(
        "BUILDER_DEPOSIT_CONTRACT_ADDRESS" to "0x0000bff46984e3725691fa540a8c7589300d8282",
        "BUILDER_EXIT_CONTRACT_ADDRESS" to "0x000064d678505ad48f8ccb093bc65613800e8282",
      )

    private fun Map<String, String>.toInlineToml() =
      entries.joinToString(", ", prefix = "{ ", postfix = " }") { (key, value) -> "$key = \"$value\"" }

    val osakaSystemContractsToml = osakaSystemContracts.toInlineToml()
    val amsterdamSystemContractsToml = amsterdamSystemContracts.toInlineToml()

    val preRiscvToml =
      """
      [prover]
      type = "pre_riscv"
      fs-inprogress-request-writing-suffix = ".coordinator_writing_request"
      fs-inprogress-proving-suffix-pattern = "\\.inprogress\\.prover_is_proving.*"
      fs-polling-interval = "PT1S"
      fs-polling-timeout = "PT10M"
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"

      [prover.new]
      switch-block-number-inclusive=1000
      [prover.new.execution]
      fs-requests-directory = "/data/prover/v3/execution/requests"
      fs-responses-directory = "/data/prover/v3/execution/responses"
      [prover.new.blob-compression]
      fs-requests-directory = "/data/prover/v3/compression/requests"
      fs-responses-directory = "/data/prover/v3/compression/responses"
      [prover.new.proof-aggregation]
      fs-requests-directory = "/data/prover/v3/aggregation/requests"
      fs-responses-directory = "/data/prover/v3/aggregation/responses"
      """.trimIndent()

    val preRiscvTomlWithCleanupEnabled =
      """
      [prover]
      enable-request-files-cleanup = true
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"
      """.trimIndent()

    val preRiscvConfig =
      ProverToml(
        fsInprogressRequestWritingSuffix = ".coordinator_writing_request",
        fsInprogressProvingSuffixPattern = "\\.inprogress\\.prover_is_proving.*",
        fsPollingInterval = 1.seconds,
        fsPollingTimeout = 10.minutes,
        execution = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/execution/requests",
          fsResponsesDirectory = "/data/prover/v2/execution/responses",
        ),
        blobCompression = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/compression/requests",
          fsResponsesDirectory = "/data/prover/v2/compression/responses",
        ),
        proofAggregation = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/aggregation/requests",
          fsResponsesDirectory = "/data/prover/v2/aggregation/responses",
        ),
        new =
        ProverToml(
          switchBlockNumberInclusive = 1_000u,
          execution = FileBasedProverConfigToml(
            fsRequestsDirectory = "/data/prover/v3/execution/requests",
            fsResponsesDirectory = "/data/prover/v3/execution/responses",
          ),
          blobCompression = FileBasedProverConfigToml(
            fsRequestsDirectory = "/data/prover/v3/compression/requests",
            fsResponsesDirectory = "/data/prover/v3/compression/responses",
          ),
          proofAggregation = FileBasedProverConfigToml(
            fsRequestsDirectory = "/data/prover/v3/aggregation/requests",
            fsResponsesDirectory = "/data/prover/v3/aggregation/responses",
          ),
        ),
      )

    val preRiscvTomlMinimal =
      """
      [prover]
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"
      """.trimIndent()

    val preRiscvConfigMinimal =
      ProverToml(
        fsInprogressRequestWritingSuffix = ".inprogress_coordinator_writing",
        fsInprogressProvingSuffixPattern = "\\.inprogress\\.prover.*",
        execution = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/execution/requests",
          fsResponsesDirectory = "/data/prover/v2/execution/responses",
        ),
        blobCompression = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/compression/requests",
          fsResponsesDirectory = "/data/prover/v2/compression/responses",
        ),
        proofAggregation = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/aggregation/requests",
          fsResponsesDirectory = "/data/prover/v2/aggregation/responses",
        ),
        switchBlockNumberInclusive = null,
        new = null,
      )

    val preRiscvConfigWithCleanupEnabled = preRiscvConfigMinimal.copy(enableRequestFilesCleanup = true)

    val toml =
      """
      [prover]
      type = "riscv"
      proving-system-version = "0xabcdef123"
      fork-name = "amsterdam"
      fs-polling-interval = "PT1S"
      fs-polling-timeout = "PT10M"
      fs-inprogress-request-writing-suffix = ".inprogress_coordinator_riscv_writing"
      fs-inprogress-proving-suffix-pattern = "\\.inprogress\\.riscv-prover.*"
      enable-request-files-cleanup = true
      [prover.l2-execution]
      programId = "0xdeadbeef1"
      system-contracts = $osakaSystemContractsToml
      fs-requests-directory = "/data/riscv-prover/execution/requests"
      fs-responses-directory = "/data/riscv-prover/execution/responses"
      [prover.rollup]
      programId = "0xdeadbeef2"
      fs-requests-directory = "/data/riscv-prover/rollup/requests"
      fs-responses-directory = "/data/riscv-prover/rollup/responses"
      [prover.rollup-aggregation]
      programId = "0xdeadbeef3"
      fs-requests-directory = "/data/riscv-prover/aggregation/requests"
      fs-responses-directory = "/data/riscv-prover/aggregation/responses"
      """.trimIndent()

    val config =
      ProverToml(
        type = ProverToml.ProverType.RISCV,
        fsPollingInterval = 1.seconds,
        fsPollingTimeout = 10.minutes,
        forkName = "amsterdam",
        provingSystemVersion = "0xabcdef123",
        fsInprogressRequestWritingSuffix = ".inprogress_coordinator_riscv_writing",
        fsInprogressProvingSuffixPattern = "\\.inprogress\\.riscv-prover.*",
        enableRequestFilesCleanup = true,
        l2Execution = L2ExecutionProverConfigToml(
          programId = "0xdeadbeef1",
          systemContracts = osakaSystemContracts,
          fsRequestsDirectory = "/data/riscv-prover/execution/requests",
          fsResponsesDirectory = "/data/riscv-prover/execution/responses",
        ),
        rollup = FileBasedProverConfigToml(
          programId = "0xdeadbeef2",
          fsRequestsDirectory = "/data/riscv-prover/rollup/requests",
          fsResponsesDirectory = "/data/riscv-prover/rollup/responses",
        ),
        rollupAggregation = FileBasedProverConfigToml(
          programId = "0xdeadbeef3",
          fsRequestsDirectory = "/data/riscv-prover/aggregation/requests",
          fsResponsesDirectory = "/data/riscv-prover/aggregation/responses",
        ),
      )

    val tomlMinimal =
      """
      [prover]
      type = "riscv"
      proving-system-version = "0xabcdef123"
      fork-name = "amsterdam"
      [prover.l2-execution]
      programId = "0xdeadbeef1"
      system-contracts = $osakaSystemContractsToml
      fs-requests-directory = "/data/riscv-prover/execution/requests"
      fs-responses-directory = "/data/riscv-prover/execution/responses"
      [prover.rollup]
      programId = "0xdeadbeef2"
      fs-requests-directory = "/data/riscv-prover/rollup/requests"
      fs-responses-directory = "/data/riscv-prover/rollup/responses"
      [prover.rollup-aggregation]
      programId = "0xdeadbeef3"
      fs-requests-directory = "/data/riscv-prover/aggregation/requests"
      fs-responses-directory = "/data/riscv-prover/aggregation/responses"
      """.trimIndent()

    val configMinimal =
      ProverToml(
        type = ProverToml.ProverType.RISCV,
        forkName = "amsterdam",
        provingSystemVersion = "0xabcdef123",
        l2Execution = L2ExecutionProverConfigToml(
          programId = "0xdeadbeef1",
          systemContracts = osakaSystemContracts,
          fsRequestsDirectory = "/data/riscv-prover/execution/requests",
          fsResponsesDirectory = "/data/riscv-prover/execution/responses",
        ),
        rollup = FileBasedProverConfigToml(
          programId = "0xdeadbeef2",
          fsRequestsDirectory = "/data/riscv-prover/rollup/requests",
          fsResponsesDirectory = "/data/riscv-prover/rollup/responses",
        ),
        rollupAggregation = FileBasedProverConfigToml(
          programId = "0xdeadbeef3",
          fsRequestsDirectory = "/data/riscv-prover/aggregation/requests",
          fsResponsesDirectory = "/data/riscv-prover/aggregation/responses",
        ),
      )

    // A rollup guest fix within Osaka, the Amsterdam fork, then an l2-execution and rollup-aggregation guest fix
    // within Amsterdam.
    val tomlWithGuestUpgrades =
      tomlMinimal.replace("fork-name = \"amsterdam\"", "fork-name = \"Osaka\"") + "\n" +
        """
        [[prover.guest-upgrades]]
        activation-timestamp = 1758083100
        rollup-program-id = "0xdeadbeef6"
        [[prover.guest-upgrades]]
        activation-timestamp = 1758083127
        fork-name = "Amsterdam"
        system-contracts = $amsterdamSystemContractsToml
        l2-execution-program-id = "0xdeadbeef4"
        [[prover.guest-upgrades]]
        activation-timestamp = 1758083200
        l2-execution-program-id = "0xdeadbeef5"
        rollup-aggregation-program-id = "0xdeadbeef7"
        """.trimIndent()

    // A new prover release: a new proving system and its own directories, with the guests of the current prover.
    val riscvProverUpgradeToml =
      """
      [prover.new]
      type = "riscv"
      switch-block-timestamp = 1758083300
      proving-system-version = "0xabcdef456"
      [prover.new.l2-execution]
      fs-requests-directory = "/data/riscv-prover-v2/execution/requests"
      fs-responses-directory = "/data/riscv-prover-v2/execution/responses"
      [prover.new.rollup]
      fs-requests-directory = "/data/riscv-prover-v2/rollup/requests"
      fs-responses-directory = "/data/riscv-prover-v2/rollup/responses"
      [prover.new.rollup-aggregation]
      fs-requests-directory = "/data/riscv-prover-v2/aggregation/requests"
      fs-responses-directory = "/data/riscv-prover-v2/aggregation/responses"
      """.trimIndent()

    val switchPreRiscvToRiscvToml =
      """
      [prover]
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"
      [prover.new]
      type = "riscv"
      switch-block-timestamp = 1000
      proving-system-version = "0xabcdef123"
      fork-name = "amsterdam"
      [prover.new.l2-execution]
      programId = "0xdeadbeef1"
      system-contracts = $osakaSystemContractsToml
      fs-requests-directory = "/data/riscv-prover/execution/requests"
      fs-responses-directory = "/data/riscv-prover/execution/responses"
      [prover.new.rollup]
      programId = "0xdeadbeef2"
      fs-requests-directory = "/data/riscv-prover/rollup/requests"
      fs-responses-directory = "/data/riscv-prover/rollup/responses"
      [prover.new.rollup-aggregation]
      programId = "0xdeadbeef3"
      fs-requests-directory = "/data/riscv-prover/aggregation/requests"
      fs-responses-directory = "/data/riscv-prover/aggregation/responses"
      """.trimIndent()

    val switchPreRiscvToRiscvTomlConfig =
      ProverToml(
        execution = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/execution/requests",
          fsResponsesDirectory = "/data/prover/v2/execution/responses",
        ),
        blobCompression = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/compression/requests",
          fsResponsesDirectory = "/data/prover/v2/compression/responses",
        ),
        proofAggregation = FileBasedProverConfigToml(
          fsRequestsDirectory = "/data/prover/v2/aggregation/requests",
          fsResponsesDirectory = "/data/prover/v2/aggregation/responses",
        ),
        new = ProverToml(
          switchBlockTimestamp = Instant.fromEpochSeconds(1000),
          type = ProverToml.ProverType.RISCV,
          forkName = "amsterdam",
          provingSystemVersion = "0xabcdef123",
          l2Execution = L2ExecutionProverConfigToml(
            programId = "0xdeadbeef1",
            systemContracts = osakaSystemContracts,
            fsRequestsDirectory = "/data/riscv-prover/execution/requests",
            fsResponsesDirectory = "/data/riscv-prover/execution/responses",
          ),
          rollup = FileBasedProverConfigToml(
            programId = "0xdeadbeef2",
            fsRequestsDirectory = "/data/riscv-prover/rollup/requests",
            fsResponsesDirectory = "/data/riscv-prover/rollup/responses",
          ),
          rollupAggregation = FileBasedProverConfigToml(
            programId = "0xdeadbeef3",
            fsRequestsDirectory = "/data/riscv-prover/aggregation/requests",
            fsResponsesDirectory = "/data/riscv-prover/aggregation/responses",
          ),
        ),
      )
  }

  data class PreRiscvWrapperConfig(
    val prover: ProverToml,
  )

  @Test
  fun `should parse pre-riscv prover toml configs - full`() {
    assertThat(
      parseConfig<PreRiscvWrapperConfig>(preRiscvToml).prover,
    ).isEqualTo(preRiscvConfig)
  }

  @Test
  fun `should parse pre-riscv prover toml configs and provide defaults`() {
    assertThat(
      parseConfig<PreRiscvWrapperConfig>(preRiscvTomlMinimal).prover,
    ).isEqualTo(preRiscvConfigMinimal)
  }

  @Test
  fun `should parse pre-riscv prover toml configs with cleanup enabled`() {
    assertThat(
      parseConfig<PreRiscvWrapperConfig>(preRiscvTomlWithCleanupEnabled).prover,
    ).isEqualTo(preRiscvConfigWithCleanupEnabled)
  }

  @Test
  fun `should default pre-riscv cleanup to false when not specified`() {
    val parsed = parseConfig<PreRiscvWrapperConfig>(preRiscvTomlMinimal).prover
    assertThat(parsed.enableRequestFilesCleanup).isFalse()
  }

  @Test
  fun `should parse pre-riscv cleanup setting when explicitly set to false`() {
    val tomlWithCleanupDisabled =
      """
      [prover]
      enable-request-files-cleanup = false
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"
      """.trimIndent()

    val parsed = parseConfig<PreRiscvWrapperConfig>(tomlWithCleanupDisabled).prover
    assertThat(parsed.enableRequestFilesCleanup).isFalse()
  }

  data class WrapperConfig(
    val prover: ProverToml,
  )

  @Test
  fun `should parse prover toml configs - full`() {
    assertThat(
      parseConfig<WrapperConfig>(toml).prover,
    ).isEqualTo(config)
  }

  @Test
  fun `should parse prover toml configs and provide defaults`() {
    assertThat(
      parseConfig<WrapperConfig>(tomlMinimal).prover,
    ).isEqualTo(configMinimal)
  }

  // --- guest upgrades ---

  @Test
  fun `should put each guest upgrade in effect from its activation`() {
    val riscv = parseConfig<WrapperConfig>(tomlWithGuestUpgrades).prover.reified().currentProver.riscvConfig!!
    val osaka = SystemContracts.fromEthConfig(osakaSystemContracts)!!
    val amsterdam = SystemContracts.fromEthConfig(amsterdamSystemContracts)!!
    fun guestsAt(epochSeconds: Long) = Instant.fromEpochSeconds(epochSeconds).let { at ->
      listOf(riscv.l2Execution, riscv.rollup, riscv.rollupAggregation).map { it.guestAt(at).programId }
    }

    assertThat(guestsAt(1758083099)).containsExactly("0xdeadbeef1", "0xdeadbeef2", "0xdeadbeef3")
    assertThat(guestsAt(1758083100)).containsExactly("0xdeadbeef1", "0xdeadbeef6", "0xdeadbeef3")
    assertThat(guestsAt(1758083127)).containsExactly("0xdeadbeef4", "0xdeadbeef6", "0xdeadbeef3")
    assertThat(guestsAt(1758083200)).containsExactly("0xdeadbeef5", "0xdeadbeef6", "0xdeadbeef7")
    assertThat(riscv.l2Execution.guestAt(Instant.fromEpochSeconds(1758083126)))
      .isEqualTo(GuestConfig(Instant.fromEpochSeconds(1758083100), "0xdeadbeef1", "Osaka", osaka))
    assertThat(riscv.l2Execution.guestAt(Instant.fromEpochSeconds(1758083300)))
      .isEqualTo(GuestConfig(Instant.fromEpochSeconds(1758083200), "0xdeadbeef5", "Amsterdam", amsterdam))
    assertThat(riscv.rollup.guestAt(Instant.fromEpochSeconds(1758083300)).systemContracts).isNull()
  }

  @Test
  fun `should reject riscv l2-execution without system contracts`() {
    val prover = parseConfig<WrapperConfig>(tomlMinimal.replace("system-contracts = $osakaSystemContractsToml\n", ""))
      .prover

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("Prover type of RISCV must configure systemContracts for l2Execution")
  }

  @Test
  fun `should reject invalid guest upgrades`() {
    val amsterdamAgain = "fork-name = \"Amsterdam\"\nsystem-contracts = $amsterdamSystemContractsToml\n" +
      "rollup-aggregation-program-id"
    mapOf(
      tomlWithGuestUpgrades.replace("1758083200", "1758083127") to
        "guestUpgrades must be in strictly increasing activation-timestamp order",
      tomlWithGuestUpgrades.replace("rollup-program-id = \"0xdeadbeef6\"", "") to
        "guestUpgrades entry at 2025-09-17T04:25:00Z must set at least one of l2ExecutionProgramId",
      tomlWithGuestUpgrades.replace("system-contracts = $amsterdamSystemContractsToml\n", "") to
        "guestUpgrades entry at 2025-09-17T04:25:27Z must set forkName and systemContracts together",
      tomlWithGuestUpgrades.replace("l2-execution-program-id = \"0xdeadbeef4\"", "rollup-program-id = \"0x1\"") to
        "guestUpgrades entry at 2025-09-17T04:25:27Z starts fork Amsterdam, so it must set l2ExecutionProgramId",
      tomlWithGuestUpgrades.replace("rollup-aggregation-program-id", amsterdamAgain) to
        "guestUpgrades entry at 2025-09-17T04:26:40Z sets forkName=Amsterdam, the fork already in effect",
    ).forEach { (toml, message) ->
      assertThatThrownBy { parseConfig<WrapperConfig>(toml).prover.reified() }
        .isInstanceOf(IllegalArgumentException::class.java)
        .hasMessageContaining(message)
    }
  }

  @Test
  fun `should reject guest upgrades on a pre-riscv prover`() {
    val prover = preRiscvConfigMinimal.copy(
      guestUpgrades = listOf(ProverToml.GuestUpgradeToml(Instant.fromEpochSeconds(1000), rollupProgramId = "0x1")),
    )

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("Prover type of PRE-RISCV cannot configure guestUpgrades: guests are a RISC-V concept")
  }

  // --- switching between riscv provers ---

  @Test
  fun `should keep the guests in a switch between riscv provers`() {
    val prover = parseConfig<WrapperConfig>(tomlWithGuestUpgrades + "\n" + riscvProverUpgradeToml).prover
    val proversConfig = prover.reified()
    val current = proversConfig.currentProver.riscvConfig!!
    val next = proversConfig.nextProver!!.riscvConfig!!

    assertThat(proversConfig.switchBlockTimestamp).isEqualTo(Instant.fromEpochSeconds(1758083300))
    assertThat(next.l2Execution.provingSystemVersion).isEqualTo("0xabcdef456")
    assertThat(next.rollup.fileBased!!.requestsDirectory).isEqualTo(Path.of("/data/riscv-prover-v2/rollup/requests"))
    listOf(
      current.l2Execution to next.l2Execution,
      current.rollup to next.rollup,
      current.rollupAggregation to next.rollupAggregation,
    ).forEach { (currentGuests, nextGuests) ->
      assertThat(nextGuests.guestAt(Instant.DISTANT_PAST)).isEqualTo(currentGuests.guestAt(Instant.DISTANT_PAST))
      assertThat(nextGuests.laterGuests).isEqualTo(currentGuests.laterGuests).isNotEmpty()
    }
  }

  @Test
  fun `should reject a switch between riscv provers that sets guests or a block number`() {
    mapOf(
      riscvProverUpgradeToml.replace("[prover.new.rollup]", "[prover.new.rollup]\nprogram-id = \"0x1\"") to
        "prover.new upgrades the RISC-V prover, not its guests",
      riscvProverUpgradeToml.replace("[prover.new]", "[prover.new]\nfork-name = \"Osaka\"") to
        "prover.new upgrades the RISC-V prover, not its guests",
      riscvProverUpgradeToml.replace("switch-block-timestamp = 1758083300", "switch-block-number-inclusive = 1000") to
        "A switch between RISC-V provers must set switchBlockTimestamp",
    ).forEach { (newToml, message) ->
      assertThatThrownBy { parseConfig<WrapperConfig>(tomlMinimal + "\n" + newToml).prover.reified() }
        .isInstanceOf(IllegalArgumentException::class.java)
        .hasMessageContaining(message)
    }
  }

  // --- switching from pre-riscv to riscv provers ---

  @Test
  fun `should switch from pre-riscv to riscv prover with valid config`() {
    val proversToml = parseConfig<WrapperConfig>(switchPreRiscvToRiscvToml).prover
    assertThat(proversToml).isEqualTo(switchPreRiscvToRiscvTomlConfig)

    val proversConfig = proversToml.reified()
    assertThat(proversConfig.switchBlockTimestamp).isEqualTo(Instant.fromEpochSeconds(1000))
    assertThat(proversConfig.switchBlockNumberInclusive).isNull()

    val current = proversConfig.currentProver
    assertThat(current.preRiscvConfig).isNotNull()
    assertThat(current.riscvConfig).isNull()

    val next = proversConfig.nextProver
    assertThat(next).isNotNull()
    assertThat(next!!.preRiscvConfig).isNull()
    assertThat(next.riscvConfig).isNotNull()
    assertThat(next.riscvConfig!!.l2Execution.programId).isEqualTo("0xdeadbeef1")
    assertThat(next.riscvConfig.rollup.programId).isEqualTo("0xdeadbeef2")
    assertThat(next.riscvConfig.rollupAggregation.programId).isEqualTo("0xdeadbeef3")
  }

  @Test
  fun `should fail to switch from pre-riscv to riscv prover with invalid config`() {
    // [prover.new.rollup-aggregation] is intentionally omitted, making the riscv `new` config incomplete.
    val invalidSwitchToml =
      """
      [prover]
      type = "pre_riscv"
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"

      [prover.new]
      type = "riscv"
      switch-block-number-inclusive = 1000
      proving-system-version = "0xabcdef123"
      fork-name = "amsterdam"
      [prover.new.l2-execution]
      programId = "0xdeadbeef1"
      system-contracts = $osakaSystemContractsToml
      fs-requests-directory = "/data/riscv-prover/execution/requests"
      fs-responses-directory = "/data/riscv-prover/execution/responses"
      [prover.new.rollup]
      programId = "0xdeadbeef2"
      fs-requests-directory = "/data/riscv-prover/rollup/requests"
      fs-responses-directory = "/data/riscv-prover/rollup/responses"
      """.trimIndent()

    val prover = parseConfig<WrapperConfig>(invalidSwitchToml).prover

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("Prover type of RISCV must configure l2Execution, rollup, and rollupAggregation")
  }

  @Test
  fun `should fail to switch from riscv to pre-riscv prover`() {
    val invalidSwitchToml =
      """
      [prover]
      type = "riscv"
      switch-block-number-inclusive = 1000
      proving-system-version = "0xabcdef123"
      fork-name = "amsterdam"
      [prover.new.l2-execution]
      programId = "0xdeadbeef1"
      system-contracts = $osakaSystemContractsToml
      fs-requests-directory = "/data/riscv-prover/execution/requests"
      fs-responses-directory = "/data/riscv-prover/execution/responses"
      [prover.new.rollup]
      programId = "0xdeadbeef2"
      fs-requests-directory = "/data/riscv-prover/rollup/requests"
      fs-responses-directory = "/data/riscv-prover/rollup/responses"
      [prover.new.rollup-aggregation]
      programId = "0xdeadbeef3"
      fs-requests-directory = "/data/riscv-prover/aggregation/requests"
      fs-responses-directory = "/data/riscv-prover/aggregation/responses"
      [prover.new]
      type = "pre_riscv"
      [prover.execution]
      fs-requests-directory = "/data/prover/v2/execution/requests"
      fs-responses-directory = "/data/prover/v2/execution/responses"
      [prover.blob-compression]
      fs-requests-directory = "/data/prover/v2/compression/requests"
      fs-responses-directory = "/data/prover/v2/compression/responses"
      [prover.proof-aggregation]
      fs-requests-directory = "/data/prover/v2/aggregation/requests"
      fs-responses-directory = "/data/prover/v2/aggregation/responses"
      """.trimIndent()

    val prover = parseConfig<WrapperConfig>(invalidSwitchToml).prover

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("Prover type of new must be RISCV if the current prover type is RISCV")
  }
}
