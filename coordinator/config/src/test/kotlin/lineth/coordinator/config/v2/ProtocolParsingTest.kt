package lineth.coordinator.config.v2

import linea.kotlin.decodeHex
import lineth.coordinator.config.v2.toml.ProtocolToml
import lineth.coordinator.config.v2.toml.parseConfig
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class ProtocolParsingTest {
  companion object {
    val toml =
      """
      [protocol.genesis]
      genesis-state-root-hash = "0x0000000000000000000000000000000000000000000000000000000000000001"
      genesis-shnarf = "0x0000000000000000000000000000000000000000000000000000000000000002"
      [protocol.l1]
      contract-address = "0x0000000000000000000000000000000000000001"
      block-time = "PT2S"
      [protocol.l2]
      contract-address = "0x0000000000000000000000000000000000000002"
      contract-deployment-block-number = 1
      """.trimIndent()

    val config =
      ProtocolToml(
        genesis =
        ProtocolToml.Genesis(
          genesisStateRootHash = "0x0000000000000000000000000000000000000000000000000000000000000001".decodeHex(),
          genesisShnarf = "0x0000000000000000000000000000000000000000000000000000000000000002".decodeHex(),
        ),
        l1 =
        ProtocolToml.Layer1Config(
          contractAddress = "0x0000000000000000000000000000000000000001",
          blockTime = 2.seconds,
          contractDeploymentBlockNumber = null,
        ),
        l2 =
        ProtocolToml.Layer2Config(
          contractAddress = "0x0000000000000000000000000000000000000002",
          contractDeploymentBlockNumber = 1UL,
        ),
      )

    val tomlMinimal =
      """
      [protocol.genesis]
      genesis-state-root-hash = "0x0000000000000000000000000000000000000000000000000000000000000001"
      genesis-shnarf = "0x0000000000000000000000000000000000000000000000000000000000000002"
      [protocol.l1]
      contract-address = "0x0000000000000000000000000000000000000001"
      [protocol.l2]
      contract-address = "0x0000000000000000000000000000000000000002"
      """.trimIndent()

    val configMinimal =
      ProtocolToml(
        genesis =
        ProtocolToml.Genesis(
          genesisStateRootHash = "0x0000000000000000000000000000000000000000000000000000000000000001".decodeHex(),
          genesisShnarf = "0x0000000000000000000000000000000000000000000000000000000000000002".decodeHex(),
        ),
        l1 =
        ProtocolToml.Layer1Config(
          contractAddress = "0x0000000000000000000000000000000000000001",
          blockTime = 12.seconds,
          contractDeploymentBlockNumber = null,
        ),
        l2 =
        ProtocolToml.Layer2Config(
          contractAddress = "0x0000000000000000000000000000000000000002",
          contractDeploymentBlockNumber = null,
        ),
      )
  }

  internal data class WrapperConfig(val protocol: ProtocolToml)

  @Test
  fun `should parse protocol full configs`() {
    assertThat(parseConfig<WrapperConfig>(toml).protocol)
      .isEqualTo(config)
  }

  @Test
  fun `should parse protocol minimal configs`() {
    assertThat(parseConfig<WrapperConfig>(tomlMinimal).protocol)
      .isEqualTo(configMinimal)
  }

  @Test
  fun `should parse and reify the evm forks`() {
    val toml =
      """
      $tomlMinimal
      evm-forks = [
        { activation-timestamp = "2027-01-01T00:00:00Z", system-contracts = { BEACON_ROOTS_ADDRESS = "0x01", HISTORY_STORAGE_ADDRESS = "0x02" } },
      ]
      """.trimIndent()

    assertThat(parseConfig<WrapperConfig>(toml).protocol.reified().l2.evmForks).containsExactly(
      ProtocolConfig.EvmFork(
        activationTimestamp = Instant.parse("2027-01-01T00:00:00Z"),
        systemContracts = mapOf("BEACON_ROOTS_ADDRESS" to "0x01", "HISTORY_STORAGE_ADDRESS" to "0x02"),
      ),
    )
  }
}
