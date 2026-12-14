package lineth.conflation.calculators

import linea.domain.BlockCounters
import linea.domain.ConflationTrigger

/**
 * Ends the conflation before the next block if the conflation's uncompressed bytes, the RLP of its blocks, would exceed
 * [dataLimit]. A single block larger than [dataLimit] still forms a conflation on its own.
 */
class ConflationTriggerCalculatorByUncompressedDataLimit(
  private val dataLimit: ULong,
) : ConflationTriggerCalculator {
  override val id: String = ConflationTrigger.DATA_LIMIT_UNCOMPRESSED.name
  private var dataSize: ULong = 0UL

  init {
    require(dataLimit > 0UL) { "dataLimit must be > 0" }
  }

  override fun checkOverflow(blockCounters: BlockCounters): ConflationTriggerCalculator.OverflowTrigger? {
    val blockSize = blockCounters.blockRLPEncoded.size.toULong()
    return if (dataSize + blockSize <= dataLimit) {
      null
    } else {
      ConflationTriggerCalculator.OverflowTrigger(
        ConflationTrigger.DATA_LIMIT_UNCOMPRESSED,
        singleBlockOverSized = blockSize > dataLimit,
      )
    }
  }

  override fun appendBlock(blockCounters: BlockCounters) {
    dataSize += blockCounters.blockRLPEncoded.size.toULong()
  }

  override fun reset() {
    dataSize = 0UL
  }

  override fun copyCountersTo(counters: ConflationCounters) = Unit
}
