package lineth.coordination.riscv.rollup

import linea.clients.dummyRollupProofResponse
import linea.domain.BlockIntervalProofIndex
import linea.domain.createRiscvRollupRecord
import lineth.persistence.FakeRiscvRollupsDao
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test

class RollupProofPersistenceHandlerTest {
  private val rollupsDao = FakeRiscvRollupsDao()
  private val handler = RollupProofPersistenceHandler(rollupsDao)

  private val record = createRiscvRollupRecord(
    startBlockNumber = 1UL,
    endBlockNumber = 10UL,
    parentSharedBlobCarryOverTailBytes = 100u,
    finalSharedBlobCarryOverTailBytes = 200u,
  )
  private val proofIndex = BlockIntervalProofIndex(
    startBlockNumber = record.startBlockNumber,
    endBlockNumber = record.endBlockNumber,
    startBlockTimestamp = record.startBlockTimestamp,
    hash = record.proofHash,
  )
  private val context = RollupProofPoller.ProofContext(
    proofIndex = proofIndex,
    blobsData = record.blobsData,
    parentDataRollingHash = record.parentDataRollingHash,
    dataRollingHash = record.dataRollingHash,
    parentSharedBlobCarryOverTailBytes = record.parentSharedBlobCarryOverTailBytes,
    parentBlobDataRollingHash = record.parentBlobDataRollingHash,
    finalSharedBlobCarryOverTailBytes = record.finalSharedBlobCarryOverTailBytes,
    startBlockTimestamp = record.startBlockTimestamp,
    endBlockTimestamp = record.endBlockTimestamp,
    totalBatchesCount = record.totalBatchesCount.toInt(),
  )

  @Test
  fun `a proof is persisted as the rollup row the coordinator built`() {
    handler.acceptNewRollupProof(dummyRollupProofResponse(proofIndex), context).get()

    assertThat(rollupsDao.rollups.values).containsExactly(record)
  }
}
