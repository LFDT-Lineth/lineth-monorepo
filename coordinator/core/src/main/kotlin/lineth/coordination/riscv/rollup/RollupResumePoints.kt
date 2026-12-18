package lineth.coordination.riscv.rollup

import linea.da.RollupResumePoint
import linea.domain.RiscvRollupRecord
import lineth.da.DaStreamPosition

/**
 * Resume right after this rollup: the next rollup starts at its end block + 1, and the DA stream reopens where it
 * ended, inside its last blob if it left unused bytes there, else on a fresh blob.
 */
internal fun RiscvRollupRecord.resumePointAfter(): RollupResumePoint {
  val lastBlob = blobsData.last()
  val tail = finalSharedBlobCarryOverTailBytes
  return RollupResumePoint(
    lastConflationEndBlock = endBlockNumber,
    daPosition = if (tail == 0u) {
      DaStreamPosition.fresh(dataRollingHash)
    } else {
      DaStreamPosition(
        dataRollingHash = dataRollingHash,
        parentBlobDataRollingHash = lastBlob.parentDataRollingHash,
        sharedBlobCarryOverTailBytes = tail,
        sharedBlob = lastBlob.blobBytes,
      )
    },
  )
}
