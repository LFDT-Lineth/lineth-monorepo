package lineth.conflation.calculators

import linea.domain.Blob
import linea.domain.BlockCounters
import linea.domain.BlockInterval
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import linea.domain.toBlockIntervalsString
import lineth.conflation.BlobCreationHandler
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture

internal val NOOP_BLOB_HANDLER: BlobCreationHandler =
  BlobCreationHandler { _: Blob ->
    SafeFuture.completedFuture(Unit)
  }

/**
 * Blob calculator is special because it can contain multiple batches.
 * For this reason, it needs to be handled separately.
 */
class GlobalBlobAwareConflationCalculator(
  private val conflationCalculator: GlobalBlockConflationCalculator,
  private val blobCalculator: ConflationTriggerCalculatorByDataCompressed,
  private val batchesLimit: UInt,
  metricsFacade: MetricsFacade,
  private val aggregationTargetEndBlocks: MutableSet<ULong>,
  private val blobCutOffTiggers: Set<ConflationTrigger> = setOf(
    ConflationTrigger.DATA_LIMIT,
    ConflationTrigger.TIME_LIMIT,
    ConflationTrigger.TARGET_BLOCK_NUMBER,
    ConflationTrigger.HARD_FORK,
    ConflationTrigger.FORCED_TRANSACTION,
  ),
  private val aggregationCutOffTiggers: Set<ConflationTrigger> = setOf(
    ConflationTrigger.HARD_FORK,
    ConflationTrigger.FORCED_TRANSACTION,
  ),
  private val log: Logger = LogManager.getLogger(GlobalBlobAwareConflationCalculator::class.java),
) : BlockConflationCalculator {
  private var conflationHandler: (ConflationCalculationResult) -> SafeFuture<*> = NOOP_CONSUMER
  private var blobHandler: BlobCreationHandler = NOOP_BLOB_HANDLER
  private var blobBatches = mutableListOf<ConflationCalculationResult>()
  private var blobBlockCounters = mutableListOf<BlockCounters>()
  private var numberOfBatches = 0U
  override val lastBlockNumber: ULong
    get() = conflationCalculator.lastBlockNumber

  private val gasUsedInBlobHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BLOB,
      name = "gas",
      description = "Total gas in each blob",
    )
  private val compressedDataSizeInBlobHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BLOB,
      name = "compressed.data.size",
      description = "Compressed L2 data size in bytes of each blob",
    )
  private val uncompressedDataSizeInBlobHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BLOB,
      name = "uncompressed.data.size",
      description = "Uncompressed L2 data size in bytes of each blob",
    )
  private val gasUsedInBatchHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BATCH,
      name = "gas",
      description = "Total gas in each batch",
    )
  private val compressedDataSizeInBatchHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BATCH,
      name = "compressed.data.size",
      description = "Compressed L2 data size in bytes of each batch",
    )
  private val uncompressedDataSizeInBatchHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BATCH,
      name = "uncompressed.data.size",
      description = "Uncompressed L2 data size in bytes of each batch",
    )
  private val avgCompressedTxDataSizeInBatchHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BATCH,
      name = "avg.compressed.tx.data.size",
      description = "Average compressed transaction data size in bytes of each batch",
    )
  private val avgUncompressedTxDataSizeInBatchHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.BATCH,
      name = "avg.uncompressed.tx.data.size",
      description = "Average uncompressed transaction data size in bytes of each batch",
    )

  init {
    conflationCalculator.onConflatedBatch(this::handleBatchTrigger)
  }

  private fun recordBatchMetrics(conflation: ConflationCalculationResult) {
    runCatching {
      val filteredBlockCounters =
        blobBlockCounters
          .filter { conflation.blocksRange.contains(it.blockNumber) }
      val gasUsedInBatch = filteredBlockCounters.sumOf { it.gasUsed }
      val uncompressedDataSizeInBatch = filteredBlockCounters.sumOf { it.blockRLPEncoded.size }
      val numOfTransactionsInBatch = filteredBlockCounters.sumOf { it.numOfTransactions }
      val compressedDataSizeInBatch = blobCalculator.getCompressedDataSizeInCurrentBatch()
      gasUsedInBatchHistogram.record(gasUsedInBatch.toDouble())
      uncompressedDataSizeInBatchHistogram.record(uncompressedDataSizeInBatch.toDouble())
      compressedDataSizeInBatchHistogram.record(compressedDataSizeInBatch.toDouble())
      avgUncompressedTxDataSizeInBatchHistogram.record(
        if (numOfTransactionsInBatch > 0U) {
          uncompressedDataSizeInBatch.div(numOfTransactionsInBatch.toInt()).toDouble()
        } else {
          0.0
        },
      )
      avgCompressedTxDataSizeInBatchHistogram.record(
        if (numOfTransactionsInBatch > 0U) {
          compressedDataSizeInBatch.toInt().div(numOfTransactionsInBatch.toInt()).toDouble()
        } else {
          0.0
        },
      )
    }.onFailure {
      log.error("Error when recording batch metrics: errorMessage={}", it.message)
    }
  }

  private fun recordBlobMetrics(blobInterval: BlockInterval, blobCompressedDataSize: Int) {
    runCatching {
      val filteredBlockCounters =
        blobBlockCounters
          .filter { blobInterval.blocksRange.contains(it.blockNumber) }
      gasUsedInBlobHistogram.record(
        filteredBlockCounters.sumOf { it.gasUsed }.toDouble(),
      )
      uncompressedDataSizeInBlobHistogram.record(
        filteredBlockCounters.sumOf { it.blockRLPEncoded.size }.toDouble(),
      )
      compressedDataSizeInBlobHistogram.record(blobCompressedDataSize.toDouble())
    }.onFailure {
      log.error("Error when recording blob metrics: errorMessage={}", it.message)
    }
  }

  @Synchronized
  override fun newBlock(blockCounters: BlockCounters) {
    // A block the conflation does not conflate (the RISC-V cutover) never ends up in a blob.
    if (!conflationCalculator.isAtOrAfterLastBlockTimestamp(blockCounters)) {
      blobBlockCounters.add(blockCounters)
    }
    conflationCalculator.newBlock(blockCounters)
  }

  @Synchronized
  fun handleBatchTrigger(conflation: ConflationCalculationResult): SafeFuture<*> {
    log.trace("handleBatchTrigger: numberOfBatches={} conflation={}", numberOfBatches, conflation)
    blobBatches.add(conflation)
    numberOfBatches += 1U

    // Record the batch metrics
    recordBatchMetrics(conflation)

    val future = conflationHandler.invoke(conflation)
    if (conflation.conflationTrigger in blobCutOffTiggers ||
      numberOfBatches >= batchesLimit
    ) {
      if (conflation.conflationTrigger in aggregationCutOffTiggers) {
        aggregationTargetEndBlocks.add(conflation.endBlockNumber)
      }
      fireBlobTriggerAndResetState(conflation.conflationTrigger)
    } else {
      blobCalculator.startNewBatch()
      if (blobCalculator.checkOverflow(blobBlockCounters.last()) != null) {
        // we need to close the blob and start a new one
        fireBlobTriggerAndResetState(conflation.conflationTrigger)
      }
    }
    return future
  }

  private fun fireBlobTriggerAndResetState(trigger: ConflationTrigger) {
    val compressedData = blobCalculator.getCompressedData()
    val blobInterval =
      BlockInterval(
        blobBatches.first().startBlockNumber,
        blobBatches.last().endBlockNumber,
      )
    val blob =
      Blob(
        conflations = blobBatches,
        compressedData = compressedData,
        startBlockTime =
        checkNotNull(blobBlockCounters.find { it.blockNumber == blobInterval.startBlockNumber }) {
          "No block counter found for startBlockNumber=${blobInterval.startBlockNumber}"
        }.blockTimestamp,
        endBlockTime =
        checkNotNull(blobBlockCounters.find { it.blockNumber == blobInterval.endBlockNumber }) {
          "No block counter found for endBlockNumber=${blobInterval.endBlockNumber}"
        }.blockTimestamp,
      )
    val triggerName =
      if (numberOfBatches >= batchesLimit) {
        // we must trigger an alert when BATCHES_LIMIT is reached because blobs
        // won't be used to max capacity and affects Lineth's profitability
        // please do not change the name of this trigger, it is used in the logs-based alert
        "BATCHES_LIMIT"
      } else {
        trigger.name
      }

    log.info(
      "new blob: blob={} trigger={} blobSizeBytes={} blobBatchesCount={} blobBatchesLimit={} blobBatchesList={}",
      blobInterval.intervalString(),
      triggerName,
      compressedData.size,
      blobBatches.size,
      batchesLimit,
      blobBatches.toBlockIntervalsString(),
    )
    blobHandler.handleBlob(blob)
      .whenException { th ->
        log.error(
          "Error handling blob: blob={} errorMessage={}",
          blobInterval.intervalString(),
          th.message,
          th,
        )
      }

    // Record the blob metrics
    recordBlobMetrics(blobInterval, compressedData.size)

    blobBatches =
      run {
        blobBatches.forEach { conflation ->
          blobBlockCounters.removeIf { conflation.blocksRange.contains(it.blockNumber) }
        }
        mutableListOf()
      }
    blobCalculator.reset()
    numberOfBatches = 0U
  }

  @Synchronized
  override fun onConflatedBatch(conflationConsumer: (ConflationCalculationResult) -> SafeFuture<*>) {
    this.conflationHandler = conflationConsumer
  }

  @Synchronized
  override fun onBlobCreation(blobHandler: BlobCreationHandler) {
    this.blobHandler = blobHandler
  }
}
