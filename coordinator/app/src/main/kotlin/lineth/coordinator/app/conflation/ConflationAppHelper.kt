package lineth.coordinator.app.conflation

import io.vertx.core.Vertx
import linea.clients.L2ExecutionProverClientV1
import linea.clients.RollupAggregationProverClientV1
import linea.clients.RollupProverClientV1
import linea.domain.toBlockParameter
import linea.ethapi.EthApiClient
import linea.kotlin.toInstantFromEpochSeconds
import lineth.conflation.calculators.BlobTriggerCalculator
import lineth.conflation.calculators.BlobTriggerCalculatorByHardForkTimestamp
import lineth.conflation.calculators.BlobTriggerCalculatorByTargetBlockNumbers
import lineth.conflation.calculators.RollupTriggerCalculator
import lineth.conflation.calculators.RollupTriggerCalculatorByBlocksLimit
import lineth.conflation.calculators.RollupTriggerCalculatorByConflationCount
import lineth.conflation.calculators.RollupTriggerCalculatorByGas
import lineth.conflation.calculators.RollupTriggerCalculatorByTargetBlockNumbers
import lineth.conflation.calculators.RollupTriggerCalculatorByTxCount
import lineth.conflation.calculators.RollupTriggerCalculatorByUncompressedDataLimit
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.coordinator.config.v2.ConflationConfig
import lineth.coordinator.config.v2.ForcedTransactionsConfig
import lineth.coordinator.config.v2.L1SubmissionConfig
import lineth.persistence.AggregationsRepository
import lineth.persistence.BatchesRepository
import lineth.persistence.BlobsRepository
import lineth.persistence.RiscvRollupsDao
import lineth.persistence.conflation.RiscvRollupsPostgresDao
import net.consensys.linea.async.AsyncRetryer
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Duration
import kotlin.time.Instant

object ConflationAppHelper {
  /**
   * Forced transactions are a rollup-only feature in the coordinator today: ForcedTransactionsApp reads
   * the contract through the rollup client, which fails against a validium contract. They are therefore
   * disabled under VALIDIUM even when enabled in config. Both the ForcedTransactionsApp guard and the
   * forced-transactions DAO selection in CoordinatorApp go through this, so the two always agree.
   *
   * The validium V2 contract itself enforces forced-transaction inclusion at finalization, so storing
   * a forced transaction on such a deployment halts finalization until coordinator support is added.
   * Do not grant FORCED_TRANSACTION_SENDER_ROLE on a validium chain with this coordinator.
   */
  internal fun forcedTransactionsEnabled(
    forcedTransactions: ForcedTransactionsConfig?,
    dataAvailability: L1SubmissionConfig.DataAvailability,
  ): Boolean =
    forcedTransactions?.disabled == false &&
      dataAvailability != L1SubmissionConfig.DataAvailability.VALIDIUM

  /**
   * Returns the last block number inclusive upto which we have consecutive proven blobs or the last finalized block
   * number inclusive
   */
  internal fun resumeConflationFrom(
    aggregationsRepository: AggregationsRepository,
    lastFinalizedBlock: ULong,
  ): SafeFuture<ULong> {
    return aggregationsRepository
      .findConsecutiveProvenBlobs(lastFinalizedBlock.toLong() + 1)
      .thenApply { blobAndBatchCounters ->
        if (blobAndBatchCounters.isNotEmpty()) {
          blobAndBatchCounters.last().blobCounters.endBlockNumber
        } else {
          lastFinalizedBlock
        }
      }
  }

  /**
   * End block of the highest consecutive aggregation from the last finalized block + 1, or the last finalized block if
   * there is none. It reads only the aggregation rows' block ranges, so it works for pre-RISC-V and RISC-V rows alike.
   */
  internal fun resumeAggregationFrom(
    aggregationsRepository: AggregationsRepository,
    lastFinalizedBlock: ULong,
  ): SafeFuture<ULong> {
    return aggregationsRepository
      .findHighestConsecutiveEndBlockNumber(lastFinalizedBlock.toLong() + 1)
      .thenApply { highestEndBlockNumber ->
        highestEndBlockNumber?.toULong() ?: lastFinalizedBlock
      }
  }

