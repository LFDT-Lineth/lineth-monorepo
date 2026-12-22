package lineth.coordinator.config.v2

import linea.blob.BlobCompressorVersion
import linea.blob.ShnarfCalculatorVersion
import linea.domain.RetryConfig
import net.consensys.linea.traces.TracesCounters
import java.net.URL
import java.nio.file.Path
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

data class ConflationConfig(
  override val disabled: Boolean = false,
  val blocksLimit: UInt? = null,
  val forceStopConflationAtBlockInclusive: ULong? = null,
  val forceStopConflationAtBlockTimestampInclusive: Instant? = null,
  val blocksPollingInterval: Duration = 1.seconds,
  val conflationDeadline: Duration? = null, // disabled by default
  val conflationDeadlineCheckInterval: Duration = 10.seconds,
  // 24 second without blocks must elapse before conflation deadline is considered expired
  val conflationDeadlineLastBlockConfirmationDelay: Duration = 24.seconds,
  val consistentNumberOfBlocksOnL1ToWait: UInt = 32u, // 1 epoch
  val l2FetchBlocksLimit: UInt = UInt.MAX_VALUE,
  val l2Endpoint: URL,
  val l2EngineEndpoint: URL? = null,
  val l2RequestRetries: RetryConfig = RetryConfig.endlessRetry(
    backoffDelay = 1.seconds,
    failuresWarningThreshold = 3u,
  ),
  val l2GetLogsEndpoint: URL,
  val blobCompression: BlobCompression = BlobCompression(),
  val proofAggregation: ProofAggregation = ProofAggregation(),
  val tracesLimits: TracesCounters,
  val backtestingDirectory: Path? = null,
  val riscvStartingBlockTimestampInclusive: Instant? = null,
  val l2Executions: L2Executions? = null,
  val rollup: Rollup? = null,
  val rollupAggregation: RollupAggregation? = null,
  val pastForks: List<PastFork> = emptyList(),
) : FeatureToggle {
  /** An L2 fork that `eth_config` no longer reports. [systemContracts] is keyed by `eth_config` name. */
  data class PastFork(
    val activationTimestamp: Instant,
    val systemContracts: Map<String, String>,
  )

  /**
   * Batches: the conflations whose blocks one l2-execution proof covers. Every limit is optional, but at least one must
   * be set so batches end.
   */
  data class L2Executions(
    val blocksLimit: UInt? = null,
    val uncompressedDataLimit: ULong? = null,
    val gasLimit: ULong? = null,
    val txCountLimit: ULong? = null,
    val deadline: Duration? = null,
  ) {
    init {
      require(listOf(blocksLimit, uncompressedDataLimit, gasLimit, txCountLimit, deadline).any { it != null }) {
        "at least one of blocksLimit, uncompressedDataLimit, gasLimit, txCountLimit or deadline must be set"
      }
      require(blocksLimit == null || blocksLimit > 0u) { "blocksLimit must be > 0" }
      require(uncompressedDataLimit == null || uncompressedDataLimit > 0UL) { "uncompressedDataLimit must be > 0" }
      require(gasLimit == null || gasLimit > 0UL) { "gasLimit must be > 0" }
      require(txCountLimit == null || txCountLimit > 0UL) { "txCountLimit must be > 0" }
      require(deadline == null || deadline.isPositive()) { "deadline must be > 0" }
    }
  }

  /** RISC-V rollup stage: the DA stream, blob and rollup cut-offs, and rollup proof requests. */
  data class Rollup(
    val daCodec: String = "v0.1.0",
    val pollingInterval: Duration = 1.seconds,
    val maxConflationsToFeedPerTick: UInt = 100u,
    val blobDeadline: Duration? = null,
    val blobTargetEndBlocks: Set<ULong> = emptySet(),
    val conflationsLimit: UInt? = null,
    /** Maximum blocks a rollup spans, so every rollup fits in an aggregation. */
    val blocksLimit: UInt? = null,
    val deadline: Duration? = null,
    val uncompressedDataLimit: ULong? = null,
    val gasLimit: ULong? = null,
    val txCountLimit: ULong? = null,
  ) {
    init {
      require(maxConflationsToFeedPerTick > 0u) { "maxConflationsToFeedPerTick must be > 0" }
      require(conflationsLimit == null || conflationsLimit > 0u) { "conflationsLimit must be > 0" }
      require(blocksLimit == null || blocksLimit > 0u) { "blocksLimit must be > 0" }
    }
  }

  /**
   * RISC-V rollup aggregation stage: groups consecutive proven rollups into aggregations and requests their proofs.
   * Aggregations also end at [ProofAggregation.targetEndBlocks] and [ProofAggregation.timestampBasedHardForks].
   */
  data class RollupAggregation(
    val pollingInterval: Duration = 1.seconds,
    val rollupsLimit: UInt = MAX_ROLLUPS_LIMIT,
    val blocksLimit: UInt = MAX_BLOCKS_LIMIT,
    val deadline: Duration? = null,
    val waitForNoL2ActivityToTriggerAggregation: Boolean = false,
  ) {
    init {
      require(pollingInterval.isPositive()) { "pollingInterval must be > 0" }
      require(rollupsLimit in 1u..MAX_ROLLUPS_LIMIT) { "rollupsLimit must be in 1..$MAX_ROLLUPS_LIMIT" }
      require(blocksLimit in 1u..MAX_BLOCKS_LIMIT) { "blocksLimit must be in 1..$MAX_BLOCKS_LIMIT" }
      require(deadline == null || deadline.isPositive()) { "deadline must be > 0" }
    }

    companion object {
      /** Rollup proofs one aggregation proof can verify. */
      const val MAX_ROLLUPS_LIMIT: UInt = 1024u

      /** Blocks one aggregation can span: its L2 messaging block offsets, from its first block, are uint16. */
      const val MAX_BLOCKS_LIMIT: UInt = 65_535u
    }
  }

  data class BlobCompression(
    val blobSizeLimit: UInt = 102400u,
    val handlerPollingInterval: Duration = 1.seconds,
    val batchesLimit: UInt? = null,
    val blobCompressorVersion: BlobCompressorVersion = BlobCompressorVersion.V3,
  ) {
    val shnarfCalculatorVersion: ShnarfCalculatorVersion
      get() = when (blobCompressorVersion) {
        BlobCompressorVersion.V2 -> ShnarfCalculatorVersion.V1_2
        BlobCompressorVersion.V3 -> ShnarfCalculatorVersion.V3
        BlobCompressorVersion.V4 -> ShnarfCalculatorVersion.V3
      }
  }

  data class ProofAggregation(
    val proofsLimit: UInt = 300u,
    val blobsLimit: UInt? = null,
    val deadline: Duration = Duration.INFINITE,
    val deadlineCheckInterval: Duration = 30.seconds,
    val coordinatorPollingInterval: Duration = 3.seconds,
    val targetEndBlocks: List<ULong>? = null,
    val aggregationSizeMultipleOf: UInt = 1u,
    val timestampBasedHardForks: List<Instant> = emptyList(),
    val waitForNoL2ActivityToTriggerAggregation: Boolean = false,
    /** When true with [waitApiResumeAfterTargetBlock], block import pauses until L1 finalizes through the required height. */
    val waitTargetBlockL1Finalization: Boolean = false,
    /** When true with [waitTargetBlockL1Finalization], block import pauses until resume JSON-RPC is invoked. */
    val waitApiResumeAfterTargetBlock: Boolean = false,
  )
}
