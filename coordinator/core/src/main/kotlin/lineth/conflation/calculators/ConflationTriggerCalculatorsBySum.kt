package lineth.conflation.calculators

import linea.domain.BlockCounters
import linea.domain.ConflationTrigger

/**
 * Base for the batch limits that sum a per-block measure over the open conflation. It ends the conflation before the
 * next block if adding it would exceed [limit]. A single block over [limit] still forms a conflation on its own and is
 * flagged as [ConflationTriggerCalculator.OverflowTrigger.singleBlockOverSized].
 */
abstract class ConflationTriggerCalculatorBySum(
  private val limit: ULong,
  private val trigger: ConflationTrigger,
) : ConflationTriggerCalculator {
  override val id: String = trigger.name
  private var sum: ULong = 0UL
  private var empty: Boolean = true

  protected abstract fun measure(blockCounters: BlockCounters): ULong

  override fun checkOverflow(blockCounters: BlockCounters): ConflationTriggerCalculator.OverflowTrigger? {
    val blockMeasure = measure(blockCounters)
    return if (sum + blockMeasure <= limit) {
      null
    } else {
      ConflationTriggerCalculator.OverflowTrigger(trigger, singleBlockOverSized = blockMeasure > limit)
    }
  }

  override fun appendBlock(blockCounters: BlockCounters) {
    val newSum = sum + measure(blockCounters)
    // A block over the limit is only allowed on an empty conflation: checkOverflow ends the conflation before it.
    check(empty || newSum <= limit) {
      "Block ${blockCounters.blockNumber} overflows the ${trigger.name} conflation limit: sum=$sum newSum=$newSum " +
        "limit=$limit"
    }
    sum = newSum
    empty = false
  }

  override fun reset() {
    sum = 0UL
    empty = true
  }

  override fun copyCountersTo(counters: ConflationCounters) = Unit
}

/** Keeps the conflation's uncompressed bytes, the RLP of its blocks, within [dataLimit]. */
class ConflationTriggerCalculatorByUncompressedDataLimit(
  dataLimit: ULong,
) : ConflationTriggerCalculatorBySum(dataLimit, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED) {
  init {
    require(dataLimit > 0UL) { "dataLimit must be > 0" }
  }

  override fun measure(blockCounters: BlockCounters): ULong = blockCounters.blockRLPEncoded.size.toULong()
}

/** Keeps the conflation's gas used within [gasLimit]. */
class ConflationTriggerCalculatorByGasLimit(
  gasLimit: ULong,
) : ConflationTriggerCalculatorBySum(gasLimit, ConflationTrigger.GAS_LIMIT) {
  init {
    require(gasLimit > 0UL) { "gasLimit must be > 0" }
  }

  override fun measure(blockCounters: BlockCounters): ULong = blockCounters.gasUsed
}

/** Keeps the conflation's transaction count within [txCountLimit]. */
class ConflationTriggerCalculatorByTxCountLimit(
  txCountLimit: ULong,
) : ConflationTriggerCalculatorBySum(txCountLimit, ConflationTrigger.TX_LIMIT) {
  init {
    require(txCountLimit > 0UL) { "txCountLimit must be > 0" }
  }

  override fun measure(blockCounters: BlockCounters): ULong = blockCounters.numOfTransactions.toULong()
}
