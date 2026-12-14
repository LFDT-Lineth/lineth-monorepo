package lineth.coordination.riscv.execution

import linea.ethapi.EthConfigClient
import linea.ethapi.ForkConfig
import linea.ethapi.SystemContracts
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.ConcurrentSkipListMap

/** The system contracts of the fork in effect for a conflation. */
fun interface SystemContractsProvider {
  /**
   * The system contracts of the fork in effect from [firstBlockTimestamp] to [lastBlockTimestamp]. Fails when a fork
   * activates between them: a conflation must not span a fork.
   */
  fun systemContracts(firstBlockTimestamp: ULong, lastBlockTimestamp: ULong): SafeFuture<SystemContracts>
}

/**
 * Reads `eth_config` for every conflation, so a fork that activates while the coordinator runs is picked up without a
 * restart. `eth_config` reports only the current fork and the next and last scheduled ones, so every fork seen is
 * kept: a conflation behind the node's head can still be in a fork the node has left.
 *
 * [forkActivationTimes] are the activations of the forks the coordinator proves with their own guest. A conflation
 * after one of them must be in the node's fork activated at that same time; otherwise the coordinator and the node
 * disagree on the fork schedule, and the conflation is rejected rather than proven by the wrong guest.
 */
class EthConfigSystemContractsProvider(
  private val ethConfigClient: EthConfigClient,
  private val chainId: ULong,
  private val forkActivationTimes: List<ULong> = emptyList(),
) : SystemContractsProvider {
  private val forksByActivationTime = ConcurrentSkipListMap<ULong, ForkConfig>()

  override fun systemContracts(firstBlockTimestamp: ULong, lastBlockTimestamp: ULong): SafeFuture<SystemContracts> =
    ethConfigClient.ethConfig().thenApply { config ->
      listOfNotNull(config.current, config.next, config.last).forEach { fork ->
        require(fork.chainId == chainId) {
          "eth_config chainId=${fork.chainId} does not match expected chainId=$chainId"
        }
        forksByActivationTime[fork.activationTime] = fork
      }
      val fork = forkAt(firstBlockTimestamp)
      val lastBlockFork = forkAt(lastBlockTimestamp)
      require(fork.activationTime == lastBlockFork.activationTime) {
        "conflation spans the fork activated at ${lastBlockFork.activationTime}: " +
          "firstBlockTimestamp=$firstBlockTimestamp lastBlockTimestamp=$lastBlockTimestamp"
      }
      val expectedActivationTime = forkActivationTimes.filter { it <= firstBlockTimestamp }.maxOrNull()
      require(expectedActivationTime == null || fork.activationTime == expectedActivationTime) {
        "eth_config fork in effect at timestamp=$firstBlockTimestamp activated at ${fork.activationTime}, " +
          "but the prover fork list has a fork activated at $expectedActivationTime"
      }
      requireNotNull(SystemContracts.fromEthConfig(fork.systemContracts)) {
        "eth_config fork activated at ${fork.activationTime} does not define all of " +
          "${SystemContracts.ETH_CONFIG_KEYS}: ${fork.systemContracts}"
      }
    }

  private fun forkAt(timestamp: ULong): ForkConfig =
    requireNotNull(forksByActivationTime.floorEntry(timestamp)?.value) {
      "eth_config reports no fork in effect at timestamp=$timestamp; " +
        "the earliest fork seen activates at ${forksByActivationTime.firstKey()}"
    }
}
