package lineth.coordination.riscv.rollup

import linea.domain.RiscvRollupRecord
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import lineth.da.DaConstants
import lineth.persistence.FakeRiscvRollupsDao
import kotlin.random.Random

/** Persists a rollup row for [start]..[end]; with a carry-over tail, its last blob is a real-sized shared blob. */
internal fun FakeRiscvRollupsDao.addRow(
  start: ULong,
  end: ULong,
  finalSharedBlobCarryOverTailBytes: UInt = 0u,
): RiscvRollupRecord {
  val record = if (finalSharedBlobCarryOverTailBytes > 0u) {
    val parent = Random.nextBytes(32)
    val drh = Random.nextBytes(32)
    createRiscvRollupRecord(
      startBlockNumber = start,
      endBlockNumber = end,
      parentDataRollingHash = parent,
      dataRollingHash = drh,
      finalSharedBlobCarryOverTailBytes = finalSharedBlobCarryOverTailBytes,
      blobsData = listOf(createBlobData(parent, drh, blobBytes = Random.nextBytes(DaConstants.BLOB_BYTES))),
    )
  } else {
    createRiscvRollupRecord(startBlockNumber = start, endBlockNumber = end)
  }
  saveRollupWithBlobs(record).get()
  return record
}