  fun getLastConflatedAndAggregatedBlocks(
    lastFinalizedBlock: ULong,
    aggregationsRepository: AggregationsRepository,
    l2EthClient: EthApiClient,
  ): SafeFuture<LastProcessedBlocks> {
    val lastConflatedBlock = resumeConflationFrom(
      aggregationsRepository,
      lastFinalizedBlock,
    ).thenCompose { lastProcessedBlockNumber ->
      l2EthClient.ethGetBlockByNumberTxHashes(
        lastProcessedBlockNumber.toBlockParameter(),
      )
    }
    val lastAggregatedBlock = resumeAggregationFrom(
      aggregationsRepository,
      lastFinalizedBlock,
    ).thenCompose { lastConsecutiveAggregatedBlockNumber ->
      l2EthClient.ethGetBlockByNumberTxHashes(
        lastConsecutiveAggregatedBlockNumber.toBlockParameter(),
      )
    }

    return SafeFuture.collectAll(lastConflatedBlock, lastAggregatedBlock)
      .thenApply { blocks ->
        LastProcessedBlocks(lastConflatedBlock = blocks.first(), lastAggregatedBlock = blocks.last())
      }
  }

  /**
   * Blob cut-offs of the rollup stage, besides the blob deadline. A blob is flushed before the first block of each hard
   * fork, and a flushed blob ends the rollup, so a rollup never spans a fork: the rollup and rollup-aggregation guests
   * require one dynamic chain configuration across the proofs they fold, which a fork can change.
   */
  fun rollupBlobTriggers(
    config: ConflationConfig.Rollup,
    timestampBasedHardForks: List<Instant>,
  ): List<BlobTriggerCalculator> =
    buildList {
      if (config.blobTargetEndBlocks.isNotEmpty()) {
        add(
          BlobTriggerCalculatorByTargetBlockNumbers(config.blobTargetEndBlocks),
        )
      }
      if (timestampBasedHardForks.isNotEmpty()) {
        add(BlobTriggerCalculatorByHardForkTimestamp(timestampBasedHardForks))
      }
    }

  /**
   * Rollup cut-offs of the rollup stage, besides the rollup deadline. Rollups end at the aggregation target end blocks,
   * as batches do, so an aggregation can end there. Hard forks end rollups through [rollupBlobTriggers].
   *
   * TODO: a coinbase change also changes the dynamic chain configuration, so it must end the rollup too. Batches are
   *  cut there, but the batch rows don't record why, so rollups aren't. Until then, the operator adds the last block
   *  before a coinbase change to `conflation.proof-aggregation.target-end-blocks`.
   */
  fun rollupTriggers(
    config: ConflationConfig.Rollup,
    aggregationTargetEndBlockNumbers: Set<ULong>,
  ): List<RollupTriggerCalculator> =
    buildList {
      config.conflationsLimit?.let { add(RollupTriggerCalculatorByConflationCount(it.toInt())) }
      config.blocksLimit?.let { add(RollupTriggerCalculatorByBlocksLimit(it.toULong())) }
      if (aggregationTargetEndBlockNumbers.isNotEmpty()) {
        add(RollupTriggerCalculatorByTargetBlockNumbers(aggregationTargetEndBlockNumbers))
      }
      config.uncompressedDataLimit?.let { add(RollupTriggerCalculatorByUncompressedDataLimit(it)) }
      config.gasLimit?.let { add(RollupTriggerCalculatorByGas(it)) }
      config.txCountLimit?.let { add(RollupTriggerCalculatorByTxCount(it)) }
    }

  /**
   * Checks the config a rollup stage needs; without a rollup stage there is nothing to check. A rollup stage requires:
   * 1. DB schema [RiscvRollupsPostgresDao.MIN_DB_SCHEMA_VERSION] or later, which has the rollup tables and each
   *    batch's proof index hash;
   * 2. the RISC-V cutover timestamp;
   * 3. before the cutover is crossed, ConflationAppV2 pausing at the cutover until L1 has finalized every pre-RISC-V
   *    block, so no RISC-V rollup exists until then. A restart before that takes the pre-RISC-V path, whose cleanup
   *    deletes RISC-V batches but not rollups, which would be left built on deleted batches.
   */
  fun validateRiscvRollupTransition(
    rollupConfigured: Boolean,
    dbSchemaVersion: Int,
    riscvCutoverConfigured: Boolean,
    riscvCutoverCrossed: Boolean,
    waitTargetBlockL1Finalization: Boolean,
  ) {
    if (!rollupConfigured) return

    require(dbSchemaVersion >= RiscvRollupsPostgresDao.MIN_DB_SCHEMA_VERSION) {
      "conflation.rollup requires database.schema-version >= ${RiscvRollupsPostgresDao.MIN_DB_SCHEMA_VERSION}: " +
        "the rollup tables and each batch's proof index hash are stored from that version on"
    }
    require(riscvCutoverConfigured) {
      "conflation.rollup requires conflation.riscv-starting-block-timestamp-inclusive"
    }
    if (!riscvCutoverCrossed) {
      require(waitTargetBlockL1Finalization) {
        "conflation.rollup before the RISC-V cutover requires " +
          "conflation.proof-aggregation.wait-target-block-l1-finalization=true"
      }
    }
  }

