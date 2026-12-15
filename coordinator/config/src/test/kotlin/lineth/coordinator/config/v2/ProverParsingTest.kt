package lineth.coordinator.config.v2

import linea.ethapi.SystemContracts
import lineth.coordinator.config.v2.toml.ProverToml
import lineth.coordinator.config.v2.toml.ProverToml.FileBasedProverConfigToml
import lineth.coordinator.config.v2.toml.ProverToml.L2ExecutionProverConfigToml
import lineth.coordinator.config.v2.toml.parseConfig
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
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

    val tomlWithForks =
      tomlMinimal.replace("fork-name = \"amsterdam\"", "fork-name = \"Osaka\"") + "\n" +
        """
        [[prover.l2-execution.forks]]
        fork-name = "Amsterdam"
        activation-timestamp = 1758083127
        program-id = "0xdeadbeef4"
        system-contracts = $amsterdamSystemContractsToml
        [[prover.l2-execution.forks]]
        fork-name = "Bogota"
        activation-timestamp = 1758083200
        program-id = "0xdeadbeef5"
        system-contracts = $amsterdamSystemContractsToml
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

  // --- l2-execution forks ---

  @Test
  fun `should parse the l2-execution forks`() {
    val l2Execution = parseConfig<WrapperConfig>(tomlWithForks).prover.reified()
      .currentProver.riscvConfig!!.l2Execution
    val osaka = SystemContracts.fromEthConfig(osakaSystemContracts)!!
    val amsterdam = SystemContracts.fromEthConfig(amsterdamSystemContracts)!!
    val amsterdamFork = GuestForkConfig("Amsterdam", Instant.fromEpochSeconds(1758083127), "0xdeadbeef4", amsterdam)
    val bogotaFork = GuestForkConfig("Bogota", Instant.fromEpochSeconds(1758083200), "0xdeadbeef5", amsterdam)

    assertThat(l2Execution.laterForks).containsExactly(amsterdamFork, bogotaFork)
    assertThat(l2Execution.forkAt(Instant.fromEpochSeconds(1758083126)))
      .isEqualTo(GuestForkConfig("Osaka", Instant.DISTANT_PAST, "0xdeadbeef1", osaka))
    assertThat(l2Execution.forkAt(Instant.fromEpochSeconds(1758083127))).isEqualTo(amsterdamFork)
    assertThat(l2Execution.forkAt(Instant.fromEpochSeconds(1758083300))).isEqualTo(bogotaFork)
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
  fun `should reject l2-execution forks out of activation order`() {
    val prover = parseConfig<WrapperConfig>(tomlWithForks.replace("1758083200", "1758083127")).prover

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("l2Execution.forks must be in strictly increasing activation-timestamp order")
  }

  @Test
  fun `should reject l2-execution forks combined with a riscv to riscv switch`() {
    val riscvNew = configMinimal.copy(switchBlockTimestamp = Instant.fromEpochSeconds(1758083300))
    val prover = parseConfig<WrapperConfig>(tomlWithForks).prover.copy(new = riscvNew)

    assertThatThrownBy { prover.reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("l2Execution.forks cannot be combined with a switch from a RISC-V prover to another one")
  }

  @Test
  fun `should keep the system contracts of the current prover in a riscv to riscv switch`() {
    val newGuests = configMinimal.copy(
      switchBlockTimestamp = Instant.fromEpochSeconds(1758083300),
      l2Execution = configMinimal.l2Execution!!.copy(programId = "0xdeadbeef4", systemContracts = null),
    )

    val nextL2Execution = configMinimal.copy(new = newGuests).reified().nextProver!!.riscvConfig!!.l2Execution
    assertThat(nextL2Execution.programId).isEqualTo("0xdeadbeef4")
    assertThat(nextL2Execution.systemContracts).isEqualTo(SystemContracts.fromEthConfig(osakaSystemContracts))

    val newWithSystemContracts = newGuests.copy(l2Execution = configMinimal.l2Execution)
    assertThatThrownBy { configMinimal.copy(new = newWithSystemContracts).reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("new.l2Execution.systemContracts cannot be set in a switch from a RISC-V prover")
  }

  @Test
  fun `should reject a riscv to riscv switch that changes the fork`() {
    val newFork = configMinimal.copy(
      switchBlockTimestamp = Instant.fromEpochSeconds(1758083300),
      forkName = "Bogota",
      l2Execution = configMinimal.l2Execution!!.copy(systemContracts = null),
    )

    assertThatThrownBy { configMinimal.copy(new = newFork).reified() }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("new.forkName must be forkName in a switch from a RISC-V prover to another one")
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
