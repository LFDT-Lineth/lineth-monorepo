package lineth.conflation.calculators

import lineth.coordination.riscv.aggregation.RollupToAggregate
import kotlin.random.Random
import kotlin.time.Instant

/** A RISC-V rollup to aggregate over [start]..[end]; timestamps are the block numbers in seconds. */
internal fun rollup(
  start: ULong,
  end: ULong,
  batchesCount: UInt = 2u,
  dataSizeBytes: ULong = 0UL,
): RollupToAggregate =
  RollupToAggregate(
    startBlockNumber = start,
    endBlockNumber = end,
    startBlockTimestamp = Instant.fromEpochSeconds(start.toLong()),
    endBlockTimestamp = Instant.fromEpochSeconds(end.toLong()),
    batchesCount = batchesCount,
    proofHash = Random.nextBytes(32),
    dataSizeBytes = dataSizeBytes,
  )
