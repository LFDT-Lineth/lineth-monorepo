package lineth.coordination.conflation

import linea.domain.Block
import linea.domain.BlockCounters
import linea.domain.BlocksConflation
import linea.domain.ConflationCalculationResult
import lineth.conflation.ConflationHandler
import lineth.conflation.ConflationSafeBlockNumberProvider
import lineth.conflation.ConflationService
import lineth.conflation.calculators.BlockConflationCalculator
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.PriorityBlockingQueue

class ConflationServiceImpl(
  private val calculator: BlockConflationCalculator,
  private val safeBlockNumberProvider: ConflationSafeBlockNumberProvider,
  metricsFacade: MetricsFacade,
  private val log: Logger = LogManager.getLogger(ConflationServiceImpl::class.java),
) :
  ConflationService {
  private var listener: ConflationHandler = NOOP_HANDLER
  private val blocksInProgress: MutableList<Block> = mutableListOf()

  data class PayloadAndBlockCounters(
    val block: Block,
    val blockCounters: BlockCounters,
  ) : Comparable<PayloadAndBlockCounters> {
    override fun compareTo(other: PayloadAndBlockCounters): Int {
      return this.block.number.compareTo(other.block.number)
    }
  }

  internal val blocksToConflate = PriorityBlockingQueue<PayloadAndBlockCounters>()

  private val blocksCounter =
    metricsFacade.createCounter(
      category = LineaMetricsCategory.CONFLATION,
      name = "blocks.imported",
      description = "New blocks arriving to conflation service counter",
    )
  private val batchSizeInBlocksHistogram =
    metricsFacade.createHistogram(
      category = LineaMetricsCategory.CONFLATION,
      name = "blocks.size",
      description = "Number of blocks in each conflated batch",
    )

  init {
    metricsFacade.createGauge(
      category = LineaMetricsCategory.CONFLATION,
      name = "inprogress.blocks",
      description = "Number of blocks in progress of conflation",
      measurementSupplier = { blocksInProgress.size },
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.CONFLATION,
      name = "queue.size",
      description = "Number of blocks in conflation queue",
      measurementSupplier = { blocksToConflate.size },
    )
    calculator.onConflatedBatch(this::handleConflation)
  }

  @Synchronized
  internal fun handleConflation(conflation: ConflationCalculationResult): SafeFuture<*> {
    log.debug(
      "new conflation: batch={} trigger={} tracesCounters={} blocksNumbers={}",
      conflation.intervalString(),
      conflation.conflationTrigger,
      conflation.tracesCounters,
      conflation.blocksRange.joinToString(",", "[", "]") { it.toString() },
    )
    batchSizeInBlocksHistogram.record(conflation.blocksRange.count().toDouble())

    val blocksToConflate =
      blocksInProgress
        .filter { it.number in conflation.blocksRange }
        .sortedBy { it.number }
    blocksInProgress.removeAll(blocksToConflate)

    return listener.handleConflatedBatch(BlocksConflation(blocksToConflate, conflation))
      .whenException { th ->
        log.error(
          "Conflation listener failed: batch={} errorMessage={}",
          conflation.intervalString(),
          th.message,
          th,
        )
      }
  }

  @Synchronized
  override fun newBlock(block: Block, blockCounters: BlockCounters) {
    require(block.number == blockCounters.blockNumber) {
      "block=${block.number} does not match blockCounters.blockNumber=${blockCounters.blockNumber}"
    }
    blocksCounter.increment()
    log.trace(
      "newBlock={} calculatorLastBlockNumber={} blocksToConflateSize={} blocksInProgressSize={}",
      block.number,
      calculator.lastBlockNumber,
      blocksToConflate.size,
      blocksInProgress.size,
    )
    blocksToConflate.add(PayloadAndBlockCounters(block, blockCounters))
    blocksInProgress.add(block)
    log.trace("block {} added to conflation queue", block.number)
    sendBlocksInOrderToTracesCounter()
  }

  private fun sendBlocksInOrderToTracesCounter() {
    var nextBlockNumberToConflate = calculator.lastBlockNumber + 1u
    var nextAvailableBlock = blocksToConflate.peek()

    while (nextAvailableBlock?.block?.number == nextBlockNumberToConflate) {
      // Check if block is safe to conflate (FTX safe block number check)
      if (!safeBlockNumberProvider.isBlockSafeToConflate(nextBlockNumberToConflate)) {
        log.info(
          "conflation temporarily paused: blockNumber={} (likely paused by forced transactions)",
          nextBlockNumberToConflate - 1UL,
        )
        break
      }

      // non-blocking: the head was just peeked under the same lock, so poll() returns it
      val blockToConflate = checkNotNull(blocksToConflate.poll()) {
        "conflation queue head disappeared: expected block=$nextBlockNumberToConflate"
      }
      log.trace(
        "block {} removed from conflation queue and sent to calculator",
        blockToConflate.block.number,
      )
      calculator.newBlock(blockToConflate.blockCounters)
      nextBlockNumberToConflate = blockToConflate.block.number + 1u
      nextAvailableBlock = blocksToConflate.peek()
    }
  }

  /** Sets the single handler of conflated batches; a second call fails instead of silently replacing the first. */
  @Synchronized
  override fun onConflatedBatch(consumer: ConflationHandler) {
    check(listener === NOOP_HANDLER) { "a conflated batch handler is already set" }
    this.listener = consumer
  }

  private companion object {
    val NOOP_HANDLER = ConflationHandler { SafeFuture.completedFuture<Unit>(null) }
  }
}
