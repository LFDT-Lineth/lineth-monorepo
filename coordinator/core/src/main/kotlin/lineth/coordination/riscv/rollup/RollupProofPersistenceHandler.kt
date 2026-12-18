package lineth.coordination.riscv.rollup

import linea.clients.RollupProofResponseV1
import linea.domain.RiscvRollupRecord
import lineth.persistence.RiscvRollupsDao
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * Persists each rollup proof as a [RiscvRollupRecord] with its blobs. The record holds what the coordinator built for
 * the request, in [RollupProofPoller.ProofContext]; the proof's guest output is not read.
 *
 * Once saved, reports the rollup's end block to [provenRollupEndBlockNumberConsumer], then the end block of the highest
 * consecutive proven rollup after the last finalized block to [provenConsecutiveRollupEndBlockNumberConsumer]: proofs
 * can arrive out of order. A failed lookup is only logged: the proof is saved.
 */
class RollupProofPersistenceHandler(
  private val rollupsDao: RiscvRollupsDao,
  private val provenRollupEndBlockNumberConsumer: (ULong) -> Unit,
  private val provenConsecutiveRollupEndBlockNumberConsumer: (ULong) -> Unit,
  private val lastFinalizedBlockNumberSupplier: () -> ULong,
  private val log: Logger = LogManager.getLogger(RollupProofPersistenceHandler::class.java),
) : RollupProofHandler {
  override fun acceptNewRollupProof(
    proof: RollupProofResponseV1,
    context: RollupProofPoller.ProofContext,
  ): SafeFuture<*> {
    val record = RiscvRollupRecord(
      startBlockNumber = context.proofIndex.startBlockNumber,
      endBlockNumber = context.proofIndex.endBlockNumber,
      startBlockTimestamp = context.startBlockTimestamp,
      endBlockTimestamp = context.endBlockTimestamp,
      parentDataRollingHash = context.parentDataRollingHash,
      dataRollingHash = context.dataRollingHash,
      totalBatchesCount = context.totalBatchesCount.toUInt(),
      blobsData = context.blobsData,
      proofHash = context.proofIndex.hash,
      parentSharedBlobCarryOverTailBytes = context.parentSharedBlobCarryOverTailBytes,
      parentBlobDataRollingHash = context.parentBlobDataRollingHash,
      finalSharedBlobCarryOverTailBytes = context.finalSharedBlobCarryOverTailBytes,
    )
    return rollupsDao.saveRollupWithBlobs(record)
      .thenCompose {
        provenRollupEndBlockNumberConsumer(record.endBlockNumber)
        rollupsDao.findHighestConsecutiveRollupFromBlockNumber(lastFinalizedBlockNumberSupplier() + 1UL)
          .thenApply { highest -> highest?.let { provenConsecutiveRollupEndBlockNumberConsumer(it.endBlockNumber) } }
          .exceptionally { error ->
            log.warn(
              "failed to find the highest consecutive proven rollup: rollup={}..{} errorMessage={}",
              record.startBlockNumber,
              record.endBlockNumber,
              error.message,
            )
          }
      }
  }
}
