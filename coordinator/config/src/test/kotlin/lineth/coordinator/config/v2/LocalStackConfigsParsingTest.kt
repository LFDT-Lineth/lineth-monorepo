package lineth.coordinator.config.v2

import lineth.coordinator.config.v2.toml.loadConfigs
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import java.nio.file.Path
import kotlin.time.Instant

class LocalStackConfigsParsingTest {
  @Test
  fun `should keep local stack testing configs updated with the code`() {
    // Just assert that Files have been loaded and parsed correctly
    // This is to prevent Code changes in coordinator and forgetting to update config files used in the local stack
    loadConfigs(
      coordinatorConfigFiles =
      listOf(
        Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
      ),
      tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
      gasPriceCapTimeOfDayMultipliersFile = Path.of(
        "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
      ),
      enforceStrict = true,
    ).also { configs ->
      // just small assertion to ensure that the configs are loaded and overridden correctly
      assertThat(configs.database.host).isEqualTo("127.0.0.1")
    }
  }

  @Test
  fun `should parse RISC-V coordinator overrides`() {
    // Set by start-env-with-riscv.
    val amsterdamTime = Instant.parse("2026-01-01T00:05:00Z")
    val properties = mapOf(
      "R5_AMSTERDAM_TIME" to amsterdamTime.toString(),
      "R5_L2_EXECUTION_AMSTERDAM_PROGRAM_ID" to "0x" + "ab".repeat(32),
    )
    properties.forEach(System::setProperty)
    val configs = try {
      loadConfigs(
        coordinatorConfigFiles =
        listOf(
          Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
          Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
          Path.of("../../docker/config/coordinator/coordinator-config-riscv.toml"),
        ),
        tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
        gasPriceCapTimeOfDayMultipliersFile = Path.of(
          "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
        ),
        enforceStrict = true,
      )
    } finally {
      properties.keys.forEach(System::clearProperty)
    }
    assertThat(configs.protocol.l1.contractAddress).isEqualTo("0xCf7Ed3AccA5a467e9e704C703E8D87F634fB0Fc9")
    assertThat(configs.conflation.riscvStartingBlockTimestampInclusive).isEqualTo(Instant.fromEpochSeconds(0))
    assertThat(configs.conflation.l2Executions).isEqualTo(ConflationConfig.L2Executions(blocksLimit = 2u))
    assertThat(configs.proversConfig.currentProver.preRiscvConfig).isNull()
    configs.proversConfig.currentProver.riscvConfig!!.l2Execution.also { execution ->
      assertThat(execution.forkName).isEqualTo("Osaka")
      assertThat(execution.laterGuests.single().forkName).isEqualTo("Amsterdam")
      assertThat(execution.laterGuests.single().activationTimestamp).isEqualTo(amsterdamTime)
      assertThat(execution.fileBased!!.requestsDirectory)
        .isEqualTo(Path.of("/data/prover/riscv/execution/requests"))
    }
    assertThat(configs.l1Submission.disabled).isTrue()
    assertThat(configs.messageAnchoring?.disabled).isTrue()
    assertThat(configs.forcedTransactions?.disabled).isTrue()
  }
}