  /**
   * Completes once L1 has finalized the last pre-RISC-V block or a RISC-V block, polling [latestL1FinalizedBlock] every
   * [pollingInterval], with the cutover status then.
   */
  fun awaitRiscvCutoverCrossed(
    vertx: Vertx,
    pollingInterval: Duration,
    riscvCutoverTimestamp: Instant,
    latestL1FinalizedBlock: () -> ULong,
    l2EthClient: EthApiClient,
  ): SafeFuture<RiscvCutoverStatus> =
    AsyncRetryer.retry<RiscvCutoverStatus>(
      vertx = vertx,
      backoffDelay = pollingInterval,
      stopRetriesPredicate = { it !is RiscvCutoverStatus.NotReached },
    ) {
      l2EthClient.ethGetBlockByNumberTxHashes(latestL1FinalizedBlock().toBlockParameter()).thenCompose { finalized ->
        RiscvCutoverStatus.resolve(
          lastFinalizedBlock = finalized.number,
          lastFinalizedBlockTimestamp = finalized.timestamp.toInstantFromEpochSeconds(),
          riscvCutoverTimestamp = riscvCutoverTimestamp,
          l2EthClient = l2EthClient,
        )
      }
    }

  /**
   * Completes once L1 has finalized the last pre-RISC-V block, polling [latestL1FinalizedBlock] every
   * [pollingInterval]. L1 cannot finalize a RISC-V block before the RISC-V pipeline has proven one, so finding one
   * instead is an error.
   */
  fun awaitLastPreRiscvBlockFinalized(
    vertx: Vertx,
    pollingInterval: Duration,
    riscvCutoverTimestamp: Instant,
    latestL1FinalizedBlock: () -> ULong,
    l2EthClient: EthApiClient,
  ): SafeFuture<RiscvCutoverStatus.LastPreRiscvBlockFinalized> =
    awaitRiscvCutoverCrossed(
      vertx = vertx,
      pollingInterval = pollingInterval,
      riscvCutoverTimestamp = riscvCutoverTimestamp,
      latestL1FinalizedBlock = latestL1FinalizedBlock,
      l2EthClient = l2EthClient,
    ).thenApply { status ->
      status as? RiscvCutoverStatus.LastPreRiscvBlockFinalized
        ?: throw IllegalStateException("expected L1 to finalize the last pre-RISC-V block, but got $status")
    }

  /**
   * Where the RISC-V pipeline resumes after the cutover, all from the same last finalized block:
   * - conflation after the highest consecutive persisted batch from the last finalized block + 1, so already proven
   *   batches are kept;
   * - the rollup stage after the highest consecutive rollup row from the last finalized block + 1;
   * - aggregation after the highest consecutive aggregation from the last finalized block + 1, so already proven
   *   aggregations are kept.
   * Each falls back to the last finalized block when nothing follows it. [rollupsDao] is null on a DB schema without the
   * rollup tables, where no rollup can exist.
   */
  fun getLastRiscvProcessedBlocks(
    lastFinalizedBlock: ULong,
    batchesRepository: BatchesRepository,
    rollupsDao: RiscvRollupsDao?,
    aggregationsRepository: AggregationsRepository,
    l2EthClient: EthApiClient,
  ): SafeFuture<RiscvLastProcessedBlocks> {
    val lastConflatedBlock = batchesRepository
      .findHighestConsecutiveEndBlockNumberFromBlockNumber(lastFinalizedBlock.toLong() + 1)
      .thenCompose { highestEnd ->
        l2EthClient.ethGetBlockByNumberTxHashes((highestEnd?.toULong() ?: lastFinalizedBlock).toBlockParameter())
      }
    val lastAggregatedBlock = resumeAggregationFrom(aggregationsRepository, lastFinalizedBlock)
      .thenCompose { lastAggregated -> l2EthClient.ethGetBlockByNumberTxHashes(lastAggregated.toBlockParameter()) }
    val lastRollupEndBlockNumber = resumeRiscvRollupFrom(rollupsDao, lastFinalizedBlock)
    return SafeFuture.collectAll(lastConflatedBlock, lastAggregatedBlock)
      .thenCombine(lastRollupEndBlockNumber) { blocks, lastRollupEnd ->
        RiscvLastProcessedBlocks(
          lastConflatedBlock = blocks.first(),
          lastAggregatedBlock = blocks.last(),
          lastRollupEndBlockNumber = lastRollupEnd,
        )
      }
  }

