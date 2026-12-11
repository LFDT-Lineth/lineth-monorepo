package lineth.finalization

import io.vertx.core.Vertx
import linea.clients.RollupAggregationProofResponseV1
import linea.clients.createRollupAggregationProofResponseV1
import linea.contract.l1.FakeLinethRollupSmartContractClient
import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.contract.l1.FinalizationDataV5
import linea.contract.l1.LinethFinalizationSmartContractClient
import linea.contract.l1.LinethRollupFinalizedState
import linea.contract.l1.LinethRollupSmartContractClientReadOnlyFinalizedStateProvider
import linea.domain.AggregationV2
import linea.domain.BlockParameter
import linea.domain.FinalizationSubmittedEvent
import linea.domain.gas.GasPriceCaps
import linea.kotlin.zeroHash32
import lineth.gaspricing.GasPriceCapProviderV2
import lineth.persistence.FakeAggregationsRepositoryV2
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class AggregationFinalizationCoordinatorV2Test {
  private val genesisTimestamp = Instant.parse("2026-01-01T00:00:00Z")
  private val proofType = 7u

  // blocks 1..10 are finalized on L1; aggregation2 and aggregation3 are to finalize
  private val lastFinalizedState = LinethRollupFinalizedState(
    blockNumber = 10UL,
    blockTimestamp = genesisTimestamp.plus(10.seconds),
    messageNumber = 5UL,
    forcedTransactionNumber = 3UL,
  )
  private val aggregation2 = aggregationProof(11UL..20UL, l2MessagingBlocksOffsets = listOf(1UL, 300UL))
  private val aggregation3 = aggregationProof(21UL..30UL)

  private lateinit var l1Contract: FakeLinethRollupSmartContractClientReadOnly
  private lateinit var lineaSmartContractClient: FakeLinethRollupSmartContractClient
  private lateinit var aggregationsRepository: FakeAggregationsRepositoryV2
  private lateinit var vertx: Vertx
  private val gasPriceCapTimestamps = CopyOnWriteArrayList<Instant>()
  private val submittedEvents = CopyOnWriteArrayList<FinalizationSubmittedEvent>()

  private fun aggregationProof(
    blocks: ULongRange,
    l2MessagingBlocksOffsets: List<ULong> = emptyList(),
  ): RollupAggregationProofResponseV1 =
    createRollupAggregationProofResponseV1(
      startBlockNumber = blocks.first,
      endBlockNumber = blocks.last,
      startBlockTime = genesisTimestamp.plus(blocks.first.toLong().seconds),
      endBlockTimestamp = genesisTimestamp.plus(blocks.last.toLong().seconds),
      l2MessagingBlocksOffsets = l2MessagingBlocksOffsets,
    )

  @BeforeEach
  fun beforeEach() {
    l1Contract = FakeLinethRollupSmartContractClientReadOnly()
    l1Contract.setFinalizedBlock(number = 10UL, timestamp = lastFinalizedState.blockTimestamp)
    l1Contract.finalizedStateProvider.l1FinalizedState = lastFinalizedState
    lineaSmartContractClient = FakeLinethRollupSmartContractClient(l1Contract)
    aggregationsRepository = FakeAggregationsRepositoryV2()
    vertx = Vertx.vertx(vertxTestOptions)
  }

  @AfterEach
  fun afterEach() {
    vertx.close().toCompletionStage().toCompletableFuture().get()
  }

  private fun saveAggregations(vararg aggregationProofs: RollupAggregationProofResponseV1) {
    aggregationProofs.forEach { proof ->
      aggregationsRepository.saveNewAggregation(
        AggregationV2(
          startBlockNumber = proof.startBlockNumber,
          endBlockNumber = proof.endBlockNumber,
          startBlockTimestamp = genesisTimestamp.plus(proof.startBlockNumber.toLong().seconds),
          batchCount = 1UL,
          aggregationProof = proof,
        ),
      ).get()
    }
  }

  private fun coordinator(
    now: Instant = genesisTimestamp.plus(1.hours),
    lineaSmartContractClient: LinethFinalizationSmartContractClient = this.lineaSmartContractClient,
    finalizedStateProvider: LinethRollupSmartContractClientReadOnlyFinalizedStateProvider = l1Contract,
  ) =
    AggregationFinalizationCoordinatorV2.create(
      config = AggregationFinalizationCoordinatorV2.Config(
        pollingInterval = 100.milliseconds,
        proofSubmissionDelay = 0.seconds,
        proofType = proofType,
      ),
      aggregationsRepository = aggregationsRepository,
      lineaSmartContractClient = lineaSmartContractClient,
      finalizedStateProvider = finalizedStateProvider,
      gasPriceCapProvider = object : GasPriceCapProviderV2 {
        override fun getGasPriceCaps(timestamp: Instant): SafeFuture<GasPriceCaps?> {
          gasPriceCapTimestamps.add(timestamp)
          return SafeFuture.completedFuture(null)
        }

        override fun getGasPriceCapsWithCoefficient(timestamp: Instant): SafeFuture<GasPriceCaps?> =
          SafeFuture.completedFuture(null)
      },
      aggregationSubmittedEventConsumer = { submittedEvents.add(it) },
      vertx = vertx,
      clock = FakeFixedClock(now),
    )

  private fun finalizations(): List<FinalizationDataV5> = lineaSmartContractClient.finalizeBlocksV9Calls.map { it.data }

  @Test
  fun `finalizes the aggregation after the last finalized block, continuing from the last finalized state`() {
    saveAggregations(aggregation2)
    l1Contract.storeDataRollingHash(aggregation2.publicInputs.endDataRollingHash)

    coordinator().action().get()

    val pi = aggregation2.publicInputs
    assertThat(finalizations()).containsExactly(
      FinalizationDataV5(
        aggregatedProof = aggregation2.proof,
        proofType = proofType,
        parentBlockHash = pi.parentBlockHash,
        endBlockNumber = 20UL,
        lastFinalizedTimestamp = lastFinalizedState.blockTimestamp,
        finalTimestamp = pi.endBlockTimestamp,
        lastFinalizedL1RollingHash = zeroHash32(),
        l1RollingHash = pi.endL1L2BridgeMessageRollingHash,
        lastFinalizedL1RollingHashMessageNumber = 5UL,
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
        l2MessagingBlocksOffsets = byteArrayOf(0x00, 0x01, 0x01, 0x2C),
      ),
    )
    assertThat(l1Contract.finalizedL2BlockNumber().get()).isEqualTo(20UL)
    assertThat(submittedEvents.map { it.endBlockNumber }).containsExactly(20UL)
    // gas price caps are for the aggregation's start block timestamp, from its record
    assertThat(gasPriceCapTimestamps).containsExactly(genesisTimestamp.plus(11.seconds))
  }

  @Test
  fun `waits until the endDataRollingHash of the aggregation is on L1`() {
    saveAggregations(aggregation2)
    val coordinator = coordinator()

    coordinator.action().get()
    assertThat(finalizations()).isEmpty()

    l1Contract.storeDataRollingHash(aggregation2.publicInputs.endDataRollingHash)
    coordinator.action().get()
    assertThat(finalizations().map { it.endBlockNumber }).containsExactly(20UL)
  }

  @Test
  fun `finalizes consecutive aggregations on successive ticks`() {
    saveAggregations(aggregation2, aggregation3)
    l1Contract.storeDataRollingHash(aggregation2.publicInputs.endDataRollingHash)
    l1Contract.storeDataRollingHash(aggregation3.publicInputs.endDataRollingHash)
    val coordinator = coordinator()

    coordinator.action().get()
    coordinator.action().get()

    assertThat(finalizations().map { it.endBlockNumber }).containsExactly(20UL, 30UL)
    // aggregation3 continues from the finalized state that aggregation2's finalization left on L1
    assertThat(finalizations()[1].lastFinalizedTimestamp).isEqualTo(aggregation2.publicInputs.endBlockTimestamp)
    assertThat(finalizations()[1].lastFinalizedL1RollingHashMessageNumber)
      .isEqualTo(aggregation2.publicInputs.endL1L2BridgeMessageNumber)
  }

  @Test
  fun `reads the state and the data rolling hash at the block that the nonce and preflight are pinned to`() {
    saveAggregations(aggregation2, aggregation3)
    l1Contract.storeDataRollingHash(aggregation2.publicInputs.endDataRollingHash)
    l1Contract.storeDataRollingHash(aggregation3.publicInputs.endDataRollingHash)
    val stateReadBlocks = CopyOnWriteArrayList<BlockParameter>()
    val dataRollingHashReadBlocks = CopyOnWriteArrayList<BlockParameter>()
    val coordinator = coordinator(
      lineaSmartContractClient = object : LinethFinalizationSmartContractClient by lineaSmartContractClient {
        override fun dataRollingHashExists(
          blockParameter: BlockParameter,
          dataRollingHash: ByteArray,
        ): SafeFuture<Boolean> {
          dataRollingHashReadBlocks.add(blockParameter)
          return lineaSmartContractClient.dataRollingHashExists(blockParameter, dataRollingHash)
        }
      },
      finalizedStateProvider = object : LinethRollupSmartContractClientReadOnlyFinalizedStateProvider {
        override fun getLatestFinalizedState(blockParameter: BlockParameter): SafeFuture<LinethRollupFinalizedState> {
          stateReadBlocks.add(blockParameter)
          return l1Contract.getLatestFinalizedState(blockParameter)
        }
      },
    )

    coordinator.action().get()
    coordinator.action().get()

    // the fake L1 client advances one block on each updateNonceAndReferenceBlockToLastL1Block
    assertThat(stateReadBlocks).containsExactly(BlockParameter.BlockNumber(1UL), BlockParameter.BlockNumber(2UL))
    assertThat(dataRollingHashReadBlocks)
      .containsExactly(BlockParameter.BlockNumber(1UL), BlockParameter.BlockNumber(2UL))
  }

  @Test
  fun `does not finalize an aggregation whose end block is more recent than the submission delay`() {
    saveAggregations(aggregation2)
    l1Contract.storeDataRollingHash(aggregation2.publicInputs.endDataRollingHash)

    // the cut-off time is trimmed to the minute, so aggregation2, ending at 00:00:20, is still too recent at 00:00:59
    coordinator(now = genesisTimestamp.plus(59.seconds)).action().get()
    assertThat(finalizations()).isEmpty()

    coordinator(now = genesisTimestamp.plus(1.minutes)).action().get()
    assertThat(finalizations().map { it.endBlockNumber }).containsExactly(20UL)
  }

  @Test
  fun `does not finalize when no aggregation is proven after the last finalized block`() {
    saveAggregations(aggregation3)

    coordinator().action().get()

    assertThat(finalizations()).isEmpty()
  }

  @Test
  fun `encodes the messaging block offsets as uint16 big-endian`() {
    assertThat(AggregationFinalizationCoordinatorV2.encodeL2MessagingBlocksOffsets(listOf(1UL, 256UL, 65535UL)))
      .containsExactly(0x00, 0x01, 0x01, 0x00, 0xFF, 0xFF)
    assertThat(AggregationFinalizationCoordinatorV2.encodeL2MessagingBlocksOffsets(emptyList())).isEmpty()
    assertThatThrownBy { AggregationFinalizationCoordinatorV2.encodeL2MessagingBlocksOffsets(listOf(65536UL)) }
      .hasMessageContaining("l2MessagingBlocksOffsets[0]=65536 exceeds uint16")
  }
}
