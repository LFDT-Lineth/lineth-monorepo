package lineth.coordinator.app.conflation

import linea.ethapi.EthConfig
import linea.ethapi.SystemContracts
import linea.ethapi.systemContracts
import lineth.coordinator.config.v2.FileBasedRiscvProverConfig
import lineth.coordinator.config.v2.GuestConfig
import kotlin.time.Instant

/**
 * Fails when the node's [ethConfig] disagrees with the forks of the l2-execution guests, so the coordinator does not
 * start proving with system contracts or a fork schedule the node does not have:
 * - the node's current fork must be the configured fork in effect at its activation, with the same system contracts
 * - every fork the node schedules must be a configured fork of the same chain, with the same activation time and
 * system contracts
 */
internal fun checkForkSchedule(ethConfig: EthConfig, chainId: ULong, l2Execution: FileBasedRiscvProverConfig) {
  // The first guest of each fork: a guest upgrade within a fork keeps the fork's activation and system contracts.
  val forks = (listOf(l2Execution.guestAt(Instant.DISTANT_PAST)) + l2Execution.laterGuests)
    .fold(emptyList<GuestConfig>()) { forks, guest ->
      if (forks.lastOrNull()?.forkName == guest.forkName) forks else forks + guest
    }
  val currentActivation = Instant.fromEpochSeconds(ethConfig.current.activationTime.toLong())
  val currentFork = forks.last { it.activationTimestamp <= currentActivation }
  require(
    currentFork.activationTimestamp == Instant.DISTANT_PAST || currentFork.activationTimestamp == currentActivation,
  ) {
    "eth_config current fork activated at $currentActivation, but prover.guest-upgrades activates " +
      "${currentFork.forkName} at ${currentFork.activationTimestamp}"
  }
  val currentContracts = ethConfig.systemContracts(expectedChainId = chainId)
  require(currentContracts == currentFork.systemContracts) {
    "eth_config current fork has system contracts $currentContracts, " +
      "but the prover config has ${currentFork.systemContracts} for ${currentFork.forkName}"
  }
  listOfNotNull(ethConfig.next, ethConfig.last).forEach { fork ->
    val activation = Instant.fromEpochSeconds(fork.activationTime.toLong())
    val configuredFork = requireNotNull(forks.drop(1).find { it.activationTimestamp == activation }) {
      "eth_config schedules a fork at $activation that is not in prover.guest-upgrades"
    }
    require(fork.chainId == chainId) {
      "eth_config fork activated at $activation has chainId=${fork.chainId}, expected chainId=$chainId"
    }
    val contracts = requireNotNull(SystemContracts.fromEthConfig(fork.systemContracts)) {
      "eth_config fork activated at $activation does not define all of ${SystemContracts.ETH_CONFIG_KEYS}: " +
        fork.systemContracts
    }
    require(contracts == configuredFork.systemContracts) {
      "eth_config fork activated at $activation has system contracts $contracts, " +
        "but prover.guest-upgrades configures ${configuredFork.systemContracts} for ${configuredFork.forkName}"
    }
  }
}
