package linea.domain

import kotlin.time.Instant

/**
 * A unit the aggregation calculator groups into aggregations: a blob before the RISC-V cutover, a rollup after it.
 */
interface AggregationUnit : BlockInterval {
  val startBlockTimestamp: Instant
  val endBlockTimestamp: Instant

  /** Proofs this unit adds to an aggregation, counted against the aggregation proof limit. */
  val proofsCount: UInt

  /** Batches this unit covers, counted in the aggregation's batch count. */
  val batchesCount: UInt
}