  /**
   * End block of the last consecutive RISC-V rollup row from the last finalized block + 1, or the last finalized block
   * if there is none or there is no [rollupsDao].
   */
  internal fun resumeRiscvRollupFrom(
    rollupsDao: RiscvRollupsDao?,
    lastFinalizedBlock: ULong,
  ): SafeFuture<ULong> {
    if (rollupsDao == null) return SafeFuture.completedFuture(lastFinalizedBlock)
    return rollupsDao
      .findHighestConsecutiveRollupFromBlockNumber(lastFinalizedBlock + 1UL)
      .thenApply { it?.endBlockNumber ?: lastFinalizedBlock }
  }

  /**
   * Deletes what the RISC-V pipeline will rebuild: batches after [lastConflatedBlockNumber], rollup rows after
   * [lastRollupEndBlockNumber] and aggregations after [lastAggregatedBlockNumber]. Each stage is built from the one
   * before it, so this fails without deleting anything unless
   * [lastAggregatedBlockNumber] <= [lastRollupEndBlockNumber] <= [lastConflatedBlockNumber]. Without a [rollupsDao]
   * (a DB schema without the rollup tables) there are no rollup rows to delete.
   */
  fun cleanupRiscvDbDataAfterBlockNumbers(
    lastConflatedBlockNumber: ULong,
    lastRollupEndBlockNumber: ULong,
    lastAggregatedBlockNumber: ULong,
    batchesRepository: BatchesRepository,
    rollupsDao: RiscvRollupsDao?,
    aggregationsRepository: AggregationsRepository,
  ): SafeFuture<*> {
    if (lastRollupEndBlockNumber > lastConflatedBlockNumber) {
      return SafeFuture.failedFuture<Unit>(
        IllegalStateException(
          "last rollup ends at block $lastRollupEndBlockNumber, after the last persisted batch " +
            "$lastConflatedBlockNumber: rollups are only built from persisted batches",
        ),
      )
    }
    if (lastAggregatedBlockNumber > lastRollupEndBlockNumber) {
      return SafeFuture.failedFuture<Unit>(
        IllegalStateException(
          "last aggregation ends at block $lastAggregatedBlockNumber, after the last rollup " +
            "$lastRollupEndBlockNumber: aggregations are only built from persisted rollups",
        ),
      )
    }
    return SafeFuture.allOf(
      batchesRepository.deleteBatchesAfterBlockNumber((lastConflatedBlockNumber + 1UL).toLong()),
      rollupsDao?.deleteRollupsAfterBlockNumber(lastRollupEndBlockNumber + 1UL) ?: SafeFuture.completedFuture(0),
      aggregationsRepository.deleteAggregationsAfterBlockNumber((lastAggregatedBlockNumber + 1UL).toLong()),
    )
  }

  /** Removes the RISC-V prover request files past each stage's resume point. */
  fun cleanupRiscvProverRequests(
    l2ExecutionProverClient: L2ExecutionProverClientV1,
    rollupProverClient: RollupProverClientV1,
    rollupAggregationProverClient: RollupAggregationProverClientV1,
    lastConflatedBlockNumber: ULong,
    lastRollupEndBlockNumber: ULong,
    lastAggregatedBlockNumber: ULong,
  ): SafeFuture<*> {
    return SafeFuture.allOf(
      l2ExecutionProverClient.removeRequests((lastConflatedBlockNumber + 1UL).toLong()),
      rollupProverClient.removeRequests((lastRollupEndBlockNumber + 1UL).toLong()),
      rollupAggregationProverClient.removeRequests((lastAggregatedBlockNumber + 1UL).toLong()),
    )
  }

  fun cleanupDbDataAfterBlockNumbers(
    lastProcessedBlockNumber: ULong,
    lastConsecutiveAggregatedBlockNumber: ULong,
    batchesRepository: BatchesRepository,
    blobsRepository: BlobsRepository,
    aggregationsRepository: AggregationsRepository,
  ): SafeFuture<*> {
    val blockNumberInclusiveToDeleteFrom = lastProcessedBlockNumber + 1u
    val cleanupBatches = batchesRepository.deleteBatchesAfterBlockNumber(blockNumberInclusiveToDeleteFrom.toLong())
    val cleanupBlobs = blobsRepository.deleteBlobsAfterBlockNumber(blockNumberInclusiveToDeleteFrom)
    val cleanupAggregations =
      aggregationsRepository
        .deleteAggregationsAfterBlockNumber((lastConsecutiveAggregatedBlockNumber + 1u).toLong())

    return SafeFuture.allOf(cleanupBatches, cleanupBlobs, cleanupAggregations)
  }
}
