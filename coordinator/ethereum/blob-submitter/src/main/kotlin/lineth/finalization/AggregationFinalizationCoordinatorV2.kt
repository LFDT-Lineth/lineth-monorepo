package lineth.finalization

import io.vertx.core.Vertx
import linea.clients.RollupAggregationProofResponseV1
import linea.contract.l1.FinalizationDataV5
import linea.contract.l1.LinethFinalizationSmartContractClient
import linea.contract.l1.LinethRollupFinalizedState
import linea.contract.l1.LinethRollupSmartContractClientReadOnlyFinalizedStateProvider
import linea.domain.BlockParameter
import linea.domain.FinalizationSubmittedEvent
import linea.kotlin.encodeHex
import linea.kotlin.trimToMinutePrecision
import linea.kotlin.zeroHash32
import linea.timer.TimerSchedule
import linea.timer.VertxPeriodicPollingService
import lineth.gaspricing.GasPriceCapProviderV2
import lineth.persistence.AggregationsRepositoryV2
import lineth.submission.logUnhandledError
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.function.Consumer
import kotlin.time.Clock
import kotlin.time.Duration
import kotlin.time.Instant

/**
 * Finalizes RISC-V aggregations on L1. On each tick it pins the nonce and the eth_call preflight to the latest L1 block,
 * and reads everything else at that same block, so that the calldata, the nonce and the preflight agree:
 *  1. gets the last finalized state from the contract storage, with [finalizedStateProvider], which reads every field
 *  at the same L1 block;
 *  2. loads the proven aggregation that starts right after the last finalized L2 block;
 *  3. waits until the aggregation's `endDataRollingHash` is on L1, with
 *  [LinethFinalizationSmartContractClient.dataRollingHashExists], since `finalizeBlocks` reverts otherwise;
 *  4. submits the aggregation, after an eth_call.
 */
