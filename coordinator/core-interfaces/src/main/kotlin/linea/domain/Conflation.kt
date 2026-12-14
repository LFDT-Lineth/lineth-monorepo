package linea.domain

import linea.kotlin.isSortedBy
import net.consensys.linea.traces.TracesCounters
import kotlin.time.Instant

data class BlocksConflation(
  val blocks: List<Block>,
  val conflationResult: ConflationCalculationResult,
) : BlockInterval {
  init {
    require(blocks.isSortedBy { it.number }) { "Blocks list must be sorted by blockNumber" }
  }

  override val startBlockNumber: ULong
    get() = blocks.first().number
  override val endBlockNumber: ULong
    get() = blocks.last().number
}

data class Batch(
  val startBlockNumber: ULong,
  val endBlockNumber: ULong,
  val proofIndexHash: ByteArray? = null,
) {
  init {
    require(startBlockNumber <= endBlockNumber) {
      "startBlockNumber ($startBlockNumber) must be less than or equal to endBlockNumber ($endBlockNumber)"
    }
  }

  enum class Status {
    Finalized, // Batch is finalized on L1
    Proven, // Batch is ready to be sent to L1 to be finalized
  }

  fun intervalString(): String = CommonDomainFunctions.blockIntervalString(startBlockNumber, endBlockNumber)

  fun toStringSummary(): String {
    return "Batch(startBlockNumber=$startBlockNumber, endBlockNumber=$endBlockNumber)"
  }

  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false
    other as Batch
    if (startBlockNumber != other.startBlockNumber) return false
    if (endBlockNumber != other.endBlockNumber) return false
    if (!proofIndexHash.contentEquals(other.proofIndexHash)) return false
    return true
  }

  override fun hashCode(): Int {
    var result = startBlockNumber.hashCode()
    result = 31 * result + endBlockNumber.hashCode()
    result = 31 * result + proofIndexHash.contentHashCode()
    return result
  }
}

enum class ConflationTrigger(val triggerPriority: Int) {
  // Business logic needs priority to pick the trigger in case multiple calculators trigger conflation.
  // the lower index of triggerPriority, the higher priority it has.
  // TARGET_BLOCK_NUMBER and FORCED_TRANSACTION need to be the highest priority
  // as it is used as conflation, blob and aggregation boundary.
  TARGET_BLOCK_NUMBER(1),
  FORCED_TRANSACTION(2),
  COINBASE_CHANGE(3),
  HARD_FORK(4),
  DATA_LIMIT(5),

  // RISC-V batches: the batch's uncompressed bytes, the RLP of its blocks, would exceed the limit.
  DATA_LIMIT_UNCOMPRESSED(6),

  // RISC-V batches: the batch's gas used would exceed the limit.
  GAS_LIMIT(7),

  // RISC-V batches: the batch's transaction count would exceed the limit.
  TX_LIMIT(8),
  TRACES_LIMIT(9),
  TIME_LIMIT(10),
  BLOCKS_LIMIT(11),
}

data class ConflationCalculationResult(
  override val startBlockNumber: ULong,
  override val endBlockNumber: ULong,
  val conflationTrigger: ConflationTrigger,
  val tracesCounters: TracesCounters,
) : BlockInterval {
  init {
    require(startBlockNumber <= endBlockNumber) {
      "startBlockNumber ($startBlockNumber) must be less than or equal to endBlockNumber ($endBlockNumber)"
    }
  }
}

data class BlockCounters(
  val blockNumber: ULong,
  val blockTimestamp: Instant,
  val tracesCounters: TracesCounters,
  val blockRLPEncoded: ByteArray,
  val numOfTransactions: UInt = 0u,
  val gasUsed: ULong = 0uL,
  val coinbase: String,
) {
  override fun toString(): String {
    return "BlockCounters(blockNumber=$blockNumber, " +
      "blockTimestamp=$blockTimestamp, " +
      "tracesCounters=$tracesCounters, " +
      "blockRLPEncoded=${blockRLPEncoded.size}bytes, " +
      "coinbase=$coinbase)"
  }

  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as BlockCounters

    if (blockNumber != other.blockNumber) return false
    if (blockTimestamp != other.blockTimestamp) return false
    if (tracesCounters != other.tracesCounters) return false
    if (!blockRLPEncoded.contentEquals(other.blockRLPEncoded)) return false
    if (numOfTransactions != other.numOfTransactions) return false
    if (gasUsed != other.gasUsed) return false
    if (coinbase != other.coinbase) return false

    return true
  }

  override fun hashCode(): Int {
    var result = blockNumber.hashCode()
    result = 31 * result + blockTimestamp.hashCode()
    result = 31 * result + tracesCounters.hashCode()
    result = 31 * result + blockRLPEncoded.contentHashCode()
    result = 31 * result + numOfTransactions.hashCode()
    result = 31 * result + gasUsed.hashCode()
    result = 31 * result + coinbase.hashCode()
    return result
  }
}
