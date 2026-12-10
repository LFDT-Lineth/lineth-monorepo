package lineth.coordination.riscv.rollup

import linea.da.RollupResumePoint
import linea.da.RollupResumePointProvider
import linea.domain.RiscvGenesisDataRollingHashProvider
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.da.DaStreamPosition
import lineth.persistence.RiscvRollupsDao
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * Where the rollup stage resumes while L1 has finalized the last pre-RISC-V block P and no RISC-V block: after the
 * newest persisted rollup that continues P without gaps, else right after P, with the DA stream starting fresh from
 * the genesis data rolling hash, which [genesisDataRollingHashProvider] gives for that same P. Rollups after a gap are
 * not used.
 */
class CutoverRollupResumePointProvider(
  private val rollupsDao: RiscvRollupsDao,
  private val cutover: RiscvCutoverStatus.LastPreRiscvBlockFinalized,
  private val genesisDataRollingHashProvider: RiscvGenesisDataRollingHashProvider,
) : RollupResumePointProvider {
  override fun getResumePoint(): SafeFuture<RollupResumePoint> =
    rollupsDao.findHighestConsecutiveRollupFromBlockNumber(cutover.block + 1UL).thenCompose { lastRollup ->
      if (lastRollup != null) {
        SafeFuture.completedFuture(lastRollup.resumePointAfter())
      } else {
        genesisDataRollingHashProvider.getGenesisDataRollingHash()
          .thenApply { RollupResumePoint(cutover.block, DaStreamPosition.fresh(it)) }
      }
    }
}
