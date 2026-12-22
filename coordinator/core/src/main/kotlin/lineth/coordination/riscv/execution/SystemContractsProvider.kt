package lineth.coordination.riscv.execution

import linea.ethapi.EthConfigClient
import linea.ethapi.ForkConfig
import linea.ethapi.SystemContracts
import linea.ethapi.systemContracts
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.TreeMap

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
 * kept: a conflation behind the node's head can still be in a fork the node has left. Forks are kept only while the
 * coordinator runs: after a restart, a conflation in a fork the node no longer reports needs it in `pastForks`
 * (`conflation.past-forks`).
 *
 * A conflation that spans a fork fails on every retry, so every fork must be in
 * `conflation.proof-aggregation.timestamp-based-hard-forks`, where conflation is cut.
 */
class EthConfigSystemContractsProvider(
  private val ethConfigClient: EthConfigClient,
  private val chainId: ULong,
  pastForks: List<ForkConfig> = emptyList(),
) : SystemContractsProvider {
  private val forksByActivationTime = TreeMap(pastForks.associateBy { it.activationTime })

  override fun systemContracts(firstBlockTimestamp: ULong, lastBlockTimestamp: ULong): SafeFuture<SystemContracts> =
    ethConfigClient.ethConfig().thenApply { config ->
      synchronized(forksByActivationTime) {
        // A scheduled fork can be rescheduled, so only the ones reported now count.
        forksByActivationTime.tailMap(config.current.activationTime, false).clear()
        listOfNotNull(config.current, config.next, config.last).forEach { fork ->
          forksByActivationTime[fork.activationTime] = fork
        }
        val fork = forkAt(firstBlockTimestamp)
        val lastBlockFork = forkAt(lastBlockTimestamp)
        require(fork.activationTime == lastBlockFork.activationTime) {
          "conflation spans the fork activated at ${lastBlockFork.activationTime}: " +
            "firstBlockTimestamp=$firstBlockTimestamp lastBlockTimestamp=$lastBlockTimestamp"
        }
        fork.systemContracts(chainId)
      }
    }

  private fun forkAt(timestamp: ULong): ForkConfig =
    requireNotNull(forksByActivationTime.floorEntry(timestamp)?.value) {
      "eth_config reports no fork in effect at timestamp=$timestamp; " +
        "the earliest known fork activates at ${forksByActivationTime.firstKey()}. " +
        "Add the fork in effect then to conflation.past-forks"
    }
}
