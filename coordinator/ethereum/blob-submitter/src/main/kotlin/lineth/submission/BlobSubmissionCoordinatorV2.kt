package lineth.submission

import io.vertx.core.Vertx
import linea.contract.l1.LineaSmartContractClient
import linea.contract.l1.LineaValidiumSmartContractClient
import linea.contract.l1.LinethRollupSmartContractClient
import linea.domain.BlobData
import linea.domain.BlobSubmittedEvent
import linea.domain.BlockInterval
import linea.domain.RiscvRollupRecord
import linea.domain.toBlockIntervalsString
import linea.kotlin.trimToMinutePrecision
import linea.timer.TimerSchedule
import linea.timer.VertxPeriodicPollingService
import lineth.gaspricing.GasPriceCapProviderV2
import lineth.persistence.AggregationsRepositoryG
import lineth.persistence.RiscvRollupsDao
import net.consensys.linea.async.AsyncFilter
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.function.Consumer
import kotlin.time.Clock
import kotlin.time.Duration

/**
 * Submits the blobs of RISC-V rollups to L1. On each tick it:
 *  1. loads the consecutive rollups after the last finalized L2 block;
 *  2. keeps the leading rollups that an aggregation covers;
 *  3. lists their blobs in stream order, a blob shared by two rollups once, flagging the blobs that end a rollup or an
 *  aggregation;
 *  4. leaves out the blobs already submitted to L1, with [alreadySubmittedBlobsFilter];
 *  5. keeps the first [Config.maxBlobsToSubmitPerTick] blobs, the rest being submitted on later ticks;
 *  6. eth_calls the first transaction and, if it passes, submits them all.
 */
