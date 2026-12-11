package lineth.conflation.calculators

import linea.domain.BlockCounters
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import lineth.conflation.BlobCreationHandler
import net.consensys.linea.traces.TracesCounters
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

internal val NOOP_CONSUMER: (ConflationCalculationResult) -> SafeFuture<*> =
  { _: ConflationCalculationResult ->
    SafeFuture.completedFuture(Unit)
  }

internal data class InflightConflation(
  var startBlockNumber: ULong?,
  var counters: ConflationCounters,
) {
  fun toConflationResult(endBlockNumber: ULong, trigger: ConflationTrigger): ConflationCalculationResult {
    return ConflationCalculationResult(
      startBlockNumber = startBlockNumber!!,
      endBlockNumber = endBlockNumber,
      conflationTrigger = trigger,
      tracesCounters = counters.tracesCounters,
    )
  }

  companion object {
    fun empty(emptyTracesCounters: TracesCounters): InflightConflation {
      return InflightConflation(
        startBlockNumber = null,
        counters = ConflationCounters.empty(emptyTracesCounters),
      )
    }
  }
}

/**
 * @param lastBlockTimestampExclusive blocks at or after it (the RISC-V cutover) are not conflated: such a block only
 *   seals the conflation in progress, with [ConflationTrigger.HARD_FORK], and is not appended to any calculator, so no
 *   conflation is left in progress for the deadline or the blob compressor.
 */
class GlobalBlockConflationCalculator(
  override var lastBlockNumber: ULong,
  syncCalculators: List<ConflationTriggerCalculator>,
  deferredTriggerConflationCalculators: List<DeferredConflationTriggerCalculator>,
  private val emptyTracesCounters: TracesCounters,
  private val lastBlockTimestampExclusive: Instant? = null,
  private val log: Logger = LogManager.getLogger(GlobalBlockConflationCalculator::class.java),
) : BlockConflationCalculator, ConflationTriggerConsumer {
  private var conflationConsumer: (ConflationCalculationResult) -> SafeFuture<*> = NOOP_CONSUMER
  private var inflightConflation: InflightConflation = InflightConflation.empty(emptyTracesCounters)
  private var calculators: List<ConflationTriggerCalculator> = syncCalculators + deferredTriggerConflationCalculators

  init {
    require(calculators.isNotEmpty()) { "calculators must not be empty" }
    require(calculators.size == calculators.distinctBy { it.id }.size) {
      "calculators must not contain duplicates"
    }
    deferredTriggerConflationCalculators.forEach { it.setConflationTriggerConsumer(this) }
  }

  @Synchronized
  override fun newBlock(blockCounters: BlockCounters) {
    ensureBlockIsInOrder(blockCounters.blockNumber)
    if (isAtOrAfterLastBlockTimestamp(blockCounters)) {
      sealBeforeBlock(blockCounters)
    } else {
      conflateBlock(blockCounters)
    }
  }

  /** Whether [blockCounters] is at or after [lastBlockTimestampExclusive], so it is not conflated. */
  private fun isAtOrAfterLastBlockTimestamp(blockCounters: BlockCounters): Boolean =
    lastBlockTimestampExclusive != null && blockCounters.blockTimestamp >= lastBlockTimestampExclusive

  private fun sealBeforeBlock(blockCounters: BlockCounters) {
    log.info(
      "block={} timestamp={} is at or after lastBlockTimestampExclusive={}: sealing the conflation in progress " +
        "without conflating the block",
      blockCounters.blockNumber,
      blockCounters.blockTimestamp,
      lastBlockTimestampExclusive,
    )
    if (!isCurrentConflationEmpty()) {
      fireConflationAndResetState(lastBlockNumber, ConflationTrigger.HARD_FORK)
    }
  }

  private fun isCurrentConflationEmpty(): Boolean {
    return inflightConflation.startBlockNumber == null
  }

  private fun conflateBlock(blockCounters: BlockCounters) {
    log.trace(
      "conflatingBlock: blockNumber={} startBlockNumber={} accCounters={}",
      blockCounters.blockNumber,
      inflightConflation.startBlockNumber,
      inflightConflation.counters,
    )
    val triggers =
      calculators.mapNotNull { calculator ->
        calculator
          .checkOverflow(blockCounters)
          .also { overflowTrigger ->
            log.trace(
              "CHECK: calculator={}, blockNumber={}, trigger={}",
              calculator.id,
              blockCounters.blockNumber,
              overflowTrigger,
            )
          }
      }.sortedBy { it.trigger.triggerPriority }

    if (triggers.isNotEmpty()) {
      // we have at least one trigger. Need to flush current conflation and start new one
      log.trace("TRIGGERS: triggers={} isCurrentConflationEmpty={}", triggers, isCurrentConflationEmpty())
      val conflationTrigger = triggers.first().trigger
      if (!isCurrentConflationEmpty()) {
        // we have to flush current conflation
        fireConflationAndResetState(lastBlockNumber, conflationTrigger)
      }
    }

    // can be appended to current conflation
    if (isCurrentConflationEmpty()) {
      inflightConflation.startBlockNumber = blockCounters.blockNumber
    }
    calculators.forEach {
      log.trace("APPENDING: calculator={}, blockNumber={}", it.id, blockCounters.blockNumber)
      it.appendBlock(blockCounters)
      it.copyCountersTo(inflightConflation.counters)
    }

    lastBlockNumber = blockCounters.blockNumber
    log.trace(
      "conflatingBlock FINISH: blockNumber={} startBlockNumber={} accCounters={}",
      blockCounters.blockNumber,
      inflightConflation.startBlockNumber,
      inflightConflation.counters,
    )
  }

  private fun fireConflationAndResetState(endBlockNumber: ULong, conflationTrigger: ConflationTrigger) {
    calculators.forEach { it.copyCountersTo(inflightConflation.counters) }
    val conflationResult =
      inflightConflation.toConflationResult(
        endBlockNumber = endBlockNumber,
        trigger = conflationTrigger,
      )
    log.trace("conflationTrigger: trigger={}, result={}", conflationTrigger, conflationResult)
    conflationConsumer.invoke(conflationResult)
    reset()
  }

  @Synchronized
  override fun handleConflationTrigger(trigger: ConflationTrigger) {
    fireConflationAndResetState(lastBlockNumber, trigger)
  }

  @Synchronized
  override fun onConflatedBatch(conflationConsumer: (ConflationCalculationResult) -> SafeFuture<*>) {
    if (this.conflationConsumer != NOOP_CONSUMER) {
      throw IllegalStateException("Consumer is already set")
    }
    this.conflationConsumer = conflationConsumer
  }

  @Synchronized
  override fun onBlobCreation(blobHandler: BlobCreationHandler) {
    TODO("Not yet implemented")
  }

  @Synchronized
  fun reset() {
    calculators.forEach(ConflationTriggerCalculator::reset)
    inflightConflation = InflightConflation.empty(emptyTracesCounters)
  }

  private fun ensureBlockIsInOrder(blockNumber: ULong) {
    if (blockNumber != (lastBlockNumber + 1u)) {
      val error =
        IllegalArgumentException(
          "Blocks to conflate must be sequential: lastBlockNumber=$lastBlockNumber, new blockNumber=$blockNumber",
        )
      log.error(error.message)
      throw error
    }
  }
}
