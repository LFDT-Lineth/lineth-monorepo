package lineth.coordinator.app

import linea.domain.BlobSubmittedEvent
import linea.domain.FinalizationSubmittedEvent
import lineth.coordination.EventDispatcher
import lineth.coordination.HighestULongTracker
import lineth.coordination.LatestBlobSubmittedBlockNumberTracker
import lineth.coordination.LatestFinalizationSubmittedBlockNumberTracker
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapsGauges
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import java.util.concurrent.atomic.AtomicBoolean
import java.util.function.Consumer

/**
 * The trackers and metrics of blob and finalization submissions to L1, shared by [L1RelayingAppV1] and
 * [L1RelayingAppV2]. A gauge keeps the supplier it was first registered with, so both apps must update the same
 * trackers for the gauges to keep following the submissions after the RISC-V switch.
 */
class L1RelayingMetrics(
  private val metricsFacade: MetricsFacade,
  lastFinalizedBlock: ULong,
) {
  val highestAcceptedBlobTracker = HighestULongTracker(lastFinalizedBlock)
  val latestBlobSubmittedBlockNumberTracker = LatestBlobSubmittedBlockNumberTracker(lastFinalizedBlock)
  val latestFinalizationSubmittedBlockNumberTracker = LatestFinalizationSubmittedBlockNumberTracker(lastFinalizedBlock)
  val blobSubmissionDelayHistogram = metricsFacade.createHistogram(
    category = LineaMetricsCategory.BLOB,
    name = "submission.delay",
    description = "Delay between blob submission and end block timestamps",
    baseUnit = "seconds",
  )
  val finalizationSubmissionDelayHistogram = metricsFacade.createHistogram(
    category = LineaMetricsCategory.AGGREGATION,
    name = "submission.delay",
    description = "Delay between finalization submission and end block timestamps",
    baseUnit = "seconds",
  )
  val blobSubmittedEventConsumers: Map<Consumer<BlobSubmittedEvent>, String> = mapOf(
    Consumer<BlobSubmittedEvent> { blobSubmission ->
      latestBlobSubmittedBlockNumberTracker(blobSubmission)
    } to "Submitted Blob Tracker Consumer",
    Consumer<BlobSubmittedEvent> { blobSubmission ->
      blobSubmissionDelayHistogram.record(blobSubmission.getSubmissionDelay().toDouble())
    } to "Blob Submission Delay Consumer",
  )
  val submittedFinalizationConsumers: Map<Consumer<FinalizationSubmittedEvent>, String> = mapOf(
    Consumer<FinalizationSubmittedEvent> { finalizationSubmission ->
      latestFinalizationSubmittedBlockNumberTracker(finalizationSubmission)
    } to "Finalization Submission Consumer",
    Consumer<FinalizationSubmittedEvent> { finalizationSubmission ->
      finalizationSubmissionDelayHistogram.record(finalizationSubmission.getSubmissionDelay().toDouble())
    } to "Finalization Submission Delay Consumer",
  )

  /**
   * The gauges of the last gas price caps of blob submissions and of finalizations, for the hard caps providers of
   * both apps. Registered when first used, so only when the dynamic gas price cap is enabled.
   */
  val blobSubmissionGasPriceCapsGauges: GasPriceCapsGauges by lazy {
    GasPriceCapsGauges(metricsFacade, metricsPrefix = "l1.blobsubmission", withBlobGasCap = true)
  }
  val finalizationGasPriceCapsGauges: GasPriceCapsGauges by lazy {
    GasPriceCapsGauges(metricsFacade, metricsPrefix = "l1.finalization", withBlobGasCap = false)
  }

  fun blobSubmittedEventDispatcher(): EventDispatcher<BlobSubmittedEvent> = EventDispatcher(blobSubmittedEventConsumers)

  fun finalizationSubmittedEventDispatcher(): EventDispatcher<FinalizationSubmittedEvent> =
    EventDispatcher(submittedFinalizationConsumers)

  private val gaugesRegistered = AtomicBoolean(false)

  /** Registers the gauges, once however many apps call it. */
  fun registerGauges() {
    if (!gaugesRegistered.compareAndSet(false, true)) return
    metricsFacade.createGauge(
      category = LineaMetricsCategory.AGGREGATION,
      name = "highest.submitted.on.l1",
      description = "Highest submitted finalization end block number on l1",
      measurementSupplier = latestFinalizationSubmittedBlockNumberTracker::get,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.BLOB,
      name = "highest.accepted.block.number",
      description = "Highest accepted blob end block number",
      measurementSupplier = highestAcceptedBlobTracker::get,
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.BLOB,
      name = "highest.submitted.on.l1",
      description = "Highest submitted blob end block number on l1",
      measurementSupplier = latestBlobSubmittedBlockNumberTracker::get,
    )
  }
}
