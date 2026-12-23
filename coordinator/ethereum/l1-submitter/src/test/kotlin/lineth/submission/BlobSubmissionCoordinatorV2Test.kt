package lineth.submission

import io.vertx.core.Vertx
import linea.clients.createRollupAggregationProofResponseV1
import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.contract.l1.FakeLinethSmartContractClient
import linea.domain.AggregationV2
import linea.domain.BlobData
import linea.domain.RiscvRollupRecord
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import lineth.persistence.FakeAggregationsRepositoryV2
import lineth.persistence.FakeRiscvRollupsDao
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import kotlin.random.Random
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class BlobSubmissionCoordinatorV2Test {
  private val genesisTimestamp = Instant.parse("2026-01-01T00:00:00Z")
  private val hashes = List(8) { Random.nextBytes(32) }
  private val blobs = List(7) { createBlobData(parentDataRollingHash = hashes[it], dataRollingHash = hashes[it + 1]) }

  // rollup1 = [b0, b1, b2]; rollup2 = [b2 (shared), b3, b4]; rollup3 = [b5, b6]
  private val rollup1 = record(1UL, 10UL, blobs.subList(0, 3), parentCarryOver = 0u)
  private val rollup2 = record(11UL, 20UL, blobs.subList(2, 5), parentCarryOver = 100u)
  private val rollup3 = record(21UL, 30UL, blobs.subList(5, 7), parentCarryOver = 0u)

  private lateinit var l1Contract: FakeLinethRollupSmartContractClientReadOnly
  private lateinit var riscvRollupsDao: FakeRiscvRollupsDao
  private lateinit var aggregationsRepository: FakeAggregationsRepositoryV2
  private lateinit var blobSubmitter: FakeBlobSubmitterV2
  private lateinit var vertx: Vertx

  private fun record(
    startBlockNumber: ULong,
    endBlockNumber: ULong,
    blobsData: List<BlobData>,
    parentCarryOver: UInt,
  ): RiscvRollupRecord =
    createRiscvRollupRecord(
      startBlockNumber = startBlockNumber,
      endBlockNumber = endBlockNumber,
      startBlockTimestamp = genesisTimestamp.plus(startBlockNumber.toLong().seconds),
      endBlockTimestamp = genesisTimestamp.plus(endBlockNumber.toLong().seconds),
      parentDataRollingHash = if (parentCarryOver > 0u) {
        blobsData.first().dataRollingHash
      } else {
        blobsData.first().parentDataRollingHash
      },
      dataRollingHash = blobsData.last().dataRollingHash,
      parentSharedBlobCarryOverTailBytes = parentCarryOver,
      parentBlobDataRollingHash = if (parentCarryOver > 0u) blobsData.first().parentDataRollingHash else null,
      blobsData = blobsData,
    )

  @BeforeEach
  fun beforeEach() {
    l1Contract = FakeLinethRollupSmartContractClientReadOnly()
    riscvRollupsDao = FakeRiscvRollupsDao()
    listOf(rollup1, rollup2, rollup3).forEach { riscvRollupsDao.saveRollupWithBlobs(it).get() }
    aggregationsRepository = FakeAggregationsRepositoryV2()
    blobSubmitter = FakeBlobSubmitterV2(contract = l1Contract, targetBlobsPerTransaction = 2u)
    vertx = Vertx.vertx(vertxTestOptions)
  }

  @AfterEach
  fun afterEach() {
    vertx.close().toCompletionStage().toCompletableFuture().get()
  }

  private fun saveAggregations(vararg blockIntervals: ULongRange) {
    blockIntervals.forEach { blocks ->
      aggregationsRepository.saveNewAggregation(
        AggregationV2(
          startBlockNumber = blocks.first,
          endBlockNumber = blocks.last,
          startBlockTimestamp = genesisTimestamp.plus(blocks.first.toLong().seconds),
          batchCount = 1UL,
          aggregationProof = createRollupAggregationProofResponseV1(
            startBlockNumber = blocks.first,
            endBlockNumber = blocks.last,
            startBlockTime = genesisTimestamp.plus(blocks.first.toLong().seconds),
            endBlockTimestamp = genesisTimestamp.plus(blocks.last.toLong().seconds),
          ),
        ),
      ).get()
    }
  }

  private fun coordinator(maxBlobsToSubmitPerTick: UInt = 100u) = BlobSubmissionCoordinatorV2(
    config = BlobSubmissionCoordinatorV2.Config(
      pollingInterval = 100.milliseconds,
      proofSubmissionDelay = 0.seconds,
      maxBlobsToSubmitPerTick = maxBlobsToSubmitPerTick,
      targetBlobsToSubmitPerTx = 2u,
    ),
    riscvRollupsDao = riscvRollupsDao,
    aggregationsRepository = aggregationsRepository,
    linethSmartContractClient = FakeLinethSmartContractClient(l1Contract),
    blobSubmitter = blobSubmitter,
    vertx = vertx,
    clock = FakeFixedClock(genesisTimestamp.plus(1.hours)),
    alreadySubmittedBlobsFilter = L1DataRollingHashBasedAlreadySubmittedBlobsFilter(l1Contract),
  )

  private fun submittedBlobs(): List<BlobToSubmit> = blobSubmitter.submissions.single()

  @Test
  fun `submits the blobs of the rollups with aggregation in stream order, listing the shared blob once`() {
    saveAggregations(1UL..20UL, 21UL..30UL)

    coordinator().action().get()

    val submitted = submittedBlobs()
    assertThat(submitted.map { it.blobData }).containsExactlyElementsOf(blobs)
    assertThat(submitted.map { it.startBlockNumber }).containsExactly(1UL, 1UL, 1UL, 11UL, 11UL, 21UL, 21UL)
    assertThat(submitted.map { it.endsRollup }).containsExactly(false, false, true, false, true, false, true)
    assertThat(submitted.map { it.endsAggregation })
      .containsExactly(false, false, false, false, true, false, true)
    assertThat(blobSubmitter.ethCalls).containsExactly(submitted)
  }

  @Test
  fun `submits the rollups after the last finalized block`() {
    saveAggregations(11UL..20UL, 21UL..30UL)
    l1Contract.setFinalizedBlock(10UL)

    coordinator().action().get()

    // b2 is shared with the finalized rollup1, so it is already on L1
    assertThat(submittedBlobs().map { it.blobData }).containsExactlyElementsOf(blobs.subList(3, 7))
  }

  @Test
  fun `only submits the leading rollups covered by an aggregation`() {
    saveAggregations(1UL..20UL)

    coordinator().action().get()

    assertThat(submittedBlobs().map { it.blobData }).containsExactlyElementsOf(blobs.subList(0, 5))
  }

  @Test
  fun `does not submit when the first rollup has no aggregation`() {
    saveAggregations(11UL..20UL, 21UL..30UL)

    coordinator().action().get()

    assertThat(blobSubmitter.ethCalls).isEmpty()
    assertThat(blobSubmitter.submissions).isEmpty()
  }

  @Test
  fun `drops the blobs already submitted`() {
    saveAggregations(1UL..20UL, 21UL..30UL)
    // b0..b3 are on L1: a transaction ended at b3
    l1Contract.storeDataRollingHash(blobs[3].dataRollingHash)

    coordinator().action().get()

    val submitted = submittedBlobs()
    assertThat(submitted.map { it.blobData }).containsExactlyElementsOf(blobs.subList(4, 7))
    assertThat(submitted.first().startBlockNumber).isEqualTo(11UL)
  }

  @Test
  fun `does not submit when all blobs are already on L1`() {
    saveAggregations(1UL..20UL, 21UL..30UL)
    l1Contract.storeDataRollingHash(blobs[6].dataRollingHash)

    coordinator().action().get()

    assertThat(blobSubmitter.submissions).isEmpty()
  }

  @Test
  fun `caps the blobs per tick, cutting a rollup, and submits the rest on the next tick`() {
    saveAggregations(1UL..20UL, 21UL..30UL)
    val coordinator = coordinator(maxBlobsToSubmitPerTick = 4u)

    coordinator.action().get()
    coordinator.action().get()

    // rollup2's last blob b4 is left for the next tick
    assertThat(blobSubmitter.submissions.map { blobs -> blobs.map { it.blobData } })
      .containsExactly(blobs.subList(0, 4), blobs.subList(4, 7))
  }

  @Test
  fun `does not submit when eth_call fails`() {
    saveAggregations(1UL..20UL, 21UL..30UL)
    blobSubmitter.ethCallError = RuntimeException("eth_call failed")

    coordinator().action().get()

    assertThat(blobSubmitter.ethCalls).hasSize(1)
    assertThat(blobSubmitter.submissions).isEmpty()
  }
}
