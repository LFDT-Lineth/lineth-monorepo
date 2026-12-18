package lineth.coordination.riscv.rollup

import linea.clients.dummyRollupProofResponse
import linea.domain.BlockIntervalProofIndex
import linea.domain.RiscvRollupRecord
import linea.domain.createRiscvRollupRecord
import lineth.persistence.FakeRiscvRollupsDao
import lineth.persistence.RiscvRollupsDao
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture

class RollupProofPersistenceHandlerTest {
  private val rollupsDao = FakeRiscvRollupsDao()
  private val provenEndBlockNumbers = mutableListOf<ULong>()
  private val provenConsecutiveEndBlockNumbers = mutableListOf<ULong>()
  private var lastFinalizedBlockNumber = 0UL

  private fun handler(dao: RiscvRollupsDao = rollupsDao) = RollupProofPersistenceHandler(
    rollupsDao = dao,
    provenRollupEndBlockNumberConsumer = { provenEndBlockNumbers += it },
    provenConsecutiveRollupEndBlockNumberConsumer = { provenConsecutiveEndBlockNumbers += it },
    lastFinalizedBlockNumberSupplier = { lastFinalizedBlockNumber },
  )

  private fun record(startBlockNumber: ULong, endBlockNumber: ULong) = createRiscvRollupRecord(
    startBlockNumber = startBlockNumber,
    endBlockNumber = endBlockNumber,
    parentSharedBlobCarryOverTailBytes = 100u,
    finalSharedBlobCarryOverTailBytes = 200u,
  )

  private fun proofIndex(record: RiscvRollupRecord) = BlockIntervalProofIndex(
    startBlockNumber = record.startBlockNumber,
    endBlockNumber = record.endBlockNumber,
    startBlockTimestamp = record.startBlockTimestamp,
    hash = record.proofHash,
  )

  private fun context(record: RiscvRollupRecord) = RollupProofPoller.ProofContext(
    proofIndex = proofIndex(record),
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

  private fun accept(record: RiscvRollupRecord, handler: RollupProofPersistenceHandler = handler()) {
    handler.acceptNewRollupProof(dummyRollupProofResponse(proofIndex(record)), context(record)).get()
  }

  @Test
  fun `a proof is persisted as the rollup row the coordinator built`() {
    val record = record(1UL, 10UL)

    accept(record)

    assertThat(rollupsDao.rollups.values).containsExactly(record)
  }

  @Test
  fun `each proof reports its end block, and the consecutive end only once the gap before it is proven`() {
    lastFinalizedBlockNumber = 10UL

    accept(record(21UL, 30UL))
    accept(record(11UL, 20UL))

    assertThat(provenEndBlockNumbers).containsExactly(30UL, 20UL)
    // 21..30 alone does not follow the last finalized block; with 11..20 the run reaches 30.
    assertThat(provenConsecutiveEndBlockNumbers).containsExactly(30UL)
  }

  @Test
  fun `a failed consecutive lookup is not a failed proof`() {
    val failingDao = object : RiscvRollupsDao by rollupsDao {
      override fun findHighestConsecutiveRollupFromBlockNumber(
        startingBlockNumberInclusive: ULong,
      ): SafeFuture<RiscvRollupRecord?> = SafeFuture.failedFuture(RuntimeException("db down"))
    }
    val record = record(1UL, 10UL)

    accept(record, handler(failingDao))

    assertThat(rollupsDao.rollups.values).containsExactly(record)
    assertThat(provenEndBlockNumbers).containsExactly(10UL)
    assertThat(provenConsecutiveEndBlockNumbers).isEmpty()
  }
}
