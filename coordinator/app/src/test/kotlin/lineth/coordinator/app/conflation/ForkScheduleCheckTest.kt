package lineth.coordinator.app.conflation

import linea.ethapi.EthConfig
import linea.ethapi.ForkConfig
import linea.ethapi.SystemContracts
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.GuestConfig
import org.assertj.core.api.Assertions.assertThatCode
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import kotlin.time.Instant

class ForkScheduleCheckTest {
  private val amsterdamContracts = mapOf(
    "BEACON_ROOTS_ADDRESS" to "0x000f3df6d732807ef1319fb7b8bb8522d0beac02",
    "HISTORY_STORAGE_ADDRESS" to "0x0000f90827f1c53a10cb7a02335b175320002935",
    "DEPOSIT_CONTRACT_ADDRESS" to "0x00000000219ab540356cbb839cbe05303d7705fa",
    "WITHDRAWAL_REQUEST_PREDEPLOY_ADDRESS" to "0x00000961ef480eb55e80d19ad83579a64c007002",
    "CONSOLIDATION_REQUEST_PREDEPLOY_ADDRESS" to "0x0000bbddc7ce488642fb579f8b00f3a590007251",
    "BUILDER_DEPOSIT_CONTRACT_ADDRESS" to "0x0000bff46984e3725691fa540a8c7589300d8282",
    "BUILDER_EXIT_CONTRACT_ADDRESS" to "0x000064d678505ad48f8ccb093bc65613800e8282",
  )
  private val osakaContracts =
    amsterdamContracts - "BUILDER_DEPOSIT_CONTRACT_ADDRESS" - "BUILDER_EXIT_CONTRACT_ADDRESS"
  private val osaka = ForkConfig(activationTime = 10UL, chainId = CHAIN_ID, systemContracts = osakaContracts)
  private val amsterdam = ForkConfig(activationTime = 100UL, chainId = CHAIN_ID, systemContracts = amsterdamContracts)

  private val l2Execution = FileBasedRiscvProverConfig(
    fileBased = null,
    programId = "0x05a",
    provingSystemVersion = "riscv-local",
    forkName = "Osaka",
    systemContracts = SystemContracts.fromEthConfig(osakaContracts),
    laterGuests = listOf(
      // a guest upgrade within Osaka, which the node does not see
      GuestConfig(Instant.fromEpochSeconds(50), "0x05b", "Osaka", SystemContracts.fromEthConfig(osakaContracts)),
      GuestConfig(
        Instant.fromEpochSeconds(100),
        "0x0a3",
        "Amsterdam",
        SystemContracts.fromEthConfig(amsterdamContracts),
      ),
    ),
  )

  @Test
  fun `accepts a node on the configured forks, before and after the fork and a guest upgrade`() {
    assertThatCode {
      checkForkSchedule(EthConfig(current = osaka, next = amsterdam, last = amsterdam), CHAIN_ID, l2Execution)
      checkForkSchedule(EthConfig(current = amsterdam, next = null, last = null), CHAIN_ID, l2Execution)
      // the node does not schedule the configured fork yet
      checkForkSchedule(EthConfig(current = osaka, next = null, last = null), CHAIN_ID, l2Execution)
    }.doesNotThrowAnyException()
  }

  @Test
  fun `rejects a fork the node schedules at another time`() {
    val ethConfig = EthConfig(current = osaka, next = amsterdam.copy(activationTime = 120UL), last = null)

    assertThatThrownBy { checkForkSchedule(ethConfig, CHAIN_ID, l2Execution) }
      .hasMessageContaining(
        "eth_config schedules a fork at 1970-01-01T00:02:00Z that is not in prover.guest-upgrades",
      )
  }

  @Test
  fun `rejects a fork the node schedules at a guest upgrade within a fork`() {
    val ethConfig = EthConfig(current = osaka, next = amsterdam.copy(activationTime = 50UL), last = null)

    assertThatThrownBy { checkForkSchedule(ethConfig, CHAIN_ID, l2Execution) }
      .hasMessageContaining(
        "eth_config schedules a fork at 1970-01-01T00:00:50Z that is not in prover.guest-upgrades",
      )
  }

  @Test
  fun `rejects a node whose current fork activated at another time`() {
    val ethConfig = EthConfig(current = amsterdam.copy(activationTime = 120UL), next = null, last = null)

    assertThatThrownBy { checkForkSchedule(ethConfig, CHAIN_ID, l2Execution) }
      .hasMessageContaining("eth_config current fork activated at 1970-01-01T00:02:00Z")
  }

  @Test
  fun `rejects system contracts that differ from the node's`() {
    val otherDeposit = osakaContracts + ("DEPOSIT_CONTRACT_ADDRESS" to "0x0000000000000000000000000000000000000001")

    assertThatThrownBy {
      checkForkSchedule(EthConfig(osaka.copy(systemContracts = otherDeposit), null, null), CHAIN_ID, l2Execution)
    }.hasMessageContaining("eth_config current fork has system contracts")
    assertThatThrownBy {
      checkForkSchedule(EthConfig(osaka, amsterdam.copy(systemContracts = osakaContracts), null), CHAIN_ID, l2Execution)
    }.hasMessageContaining("eth_config fork activated at 1970-01-01T00:01:40Z has system contracts")
    assertThatThrownBy {
      checkForkSchedule(EthConfig(osaka, amsterdam.copy(systemContracts = emptyMap()), null), CHAIN_ID, l2Execution)
    }.hasMessageContaining("eth_config fork activated at 1970-01-01T00:01:40Z does not define all of")
  }

  @Test
  fun `rejects a scheduled fork of another chain`() {
    val ethConfig = EthConfig(current = osaka, next = amsterdam.copy(chainId = CHAIN_ID + 1UL), last = null)

    assertThatThrownBy { checkForkSchedule(ethConfig, CHAIN_ID, l2Execution) }
      .hasMessageContaining(
        "eth_config fork activated at 1970-01-01T00:01:40Z has chainId=59145, expected chainId=59144",
      )
  }

  private companion object {
    const val CHAIN_ID = 59144UL
  }
}
