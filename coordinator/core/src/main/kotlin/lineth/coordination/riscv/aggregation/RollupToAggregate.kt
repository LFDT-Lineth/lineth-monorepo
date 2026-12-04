package lineth.coordination.riscv.aggregation

import linea.domain.AggregationUnit
import linea.domain.BlockIntervalProofIndex
import linea.domain.RiscvRollupRecord
import kotlin.time.Instant

/**
 * A proven RISC-V rollup, as the aggregation calculator sees it. An aggregation recursively verifies one proof per
 * rollup, so [proofsCount] is 1.
 *
 * @property proofHash the rollup proof's index hash, which names its response file
 * @property dataSizeBytes the bytes of the blobs the rollup covers. Adjacent rollups may share a blob, whose bytes then
 *   count towards both.
 */
data class RollupToAggregate(
  override val startBlockNumber: ULong,
  override val endBlockNumber: ULong,
  override val startBlockTimestamp: Instant,
  override val endBlockTimestamp: Instant,
  override val batchesCount: UInt,
  val proofHash: ByteArray,
  val dataSizeBytes: ULong,
) : AggregationUnit {
  override val proofsCount: UInt
    get() = 1u

  /** The index of this rollup's proof, which the aggregation request lists. */
  fun toProofIndex(): BlockIntervalProofIndex =
    BlockIntervalProofIndex(
      startBlockNumber = startBlockNumber,
      endBlockNumber = endBlockNumber,
      startBlockTimestamp = startBlockTimestamp,
      hash = proofHash,
    )

  override fun equals(other: Any?): Boolean {
    if (this === other) return true
    if (javaClass != other?.javaClass) return false

    other as RollupToAggregate

    if (startBlockNumber != other.startBlockNumber) return false
    if (endBlockNumber != other.endBlockNumber) return false
    if (startBlockTimestamp != other.startBlockTimestamp) return false
    if (endBlockTimestamp != other.endBlockTimestamp) return false
    if (batchesCount != other.batchesCount) return false
    if (!proofHash.contentEquals(other.proofHash)) return false
    if (dataSizeBytes != other.dataSizeBytes) return false

    return true
  }

  override fun hashCode(): Int {
    var result = startBlockNumber.hashCode()
    result = 31 * result + endBlockNumber.hashCode()
    result = 31 * result + startBlockTimestamp.hashCode()
    result = 31 * result + endBlockTimestamp.hashCode()
    result = 31 * result + batchesCount.hashCode()
    result = 31 * result + proofHash.contentHashCode()
    result = 31 * result + dataSizeBytes.hashCode()
    return result
  }
}

/** This rollup as an aggregation unit, without its blob bytes. */
fun RiscvRollupRecord.toRollupToAggregate(): RollupToAggregate =
  RollupToAggregate(
    startBlockNumber = startBlockNumber,
    endBlockNumber = endBlockNumber,
    startBlockTimestamp = startBlockTimestamp,
    endBlockTimestamp = endBlockTimestamp,
    batchesCount = totalBatchesCount,
    proofHash = proofHash,
    dataSizeBytes = blobsData.sumOf { it.blobBytes.size.toULong() },
  )
