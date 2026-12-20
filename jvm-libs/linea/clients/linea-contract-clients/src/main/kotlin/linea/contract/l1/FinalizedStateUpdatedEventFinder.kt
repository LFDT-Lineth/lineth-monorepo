package linea.contract.l1

import linea.EthLogsSearcher
import linea.SearchDirection
import linea.contract.events.FinalizedStateUpdatedEvent
import linea.domain.BlockParameter
import linea.domain.EthLogEvent
import linea.domain.toBlockParameter
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.atomic.AtomicReference

/**
 * Finds the `FinalizedStateUpdated` event of a finalized L2 block, emitted by the rollup (from V8) and the validium
 * (from V2) contracts, which share the finalization code.
 *
 * @param initialSearchFromBlock the L1 block to search from, such as the contract deployment block
 */
internal class FinalizedStateUpdatedEventFinder(
  private val contractAddress: String,
  private val ethLogsSearcher: EthLogsSearcher,
  private val l1EventSearchMaxBlockRange: UInt,
  private val initialSearchFromBlock: BlockParameter,
) {
  // The finalized L2 block number increases monotonically, so each FinalizedStateUpdated event is at
  // an L1 block >= the previous one. We remember the last found L1 block and start the next search
  // there, turning the repeated finalization-monitor lookups (polled every ~500ms) into a small
  // forward search instead of a full-chain binary search. A full-range fallback covers the rare case
  // where the cached window overshoots (e.g. an L1 reorg moved the event earlier, or a caller queries
  // a historical block).
  private val searchFromBlock = AtomicReference<BlockParameter>(initialSearchFromBlock)

  /** The event of [finalizedBlockNumber] up to L1 block [upToBlock], or null when there is none. */
  fun find(upToBlock: BlockParameter, finalizedBlockNumber: ULong): SafeFuture<FinalizedStateUpdatedEvent?> {
    val fromBlock = searchFromBlock.get()
    val search =
      if (fromBlock == BlockParameter.Tag.EARLIEST) {
        search(BlockParameter.Tag.EARLIEST, upToBlock, finalizedBlockNumber)
      } else {
        search(fromBlock, upToBlock, finalizedBlockNumber)
          // The cached forward window is only an optimization: on a miss OR any failure (e.g. it sits
          // after a historical upToBlock, which EthLogsSearcher rejects as an invalid range) fall back
          // to the authoritative full-range search, which re-surfaces any genuine (e.g. RPC) error.
          .exceptionally { null }
          .thenCompose { event ->
            if (event != null) {
              SafeFuture.completedFuture(event)
            } else {
              search(initialSearchFromBlock, upToBlock, finalizedBlockNumber)
            }
          }
      }
    return search.thenApply { event ->
      event?.also { searchFromBlock.set(it.log.blockNumber.toBlockParameter()) }
        ?.event
    }
  }

  private fun search(
    fromBlock: BlockParameter,
    upToBlock: BlockParameter,
    finalizedBlockNumber: ULong,
  ): SafeFuture<EthLogEvent<FinalizedStateUpdatedEvent>?> {
    // FinalizedStateUpdated has a unique, monotonically-increasing indexed blockNumber, so we binary
    // search for it in bounded chunks instead of an unbounded getLogs(EARLIEST..upToBlock) query,
    // which rate-limited providers (e.g. Infura) reject for spans > 10_000 blocks.
    return ethLogsSearcher.findLog(
      fromBlock = fromBlock,
      toBlock = upToBlock,
      chunkSize = l1EventSearchMaxBlockRange.toInt(),
      address = contractAddress,
      topics = listOf(FinalizedStateUpdatedEvent.topic),
    ) { ethLog ->
      val foundBlockNumber = FinalizedStateUpdatedEvent.fromEthLog(ethLog).event.blockNumber
      when {
        foundBlockNumber < finalizedBlockNumber -> SearchDirection.FORWARD
        foundBlockNumber > finalizedBlockNumber -> SearchDirection.BACKWARD
        else -> null
      }
    }.thenApply { ethLog ->
      ethLog?.let(FinalizedStateUpdatedEvent::fromEthLog)
    }
  }
}

/**
 * The finalized state as of L1 block [finalizedStateAt], of a contract upgraded to its RISC-V version (rollup V9,
 * validium V3): the state of the L2 block that [finalizedL2BlockNumber] reads as finalized at that L1 block. It is the
 * latest finalized state only when [finalizedStateAt] is the latest L1 block.
 *
 * The contract keeps it in storage, but after an in-place upgrade its three fields share the storage slot of the
 * legacy finalized-state hash: until the first finalization on the RISC-V version they read as fragments of that hash,
 * and that finalization must carry the legacy state, which the contract checks against the hash. So the state comes
 * from the `FinalizedStateUpdated` event of that finalized L2 block, searched up to [finalizedStateAt], which the
 * legacy and RISC-V versions both emit, and from storage at [finalizedStateAt] only when there is none: on a fresh
 * deployment, where storage holds the genesis state.
 *
 * TEMPORARY: the event search only covers the in-place upgrade. Once every network has finalized on the RISC-V version
 * and the contract's TEMPORARY MIGRATION CODE is removed, read the state from storage only, which is cheaper than
 * searching for the event.
 *
 * @param finalizedStateAt the L1 block to read the finalized state at, as a block number so that every read is at the
 * same block, and a new L1 block or a reorg between the reads cannot mix two finalized states
 * @param finalizedL2BlockNumber reads the last finalized L2 block number at the given L1 block
 * @param finalizedStateFromStorage reads the finalized state from storage at the given L1 block
 */
internal fun getRiscvFinalizedState(
  eventFinder: FinalizedStateUpdatedEventFinder,
  finalizedStateAt: BlockParameter.BlockNumber,
  finalizedL2BlockNumber: (BlockParameter.BlockNumber) -> SafeFuture<ULong>,
  finalizedStateFromStorage: (BlockParameter.BlockNumber) -> SafeFuture<LinethRollupFinalizedState>,
): SafeFuture<LinethRollupFinalizedState> {
  return finalizedL2BlockNumber(finalizedStateAt)
    .thenCompose { finalizedBlockNumber ->
      eventFinder.find(upToBlock = finalizedStateAt, finalizedBlockNumber = finalizedBlockNumber)
        .thenCompose { event ->
          if (event != null) {
            SafeFuture.completedFuture(event.toFinalizedState())
          } else {
            finalizedStateFromStorage(finalizedStateAt)
          }
        }
    }
}

internal fun FinalizedStateUpdatedEvent.toFinalizedState() = LinethRollupFinalizedState(
  blockNumber = blockNumber,
  blockTimestamp = timestamp,
  messageNumber = messageNumber,
  forcedTransactionNumber = forcedTransactionNumber,
)