class AggregationFinalizationCoordinatorV2(
  private val config: Config,
  private val lineaSmartContractClient: LinethFinalizationSmartContractClient,
  private val finalizedStateProvider: LinethRollupSmartContractClientReadOnlyFinalizedStateProvider,
  private val aggregationsRepository: AggregationsRepositoryV2,
  private val aggregationSubmitter: AggregationSubmitterV2,
  private val vertx: Vertx,
  private val clock: Clock,
  private val log: Logger = LogManager.getLogger(AggregationFinalizationCoordinatorV2::class.java),
) : VertxPeriodicPollingService(
  vertx = vertx,
  pollingIntervalMs = config.pollingInterval.inWholeMilliseconds,
  log = log,
  name = "AggregationFinalizationCoordinatorV2",
  timerSchedule = TimerSchedule.FIXED_DELAY,
) {
  /**
   * @property proofType the `_proofType` of `finalizeBlocks`: the index of the verifier of the aggregation proofs
   */
  class Config(
    val pollingInterval: Duration,
    val proofSubmissionDelay: Duration,
    val proofType: UInt,
  )

  /** An aggregation to finalize, and the last finalized state on L1 that it continues from. */
  internal data class AggregationToFinalize(
    val aggregation: RollupAggregationProofResponseV1,
    val startBlockTimestamp: Instant,
    val lastFinalizedState: LinethRollupFinalizedState,
  )

  override fun action(): SafeFuture<Unit> {
    return lineaSmartContractClient.updateNonceAndReferenceBlockToLastL1Block()
      .thenCompose { blockAndNonce ->
        // The nonce and the eth_call preflight are pinned to this block: reading at LATEST instead could see a
        // finalization or a blob submission that landed since, and build calldata that the preflight rejects.
        val l1Block = BlockParameter.BlockNumber(blockAndNonce.blockNumber)
        finalizedStateProvider.getLatestFinalizedState(l1Block)
          .thenCompose(::getAggregationToFinalize)
          .thenCompose { aggregationToFinalize ->
            if (aggregationToFinalize == null) {
              SafeFuture.completedFuture(Unit)
            } else {
              finalizeOnceDataIsOnL1(aggregationToFinalize, l1Block)
            }
          }
      }
  }

  private fun getAggregationToFinalize(
    lastFinalizedState: LinethRollupFinalizedState,
  ): SafeFuture<AggregationToFinalize?> {
    val lastFinalizedBlockNumber = lastFinalizedState.blockNumber
    val endBlockCreatedBefore = clock.now().minus(config.proofSubmissionDelay).trimToMinutePrecision()
    log.debug(
      "fetching aggregation proof for finalization: lastFinalizedBlockNumber={} cutOffTime={}",
      lastFinalizedBlockNumber,
      endBlockCreatedBefore,
    )
    return aggregationsRepository.getAggregationsToFinalize(
      fromBlockNumber = lastFinalizedBlockNumber.toLong() + 1,
      finalEndBlockCreatedBefore = endBlockCreatedBefore,
      maximumNumberOfProofs = 1,
    )
      .thenApply { aggregations ->
        val aggregation = aggregations.firstOrNull()
        if (aggregation == null) {
          log.debug(
            "no aggregation to finalize: lastFinalizedBlockNumber={} cutOffTime={}",
            lastFinalizedBlockNumber,
            endBlockCreatedBefore,
          )
          null
        } else {
          AggregationToFinalize(
            aggregation = checkNotNull(aggregation.aggregationProof) {
              "proven aggregation=${aggregation.intervalString()} has no proof"
            },
            startBlockTimestamp = aggregation.startBlockTimestamp,
            lastFinalizedState = lastFinalizedState,
          )
        }
      }
  }

  private fun finalizeOnceDataIsOnL1(
    aggregationToFinalize: AggregationToFinalize,
    l1Block: BlockParameter.BlockNumber,
  ): SafeFuture<Unit> {
    val aggregation = aggregationToFinalize.aggregation
    val endDataRollingHash = aggregation.publicInputs.endDataRollingHash
    return lineaSmartContractClient.dataRollingHashExists(
      blockParameter = l1Block,
      dataRollingHash = endDataRollingHash,
    )
      .thenCompose { endDataRollingHashExists ->
        if (!endDataRollingHashExists) {
          log.debug(
            "aggregation={} endDataRollingHash={} not yet submitted on L1, waiting for it",
            aggregation.intervalString(),
            endDataRollingHash.encodeHex(),
          )
          SafeFuture.completedFuture(Unit)
        } else {
          aggregationSubmitter.submitAggregationAfterEthCall(
            startBlockNumber = aggregation.startBlockNumber,
            endBlockNumber = aggregation.endBlockNumber,
            startBlockTimestamp = aggregationToFinalize.startBlockTimestamp,
            finalizationData = toFinalizationData(aggregationToFinalize, config.proofType),
          ).thenApply { }
        }
      }
  }

  override fun handleError(error: Throwable) {
    logUnhandledError(log = log, errorOrigin = "aggregation finalization", error = error)
  }

  companion object {
    /**
     * Maps an aggregation proof to the `finalizeBlocks` data, following `finalize_rollup` in
     * `rollup_spec/src/rollup_spec/l1_rollup.py`. `lastFinalizedTimestamp` and `lastFinalizedL1RollingHashMessageNumber`
     * come from the last finalized state on L1.
     *
     * `lastFinalizedL1RollingHash` and `lastFinalizedForcedTransactionRollingHash` are zero-hash placeholders: they
     * are to be removed from the contract, which looks the rolling hashes up from its own storage (see
     * `FinalizationDataV5` in PR #4446). Until then, a contract that still checks them against its stored state rejects
     * a finalization that follows a forced transaction or an L1 to L2 message.
     *
     * Known gap: the aggregation guest's own VK, [RollupAggregationProofResponseV1.programVk], is not sent.
     * `verifierKeys` carries only the inner guests' VKs (`programVks`). In `finalize_rollup`, L1 takes the aggregation
     * VK as calldata (`aggregation_program_vk`), checks it against `approvedAggregationProgramVks` and passes it to the
     * verifier as the second public input, but `FinalizationDataV5` has no field for it yet. Map it once the contract
     * ABI has one.
     */
    internal fun toFinalizationData(
      aggregationToFinalize: AggregationToFinalize,
      proofType: UInt,
    ): FinalizationDataV5 {
      val (aggregation, _, lastFinalizedState) = aggregationToFinalize
      val pi = aggregation.publicInputs
      return FinalizationDataV5(
        aggregatedProof = aggregation.proof,
        proofType = proofType,
        parentBlockHash = pi.parentBlockHash,
        endBlockNumber = pi.endBlockNumber,
        lastFinalizedTimestamp = lastFinalizedState.blockTimestamp,
        finalTimestamp = pi.endBlockTimestamp,
        lastFinalizedL1RollingHash = zeroHash32(),
        l1RollingHash = pi.endL1L2BridgeMessageRollingHash,
        lastFinalizedL1RollingHashMessageNumber = lastFinalizedState.messageNumber,
        l1RollingHashMessageNumber = pi.endL1L2BridgeMessageNumber,
        l2MerkleTreesDepth = pi.l2L1TreeDepth.toUInt(),
        lastFinalizedForcedTransactionNumber = pi.parentFtxNumber,
        finalForcedTransactionNumber = pi.endFtxNumber,
        lastFinalizedForcedTransactionRollingHash = zeroHash32(),
        finalBlockHash = pi.endBlockHash,
        parentDataRollingHash = pi.parentDataRollingHash,
        endDataRollingHash = pi.endDataRollingHash,
        startOffset = pi.parentSharedBlobCarryOverTailBytes.toULong(),
        endOffset = pi.finalSharedBlobCarryOverTailBytes.toULong(),
        l2MerkleRoots = pi.l2L1Roots,
        filteredAddresses = pi.filteredAddresses,
        verifierKeys = pi.programVks,
        l2MessagingBlocksOffsets = encodeL2MessagingBlocksOffsets(pi.l2MessagingBlocksOffsets),
      )
    }

    /** Each offset as 2 bytes big-endian, as L1 reads them (`uint16`). */
    internal fun encodeL2MessagingBlocksOffsets(offsets: List<ULong>): ByteArray {
      val encoded = ByteArray(offsets.size * 2)
      offsets.forEachIndexed { i, offset ->
        require(offset <= 0xFFFFUL) { "l2MessagingBlocksOffsets[$i]=$offset exceeds uint16" }
        encoded[2 * i] = (offset shr 8).toByte()
        encoded[2 * i + 1] = offset.toByte()
      }
      return encoded
    }

    fun create(
      config: Config,
      aggregationsRepository: AggregationsRepositoryV2,
      lineaSmartContractClient: LinethFinalizationSmartContractClient,
      finalizedStateProvider: LinethRollupSmartContractClientReadOnlyFinalizedStateProvider,
      gasPriceCapProvider: GasPriceCapProviderV2?,
      aggregationSubmittedEventConsumer: Consumer<FinalizationSubmittedEvent>,
      vertx: Vertx,
      clock: Clock,
    ): AggregationFinalizationCoordinatorV2 {
      return AggregationFinalizationCoordinatorV2(
        config = config,
        lineaSmartContractClient = lineaSmartContractClient,
        finalizedStateProvider = finalizedStateProvider,
        aggregationsRepository = aggregationsRepository,
        aggregationSubmitter = AggregationSubmitterV2Impl(
          lineaSmartContractClient = lineaSmartContractClient,
          gasPriceCapProvider = gasPriceCapProvider,
          aggregationSubmittedEventConsumer = aggregationSubmittedEventConsumer,
          clock = clock,
        ),
        vertx = vertx,
        clock = clock,
      )
    }
  }
}
