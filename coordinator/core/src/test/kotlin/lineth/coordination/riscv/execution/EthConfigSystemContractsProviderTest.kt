package lineth.coordination.riscv.execution

import linea.ethapi.EthConfig
import linea.ethapi.EthConfigClient
import linea.ethapi.ForkConfig
import linea.ethapi.SystemContracts
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture

class EthConfigSystemContractsProviderTest {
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
  private val osaka = ForkConfig(activationTime = 0UL, chainId = CHAIN_ID, systemContracts = osakaContracts)
  private val amsterdam = ForkConfig(activationTime = 100UL, chainId = CHAIN_ID, systemContracts = amsterdamContracts)

  private val expectedAmsterdam = SystemContracts.fromEthConfig(amsterdamContracts)!!
  private val expectedOsaka = expectedAmsterdam.copy(
    builderDepositRequest = "0x0000000000000000000000000000000000000000",
    builderExitRequest = "0x0000000000000000000000000000000000000000",
  )

  private var ethConfig = EthConfig(current = osaka, next = amsterdam, last = amsterdam)
  private val ethConfigClient = object : EthConfigClient {
    override fun ethConfig(): SafeFuture<EthConfig> = SafeFuture.completedFuture(ethConfig)
  }
  private val provider = EthConfigSystemContractsProvider(ethConfigClient, CHAIN_ID)

  @Test
  fun `takes the contracts of the fork in effect at the conflation's blocks`() {
    assertThat(provider.systemContracts(10UL, 99UL).get()).isEqualTo(expectedOsaka)
    assertThat(provider.systemContracts(100UL, 120UL).get()).isEqualTo(expectedAmsterdam)
  }

  @Test
  fun `switches to the next fork once the node reports it, and remembers the fork it left`() {
    ethConfig = EthConfig(current = osaka, next = null, last = null)
    assertThat(provider.systemContracts(10UL, 20UL).get()).isEqualTo(expectedOsaka)

    ethConfig = EthConfig(current = amsterdam, next = null, last = null)
    assertThat(provider.systemContracts(100UL, 120UL).get()).isEqualTo(expectedAmsterdam)
    assertThat(provider.systemContracts(30UL, 40UL).get()).isEqualTo(expectedOsaka)
  }

  @Test
  fun `forgets the old activation time of a rescheduled fork`() {
    assertThat(provider.systemContracts(10UL, 20UL).get()).isEqualTo(expectedOsaka)

    val rescheduled = amsterdam.copy(activationTime = 200UL)
    ethConfig = EthConfig(current = osaka, next = rescheduled, last = rescheduled)
    assertThat(provider.systemContracts(90UL, 199UL).get()).isEqualTo(expectedOsaka)
    assertThat(provider.systemContracts(200UL, 220UL).get()).isEqualTo(expectedAmsterdam)
  }

  @Test
  fun `rejects a conflation that spans a fork`() {
    assertThatThrownBy { provider.systemContracts(90UL, 110UL).get() }
      .hasStackTraceContaining("conflation spans the fork activated at 100")
  }

  @Test
  fun `rejects a conflation before every fork it has seen`() {
    ethConfig = EthConfig(current = amsterdam, next = null, last = null)
    assertThatThrownBy { provider.systemContracts(10UL, 20UL).get() }
      .hasStackTraceContaining("eth_config reports no fork in effect at timestamp=10")
  }

  @Test
  fun `takes a fork the node no longer reports from the configured forks`() {
    ethConfig = EthConfig(current = amsterdam, next = null, last = null)
    val restarted = EthConfigSystemContractsProvider(ethConfigClient, CHAIN_ID, evmForks = listOf(osaka))
    assertThat(restarted.systemContracts(10UL, 99UL).get()).isEqualTo(expectedOsaka)
    assertThat(restarted.systemContracts(100UL, 120UL).get()).isEqualTo(expectedAmsterdam)
  }

  private companion object {
    const val CHAIN_ID = 59144UL
  }
}
