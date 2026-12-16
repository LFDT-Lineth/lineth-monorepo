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
        .isEqualTo(ConflationConfig.L2Executions(blocksLimit = 2u, uncompressedDataLimit = 300UL))
      assertThat(configs.conflation.rollup?.uncompressedDataLimit).isEqualTo(300UL)
      assertThat(configs.proversConfig.currentProver.preRiscvConfig).isNull()
      configs.proversConfig.currentProver.riscvConfig!!.l2Execution.also { execution ->
        assertThat(execution.forkName).isEqualTo("Osaka")
        assertThat(execution.fileBased!!.requestsDirectory)
          .isEqualTo(Path.of("/data/prover/riscv/execution/requests"))
      }
      assertThat(configs.l1Submission.disabled).isTrue()
      assertThat(configs.messageAnchoring?.disabled).isTrue()
      assertThat(configs.forcedTransactions?.disabled).isTrue()
    }
  }

  @Test
  fun `should parse the zkEVM to RISC-V switch coordinator overrides`() {
    loadConfigs(
      coordinatorConfigFiles =
      listOf(
        Path.of("../../docker/config/coordinator/coordinator-config-v2.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-v2-override-local-dev.toml"),
        Path.of("../../docker/config/coordinator/coordinator-config-riscv-switch.toml"),
      ),
      tracesLimitsFileV5 = Path.of("../../docker/config/common/traces-limits-v5.toml"),
      gasPriceCapTimeOfDayMultipliersFile = Path.of(
        "../../docker/config/common/gas-price-cap-time-of-day-multipliers.toml",
      ),
      enforceStrict = true,
    ).also { configs ->
      assertThat(configs.proversConfig.currentProver.preRiscvConfig).isNotNull()
      configs.proversConfig.nextProver!!.riscvConfig!!.rollupAggregation.also { aggregation ->
        assertThat(aggregation.fileBased!!.requestsDirectory)
          .isEqualTo(Path.of("/data/prover/riscv/aggregation/requests"))
      }
      assertThat(configs.conflation.l2Executions).isEqualTo(ConflationConfig.L2Executions(blocksLimit = 2u))
      assertThat(configs.l1Submission.disabled).isFalse()
    }
  }
}
