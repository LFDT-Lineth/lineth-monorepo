package lineth.metrics

import net.consensys.linea.metrics.Counter
import net.consensys.linea.metrics.GaugeAggregator
import net.consensys.linea.metrics.GaugeAggregator.Combine
import net.consensys.linea.metrics.MetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import net.consensys.linea.metrics.Tag

/**
 * Every metric of the conflation stages, before and with RISC-V, declared in one place.
 *
 * Built once and shared by both conflation apps, so a metric both register is one metric:
 * - gauges are [GaugeAggregator]s, which each class reports to with [GaugeAggregator.addReporter]: both apps' values
 *   are summed, or for block numbers, the max is taken;
 * - counters and histograms are created once, and both apps record to them.
 *
 * A metric is registered when it is first read, so the metrics of an app that isn't built are not published.
 */
class ConflationMetrics(private val metricsFacade: MetricsFacade) {
  val conflation = ConflationStageMetrics()
  val batch = BatchMetrics()
  val blob = BlobMetrics()
  val rollup = RollupMetrics()
  val aggregation = AggregationMetrics()

  inner class ConflationStageMetrics {
    private val category = LineaMetricsCategory.CONFLATION
    val blocksImported by counter(category, "blocks.imported", "New blocks arriving to conflation service counter")
    val blocksSize by histogram(category, "blocks.size", "Number of blocks in each conflated batch")
    val inProgressBlocks by gauge(category, "inprogress.blocks", "Number of blocks in progress of conflation")
    val queueSize by gauge(category, "queue.size", "Number of blocks in conflation queue")
    val lastBlockNumber by gauge(category, "last.block.number", "Last conflated block number", Combine.MAX)
    val counter by counter(category, "counter", "Counter of new conflations")

    /** The overflows of one traces counter module, tagged with its name. */
    fun overflowEvm(module: String): Counter = metricsFacade.createCounter(
      category = category,
      name = "overflow.evm",
      description = "Number of times $module traces counter has overflown",
      tags = listOf(Tag(key = "module", value = module)),
    )
  }

  inner class BatchMetrics {
    private val category = LineaMetricsCategory.BATCH
    val proverPendingProofs by gauge(
      category,
      "prover.pendingproofs",
      "Number of execution proof waiting responses",
    )
    val provenHighestBlockNumber by gauge(
      category,
      "proven.highest.block.number",
      "Highest proven batch execution block number",
      Combine.MAX,
    )
    val provenHighestConsecutiveBlockNumber by gauge(
      category,
      "proven.highest.consecutive.block.number",
      "Highest proven consecutive execution batch block number",
      Combine.MAX,
    )
    val gas by histogram(category, "gas", "Total gas in each batch")
    val compressedDataSize by histogram(
      category,
      "compressed.data.size",
      "Compressed L2 data size in bytes of each batch",
    )
    val uncompressedDataSize by histogram(
      category,
      "uncompressed.data.size",
      "Uncompressed L2 data size in bytes of each batch",
    )
    val avgCompressedTxDataSize by histogram(
      category,
      "avg.compressed.tx.data.size",
      "Average compressed transaction data size in bytes of each batch",
    )
    val avgUncompressedTxDataSize by histogram(
      category,
      "avg.uncompressed.tx.data.size",
      "Average uncompressed transaction data size in bytes of each batch",
    )
  }

  inner class BlobMetrics {
    private val category = LineaMetricsCategory.BLOB
    val counter by counter(category, "counter", "New blobs arriving to blob compression proof coordinator")
    val flushed by counter(category, "flushed", "Blobs sealed before they were full")
    val blocksSize by histogram(category, "blocks.size", "Number of blocks in each blob")
    val batchesSize by histogram(category, "batches.size", "Number of batches in each blob")
    val gas by histogram(category, "gas", "Total gas in each blob")
    val compressedDataSize by histogram(
      category,
      "compressed.data.size",
      "Compressed L2 data size in bytes of each blob",
    )
    val uncompressedDataSize by histogram(
      category,
      "uncompressed.data.size",
      "Uncompressed L2 data size in bytes of each blob",
    )
    val compressionQueueSize by gauge(category, "compression.queue.size", "Size of blob compression proving queue")
    val proverPendingProofs by gauge(
      category,
      "prover.pendingproofs",
      "Number of blob compression proof waiting responses",
    )
    val provenHighestBlockNumber by gauge(
      category,
      "proven.highest.block.number",
      "Highest proven blob compression block number",
      Combine.MAX,
    )
    val provenHighestConsecutiveBlockNumber by gauge(
      category,
      "proven.highest.consecutive.block.number",
      "Highest consecutive proven blob compression block number",
      Combine.MAX,
    )
    val unprovenHighestBlockNumber by gauge(
      category,
      "unproven.highest.block.number",
      "Block number of highest unproven blob produced",
      Combine.MAX,
    )
  }

