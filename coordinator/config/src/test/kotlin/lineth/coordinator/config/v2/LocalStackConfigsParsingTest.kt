package lineth.coordinator.config.v2

import lineth.coordinator.config.v2.toml.loadConfigs
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import org.junit.jupiter.api.io.TempDir
import java.nio.file.Path
import kotlin.io.path.writeText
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
    ).also { configs ->
      assertThat(configs.protocol.l1.contractAddress).isEqualTo("0xDc64a140Aa3E981100a9becA4E685f962f0cF6C9")
      assertThat(configs.conflation.riscvStartingBlockTimestampInclusive).isEqualTo(Instant.fromEpochSeconds(0))
      // the batch uncompressed data limit is not set: it falls back to the one of conflation.rollup
      assertThat(configs.conflation.l2Executions)
        .isEqualTo(ConflationConfig.L2Executions(blocksLimit = 2u, uncompressedDataLimit = 100_000UL))
      assertThat(configs.conflation.rollup?.uncompressedDataLimit).isEqualTo(100_000UL)
      assertThat(configs.proversConfig.currentProver.preRiscvConfig).isNull()
      configs.proversConfig.currentProver.riscvConfig!!.l2Execution.also { execution ->
        assertThat(execution.forkName).isEqualTo("Osaka")
        assertThat(execution.fileBased!!.requestsDirectory)
          .isEqualTo(Path.of("/data/prover/riscv/execution/requests"))
      }
      assertThat(configs.forcedTransactions?.disabled).isTrue()
    }
  }

  @Test
  fun `should parse zkEVM to RISC-V migration coordinator overrides`(@TempDir tempDir: Path) {
    // the cutover file that make start-env-with-riscv-migration writes at stack start
    val cutoverConfig = tempDir.resolve("coordinator-config-riscv-migration-cutover.toml").also {
      it.writeText(
        """
        [conflation]
        riscv-starting-block-timestamp-inclusive = 1800000000
        [conflation.proof-aggregation]
        timestamp-based-hard-forks = [1800000000]
        [prover.new]
        switch-block-timestamp = 1800000000
        """.trimIndent(),
      )
    }
    loadConfigs(
      coordinatorConfigFiles =
      listOf(
        Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-riscv.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-riscv-migration.toml"),
        cutoverConfig,
      ),
      tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
      gasPriceCapTimeOfDayMultipliersFile = Path.of(
        "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
      ),
      enforceStrict = true,
    ).also { configs ->
      val cutover = Instant.fromEpochSeconds(1_800_000_000)
      assertThat(configs.conflation.riscvStartingBlockTimestampInclusive).isEqualTo(cutover)
      assertThat(configs.conflation.proofAggregation.timestampBasedHardForks).containsExactly(cutover)
      assertThat(configs.conflation.proofAggregation.waitTargetBlockL1Finalization).isTrue()
      assertThat(configs.proversConfig.currentProver.preRiscvConfig).isNotNull()
      assertThat(configs.proversConfig.switchBlockTimestamp).isEqualTo(cutover)
      assertThat(configs.proversConfig.nextProver!!.riscvConfig).isNotNull()
      assertThat(configs.database.schemaVersion).isEqualTo(5)
      assertThat(configs.forcedTransactions?.disabled).isTrue()
    }
  }
}
