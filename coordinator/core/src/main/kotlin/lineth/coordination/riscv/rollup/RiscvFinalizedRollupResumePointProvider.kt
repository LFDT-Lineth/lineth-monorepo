package lineth.coordination.riscv.rollup

import linea.da.RollupResumePoint
import linea.da.RollupResumePointProvider
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.persistence.RiscvRollupsDao
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * Where the rollup stage resumes once L1 has finalized a RISC-V block F: after the newest persisted rollup that
 * continues F without gaps, else after the rollup ending at F, which finalization cleanup keeps for this. Rollups
 * after a gap are not used. A missing rollup at F is an error.
 */
class RiscvFinalizedRollupResumePointProvider(
  private val rollupsDao: RiscvRollupsDao,
  private val finalized: RiscvCutoverStatus.RiscvBlockFinalized,
) : RollupResumePointProvider {
  override fun getResumePoint(): SafeFuture<RollupResumePoint> =
    rollupsDao.findHighestConsecutiveRollupFromBlockNumber(finalized.block + 1UL).thenCompose { lastRollup ->
      if (lastRollup != null) {
        SafeFuture.completedFuture(lastRollup.resumePointAfter())
      } else {
        rollupsDao.findRollupByEndBlockNumber(finalized.block).thenApply { anchor ->
          anchor?.resumePointAfter() ?: throw IllegalStateException(
            "L1 finalized RISC-V block ${finalized.block} but no rollup row ends at it",
          )
        }
      }
    }
}