  inner class RollupMetrics {
    private val category = LineaMetricsCategory.ROLLUP
    val proverPendingProofs by gauge(
      category,
      "prover.pendingproofs",
      "Number of rollup proof requests waiting for responses",
    )
    val counter by counter(category, "counter", "New rollups cut")
    val blocksSize by histogram(category, "blocks.size", "Number of blocks in each rollup")
    val batchesSize by histogram(category, "batches.size", "Number of batches in each rollup")
    val gas by histogram(category, "gas", "Total gas in each rollup")
    val uncompressedDataSize by histogram(
      category,
      "uncompressed.data.size",
      "Uncompressed L2 data size in bytes of each rollup",
    )
    val compressedDataSize by histogram(
      category,
      "compressed.data.size",
      "Compressed L2 data size in bytes of each rollup",
    )
    val queueSize by gauge(category, "queue.size", "Number of rollups cut and waiting for their proof request")
    val highestBlockNumber by gauge(
      category,
      "highest.block.number",
      "Last block of the highest rollup cut",
      Combine.MAX,
    )
    val provenHighestBlockNumber by gauge(
      category,
      "proven.highest.block.number",
      "Highest proven rollup block number",
      Combine.MAX,
    )
    val provenHighestConsecutiveBlockNumber by gauge(
      category,
      "proven.highest.consecutive.block.number",
      "Highest consecutive proven rollup block number",
      Combine.MAX,
    )
  }

  inner class AggregationMetrics {
    private val category = LineaMetricsCategory.AGGREGATION
    val proverPendingProofs by gauge(
      category,
      "prover.pendingproofs",
      "Number of rollup aggregation proof requests waiting for responses",
    )
    val calculatorBatchesAccepted by counter(
      category,
      "calculator.batches.accepted",
      "Number of batches accepted by aggregation calculator",
    )
    val proofsReady by gauge(category, "proofs.ready", "Number of proofs pending for aggregation")
    val batchesReady by gauge(category, "batches.ready", "Number of batches pending for aggregation")
    val blocksSize by histogram(category, "blocks.size", "Number of blocks in each aggregation")
    val batchesSize by histogram(category, "batches.size", "Number of batches in each aggregation")
    val blobsSize by histogram(category, "blobs.size", "Number of blobs in each aggregation")
    val provenHighestBlockNumber by gauge(
      category,
      "proven.highest.block.number",
      "Highest proven aggregation block number",
      Combine.MAX,
    )
    val provenHighestConsecutiveBlockNumber by gauge(
      category,
      "proven.highest.consecutive.block.number",
      "Highest consecutive proven aggregation block number",
      Combine.MAX,
    )

    /** The units aggregated before RISC-V. */
    val blobs = AggregationUnitMetrics("blobs")

    /** The units aggregated with RISC-V. */
    val rollups = AggregationUnitMetrics("rollups")
  }

  /** The aggregation calculator's metrics about the units it aggregates. */
  inner class AggregationUnitMetrics(unitName: String) {
    private val category = LineaMetricsCategory.AGGREGATION
    val accepted by counter(
      category,
      "calculator.$unitName.accepted",
      "Number of $unitName accepted by aggregation calculator",
    )
    val ready by gauge(category, "$unitName.ready", "Number of $unitName pending for aggregation")
  }

  private fun gauge(category: MetricsCategory, name: String, description: String, combine: Combine = Combine.SUM) =
    lazy { GaugeAggregator(combine).also { metricsFacade.createGauge(category, name, description, it) } }

  private fun counter(category: MetricsCategory, name: String, description: String) =
    lazy { metricsFacade.createCounter(category, name, description) }

  private fun histogram(category: MetricsCategory, name: String, description: String) =
    lazy { metricsFacade.createHistogram(category, name, description) }
}
