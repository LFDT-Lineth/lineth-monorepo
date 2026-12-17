package lineth.coordination.riscv

import linea.domain.toBlockParameter
import linea.ethapi.EthApiClient
import linea.kotlin.toInstantFromEpochSeconds
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

/**
 * How far L1 finalization is relative to the RISC-V cutover, i.e. the first L2 block at or after the cutover timestamp.
 * Only [resolve] creates the finalized states, so holding one proves the check behind it.
 */
sealed interface RiscvCutoverStatus {
  /** L1 has not finalized every pre-RISC-V block yet: the block after the last finalized one is before the cutover. */
  data object NotReached : RiscvCutoverStatus

  /**
   * L1 has finalized every pre-RISC-V block and no RISC-V block: [block] is the last pre-RISC-V block, or the genesis
   * block of a chain that is RISC-V from genesis (the genesis block is never in a rollup).
   */
  @ConsistentCopyVisibility
  data class LastPreRiscvBlockFinalized internal constructor(val block: ULong) : RiscvCutoverStatus

  /** L1 has finalized [block], a RISC-V block after the genesis block. */
  @ConsistentCopyVisibility
  data class RiscvBlockFinalized internal constructor(val block: ULong) : RiscvCutoverStatus

  companion object {
    fun resolve(
      lastFinalizedBlock: ULong,
      lastFinalizedBlockTimestamp: Instant,
      riscvCutoverTimestamp: Instant,
      l2EthClient: EthApiClient,
    ): SafeFuture<RiscvCutoverStatus> {
      if (lastFinalizedBlockTimestamp >= riscvCutoverTimestamp) {
        val status = if (lastFinalizedBlock == 0UL) {
          LastPreRiscvBlockFinalized(lastFinalizedBlock)
        } else {
          RiscvBlockFinalized(lastFinalizedBlock)
        }
        return SafeFuture.completedFuture(status)
      }
      return l2EthClient.ethFindBlockByNumberTxHashes((lastFinalizedBlock + 1UL).toBlockParameter())
        .thenApply { next ->
          if (next != null && next.timestamp.toInstantFromEpochSeconds() >= riscvCutoverTimestamp) {
            LastPreRiscvBlockFinalized(lastFinalizedBlock)
          } else {
            NotReached
          }
        }
    }
  }
}
