package lineth.conflation.calculators

import linea.domain.AggregationInterval
import linea.domain.AggregationUnit

fun interface AggregationHandler {
  fun onAggregation(aggregation: AggregationInterval)

  companion object {
    internal val NOOP_HANDLER: AggregationHandler = AggregationHandler { }
  }
}

enum class AggregationTriggerType {
  TIME_LIMIT,
  PROOF_LIMIT,
  BLOB_LIMIT,

  /** The aggregation's block span reached the configured limit. */
  BLOCKS_LIMIT,

  /** The aggregation's units' data reached the configured limit. */
  DATA_LIMIT,

  /**
   * Aggregation trigger by target block numbers specified in the configuration.
   * This is meant for either Development,  Testing or Match specific blobs sent to L1.
   */
  TARGET_BLOCK_NUMBER,

  /**
   * Aggregation trigger by hard fork events (timestamp-based or TTD-based).
   * When a hard fork is detected, any pending aggregation should be finalized.
   */
  HARD_FORK,

  /**
   * Aggregation trigger for forced transaction invalidity proof generation.
   * When a forced transaction is detected, create an aggregation boundary at the FTX execution block
   * to isolate the FTX for invalidity proof generation.
   */
  FORCED_TRANSACTION,
}

data class AggregationTrigger(
  val aggregationTriggerType: AggregationTriggerType,
  val aggregation: AggregationInterval,
)

fun interface AggregationTriggerHandler {
  fun onAggregationTrigger(aggregationTrigger: AggregationTrigger)

  companion object {
    internal val NOOP_HANDLER: AggregationTriggerHandler = AggregationTriggerHandler { }
  }
}

/**
 * Groups consecutive [AggregationUnit]s (blobs before the RISC-V cutover, rollups after it) into aggregations. A
 * trigger typed to [AggregationUnit] works for any unit; one typed to a specific unit only fits a calculator of that
 * unit.
 *
 * The proof aggregation can be triggered by the following conditions:
 *  - proof limit: when the units' proofs reach a certain limit configured;
 *  - blob limit: when (blobs) reach a certain limit configured;
 *  - blocks limit: when the aggregation's block span reaches a certain limit configured;
 *  - data limit: when the units' data (e.g. a rollup's blob bytes) reaches a certain limit configured;
 *  - forced transaction was rejected: when an invalid (BadNonce) forced transaction is detected at block B, we need to
 *      make aggregation boundary at B-1, to include invalidity proof a beginning of next aggregation;
 *  - Finalization deadline: the time elapsed between first block’s timestamp in the first submitted blob and
 *     current time is greater than a finalization deadline configured.
 */
interface AggregationCalculator<in T : AggregationUnit> {
  fun newBlob(unit: T)

  fun onAggregation(aggregationHandler: AggregationHandler)
}

interface AggregationTriggerCalculator<in T : AggregationUnit> {
  fun newBlob(unit: T)

  fun reset()
}

interface SyncAggregationTriggerCalculator<in T : AggregationUnit> : AggregationTriggerCalculator<T> {
  fun checkAggregationTrigger(unit: T): AggregationTrigger?
}

interface DeferredAggregationTriggerCalculator<in T : AggregationUnit> : AggregationTriggerCalculator<T> {
  fun onAggregationTrigger(aggregationTriggerHandler: AggregationTriggerHandler)
}