class BlobSubmissionCoordinatorV2(
  private val config: Config,
  private val riscvRollupsDao: RiscvRollupsDao,
  private val aggregationsRepository: AggregationsRepositoryG<out BlockInterval>,
  private val lineaSmartContractClient: LineaSmartContractClient,
  private val blobSubmitter: BlobSubmitterV2,
  private val vertx: Vertx,
  private val clock: Clock,
  private val alreadySubmittedBlobsFilter: AsyncFilter<BlobData>,
  private val log: Logger = LogManager.getLogger(BlobSubmissionCoordinatorV2::class.java),
) : VertxPeriodicPollingService(
  vertx = vertx,
  pollingIntervalMs = config.pollingInterval.inWholeMilliseconds,
  log = log,
  name = "BlobSubmissionCoordinatorV2",
  timerSchedule = TimerSchedule.FIXED_DELAY,
) {
  class Config(
    val pollingInterval: Duration,
    val proofSubmissionDelay: Duration,
    val maxBlobsToSubmitPerTick: UInt,
    val targetBlobsToSubmitPerTx: UInt,
  ) {
    init {
      require(maxBlobsToSubmitPerTick > 0u) {
        "maxBlobsToSubmitPerTick=$maxBlobsToSubmitPerTick must be greater than 0"
      }
      require(targetBlobsToSubmitPerTx > 0u) {
        "targetBlobsToSubmitPerTx=$targetBlobsToSubmitPerTx must be greater than 0"
      }
      require(maxBlobsToSubmitPerTick >= targetBlobsToSubmitPerTx) {
        "maxBlobsToSubmitPerTick=$maxBlobsToSubmitPerTick must be greater or equal to" +
          " targetBlobsToSubmitPerTx=$targetBlobsToSubmitPerTx"
      }
    }
  }

  override fun action(): SafeFuture<Unit> {
    return lineaSmartContractClient.updateNonceAndReferenceBlockToLastL1Block()
      .thenCompose { l1Reference ->
        lineaSmartContractClient.finalizedL2BlockNumber()
          .thenPeek { finalizedL2BlockNumber ->
            log.debug(
              "tick: l1BlockNumber={} nonce={} lastFinalizedBlockNumber={}",
              l1Reference.blockNumber,
              l1Reference.nonce,
              finalizedL2BlockNumber,
            )
          }
      }
      .thenCompose(::getBlobsToSubmit)
      .thenCompose { blobsToSubmit ->
        if (blobsToSubmit.isEmpty()) {
          SafeFuture.completedFuture(Unit)
        } else {
          submitBlobsAfterEthCall(blobsToSubmit)
        }
      }
  }

  private fun getBlobsToSubmit(lastFinalizedBlockNumber: ULong): SafeFuture<List<BlobToSubmit>> {
    val endBlockCreatedBefore = clock.now().minus(config.proofSubmissionDelay).trimToMinutePrecision()

    return riscvRollupsDao.getConsecutiveRollupsFromBlockNumber(
      startingBlockNumberInclusive = lastFinalizedBlockNumber.inc(),
      endBlockCreatedBefore = endBlockCreatedBefore,
    )
      .thenCompose { rollups -> keepRollupsWithAggregation(lastFinalizedBlockNumber, rollups) }
      .thenCompose { (rollups, aggregationEndBlockNumbers) ->
        val blobs = toBlobsToSubmit(rollups, aggregationEndBlockNumbers)
        filterOutAlreadySubmittedBlobs(blobs)
          .thenApply { blobsNotSubmitted -> blobsNotSubmitted.take(config.maxBlobsToSubmitPerTick.toInt()) }
          .thenPeek { blobsToSubmit ->
            if (blobsToSubmit.isEmpty()) {
              log.debug(
                "skipping blob submission: lastFinalizedBlockNumber={} cutOffTime={} rollupsWithAggregation={}",
                lastFinalizedBlockNumber,
                endBlockCreatedBefore,
                rollups.toBlockIntervalsString(),
              )
            } else {
              log.info(
                "blobs to submit: lastFinalizedBlockNumber={} cutOffTime={} maxBlobsToSubmitPerTick={} " +
                  "rollupsWithAggregation={} rollupsToSubmit={} blobsToSubmit={}",
                lastFinalizedBlockNumber,
                endBlockCreatedBefore,
                config.maxBlobsToSubmitPerTick,
                rollups.toBlockIntervalsString(),
                rollupsIntervalString(blobsToSubmit),
                blobsToSubmit.size,
              )
            }
          }
      }
  }

  /**
   * Keeps the leading rollups that lie inside an aggregation, so the rollups to submit stay consecutive.
   * Returns them with the end block numbers of the aggregations.
   */
  private fun keepRollupsWithAggregation(
    lastFinalizedBlockNumber: ULong,
    rollups: List<RiscvRollupRecord>,
  ): SafeFuture<Pair<List<RiscvRollupRecord>, Set<ULong>>> {
    if (rollups.isEmpty()) {
      return SafeFuture.completedFuture(emptyList<RiscvRollupRecord>() to emptySet())
    }
    return aggregationsRepository.getProofsToFinalize(
      fromBlockNumber = lastFinalizedBlockNumber.inc().toLong(),
      finalEndBlockCreatedBefore = clock.now().minus(config.proofSubmissionDelay),
      // each aggregation covers at least one rollup
      maximumNumberOfProofs = rollups.size,
    ).thenApply { aggregations ->
      val rollupsWithAggregation = rollups
        .takeWhile { rollup -> aggregations.any { aggregation -> aggregation.contains(rollup) } }
      log.debug(
        "rollups with aggregation: lastFinalizedBlockNumber={} rollups={} aggregations={} " +
          "rollupsWithAggregation={}",
        lastFinalizedBlockNumber,
        rollups.toBlockIntervalsString(),
        aggregations.toBlockIntervalsString(),
        rollupsWithAggregation.toBlockIntervalsString(),
      )
      rollupsWithAggregation to aggregations.map { it.endBlockNumber }.toSet()
    }
  }

  /**
   * Filters out the blobs already submitted to L1. The filter checks the blobs in stream order and returns the ones
   * after the last blob found on L1.
   */
  private fun filterOutAlreadySubmittedBlobs(blobs: List<BlobToSubmit>): SafeFuture<List<BlobToSubmit>> {
    if (blobs.isEmpty()) {
      return SafeFuture.completedFuture(emptyList())
    }
    return alreadySubmittedBlobsFilter.invoke(blobs.map { it.blobData })
      .thenApply { blobsNotSubmitted -> blobs.drop(blobs.size - blobsNotSubmitted.size) }
  }

  private fun submitBlobsAfterEthCall(blobs: List<BlobToSubmit>): SafeFuture<Unit> {
    return blobSubmitter
      .submitBlobCall(blobs)
      .thenApply { true }
      .exceptionally { th ->
        logSubmissionError(
          log,
          rollupsIntervalString(blobs),
          th,
          isEthCall = true,
        )
        false
      }
      .thenCompose { ethCallSucceeded ->
        // this is to avoid doubling up the error. It was already logged in the previous step
        if (ethCallSucceeded) {
          blobSubmitter.submitBlobs(blobs)
        } else {
          SafeFuture.completedFuture(emptyList())
        }
      }.thenApply { }
  }

  override fun handleError(error: Throwable) {
    logUnhandledError(log = log, errorOrigin = "blob submission", error = error)
  }

  companion object {
    /**
     * Lists the blobs of [rollups], in stream order. A blob shared by two rollups is listed once, with the earlier
     * rollup, the one it ends. A rollup lying inside the blob it shares with the previous rollup has no blob of its
     * own: that blob, which also ends it, then spans both rollups.
     */
    fun toBlobsToSubmit(rollups: List<RiscvRollupRecord>, aggregationEndBlockNumbers: Set<ULong>): List<BlobToSubmit> {
      val blobs = mutableListOf<BlobToSubmit>()
      for (rollup in rollups) {
        val endsAggregation = rollup.endBlockNumber in aggregationEndBlockNumbers
        val ownBlobs =
          if (rollup.parentSharedBlobCarryOverTailBytes > 0u) rollup.blobsData.drop(1) else rollup.blobsData
        if (ownBlobs.isEmpty()) {
          // no previous blob: it was submitted with the last finalized rollup
          val sharedBlob = blobs.removeLastOrNull() ?: continue
          blobs += sharedBlob.copy(
            endBlockNumber = rollup.endBlockNumber,
            endBlockTimestamp = rollup.endBlockTimestamp,
            endsAggregation = sharedBlob.endsAggregation || endsAggregation,
          )
        } else {
          ownBlobs.forEachIndexed { index, blobData ->
            val isLast = index == ownBlobs.lastIndex
            blobs += BlobToSubmit(
              blobData = blobData,
              startBlockNumber = rollup.startBlockNumber,
              endBlockNumber = rollup.endBlockNumber,
              startBlockTimestamp = rollup.startBlockTimestamp,
              endBlockTimestamp = rollup.endBlockTimestamp,
              endsRollup = isLast,
              endsAggregation = isLast && endsAggregation,
            )
          }
        }
      }
      return blobs
    }

    fun create(
      config: Config,
      riscvRollupsDao: RiscvRollupsDao,
      aggregationsRepository: AggregationsRepositoryG<out BlockInterval>,
      lineaSmartContractClient: LineaSmartContractClient,
      gasPriceCapProvider: GasPriceCapProviderV2?,
      alreadySubmittedBlobsFilter: AsyncFilter<BlobData> =
        L1DataRollingHashBasedAlreadySubmittedBlobsFilter(lineaSmartContractClient),
      blobSubmittedEventDispatcher: Consumer<BlobSubmittedEvent>,
      vertx: Vertx,
      clock: Clock,
    ): BlobSubmissionCoordinatorV2 {
      val blobSubmitter = when (lineaSmartContractClient) {
        is LinethRollupSmartContractClient -> {
          BlobSubmitterAsEIP4844MultipleBlobsPerTxV2(
            contract = lineaSmartContractClient,
            targetBlobsPerTransaction = config.targetBlobsToSubmitPerTx,
            gasPriceCapProvider = gasPriceCapProvider,
            blobSubmittedEventConsumer = blobSubmittedEventDispatcher,
            clock = clock,
          )
        }

        is LineaValidiumSmartContractClient -> {
          ValidiumBlobSubmitterV2(
            contract = lineaSmartContractClient,
            gasPriceCapProvider = gasPriceCapProvider,
            blobSubmittedEventConsumer = blobSubmittedEventDispatcher,
            clock = clock,
          )
        }

        else -> throw IllegalArgumentException(
          "Unsupported LineaSmartContractClient type: ${lineaSmartContractClient::class.java.name} " +
            "for BlobSubmissionCoordinatorV2 creation",
        )
      }

      return BlobSubmissionCoordinatorV2(
        config = config,
        riscvRollupsDao = riscvRollupsDao,
        aggregationsRepository = aggregationsRepository,
        lineaSmartContractClient = lineaSmartContractClient,
        blobSubmitter = blobSubmitter,
        vertx = vertx,
        clock = clock,
        alreadySubmittedBlobsFilter = alreadySubmittedBlobsFilter,
      )
    }
  }
}
