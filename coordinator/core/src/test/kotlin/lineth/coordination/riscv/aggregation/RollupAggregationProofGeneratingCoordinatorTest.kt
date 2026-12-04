package lineth.coordination.riscv.aggregation

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import linea.clients.FakeRollupAggregationProverClient
import linea.clients.RollupAggregationProofRequestV1
import linea.clients.RollupAggregationProverClientV1
import linea.clients.dummyRollupAggregationProofResponse
import linea.domain.AggregationV2
import linea.domain.BlockIntervalProofIndex
import linea.domain.RiscvRollupRecord
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import lineth.conflation.SafeBlockProvider
import lineth.conflation.calculators.CalculatorsFactory
import lineth.persistence.FakeAggregationsRepositoryV2
import lineth.persistence.FakeRiscvRollupsDao
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import net.consensys.linea.async.get
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.mockito.kotlin.mock
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.random.Random
import kotlin.time.Duration
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class RollupAggregationProofGeneratingCoordinatorTest {
  /** Fails the next [failures] proof request creations. */
  private class FlakyProverClient(
    val delegate: FakeRollupAggregationProverClient,
  ) : RollupAggregationProverClientV1 by delegate {
    var failures = 0

    override fun createProofRequest(
      proofRequest: RollupAggregationProofRequestV1,
    ): SafeFuture<BlockIntervalProofIndex> {
      if (failures > 0) {
        failures--
        return SafeFuture.failedFuture(RuntimeException("prover unavailable"))
      }
      return delegate.createProofRequest(proofRequest)
    }
  }

  private val baseTime = Instant.parse("2026-10-01T00:00:00Z")
  private val vertx = Vertx.vertx(vertxTestOptions)
  private val clock = FakeFixedClock(baseTime)
  private val rollupsDao = FakeRiscvRollupsDao()
  private val aggregationsRepository = FakeAggregationsRepositoryV2()
  private val proverClient = FlakyProverClient(FakeRollupAggregationProverClient(responseProvider = { null }))
  private val requests: List<RollupAggregationProofRequestV1> get() = proverClient.delegate.requests
  private val poller = RollupAggregationProofPoller(
    proverClient = proverClient,
    proofHandler = RollupAggregationProofPersistenceHandler(aggregationsRepository),
    vertx = vertx,
    config = RollupAggregationProofPoller.Config(pollingInterval = 1.seconds),
    metricsFacade = MicrometerMetricsFacade(SimpleMeterRegistry()),
  )

  @AfterEach
  fun tearDown() {
    vertx.close().get()
  }

  private fun timestampOf(blockNumber: ULong): Instant = baseTime + (blockNumber.toLong() * 2).seconds

  /** Persists a rollup of [start]..[end] covering 2 batches and one blob of [blobBytes] bytes. */
  private fun persistRollup(start: ULong, end: ULong, blobBytes: Int = 1_000): RiscvRollupRecord {
    val parentDataRollingHash = Random.nextBytes(32)
    val dataRollingHash = Random.nextBytes(32)
    return createRiscvRollupRecord(
      startBlockNumber = start,
      endBlockNumber = end,
      startBlockTimestamp = timestampOf(start),
      endBlockTimestamp = timestampOf(end),
      parentDataRollingHash = parentDataRollingHash,
      dataRollingHash = dataRollingHash,
      totalBatchesCount = 2u,
      blobsData = listOf(createBlobData(parentDataRollingHash, dataRollingHash, Random.nextBytes(blobBytes))),
    ).also { rollupsDao.saveRollupWithBlobs(it).get() }
  }

  /** Persists rollups of 10 blocks each, from block 1. */
  private fun persistRollups(count: Int, blobBytes: Int = 1_000): List<RiscvRollupRecord> =
    (0UL until count.toULong()).map { persistRollup(it * 10UL + 1UL, it * 10UL + 10UL, blobBytes) }

  private fun createCoordinator(
    resumePoint: RollupAggregationResumePoint = RollupAggregationResumePoint(0UL, timestampOf(0UL)),
    resumePointSupplier: () -> SafeFuture<RollupAggregationResumePoint> = { SafeFuture.completedFuture(resumePoint) },
    proofsLimit: UInt = 1024u,
    blocksLimit: UInt = 65_535u,
    dataLimit: ULong? = null,
    targetEndBlocks: Set<ULong> = emptySet(),
    hardForks: List<Instant> = emptyList(),
    deadline: Duration? = null,
    maxRollupsToFeedPerTick: Int = 100,
  ): RollupAggregationProofGeneratingCoordinator =
    RollupAggregationProofGeneratingCoordinator(
      proverClient = proverClient,
      rollupsDao = rollupsDao,
      resumePointSupplier = resumePointSupplier,
      calculatorsFactory = { known ->
        CalculatorsFactory.createForRiscvAggregation(
          lastAggregatedBlockNumber = known.lastAggregatedBlockNumber,
          lastAggregatedTimestamp = known.lastAggregatedBlockTimestamp,
          proofsLimit = proofsLimit,
          blocksLimit = blocksLimit,
          dataLimit = dataLimit,
          aggregationTargetEndBlockNumbers = targetEndBlocks,
          timestampBasedHardForks = hardForks,
          deadline = deadline,
          deadlineNoL2ActivityTimeout = Duration.ZERO,
          safeBlockProvider = mock<SafeBlockProvider>(),
          clock = clock,
          metricsFacade = MicrometerMetricsFacade(SimpleMeterRegistry()),
        )
      },
      proofPoller = poller,
      config = RollupAggregationProofGeneratingCoordinator.Config(
        pollingInterval = 1.seconds,
        maxRollupsToFeedPerTick = maxRollupsToFeedPerTick,
      ),
      vertx = vertx,
    )

  private val requestedRanges: List<ULongRange>
    get() = requests.map { it.startBlockNumber..it.endBlockNumber }

  @Test
  fun `ticks do not wait for a pending resume point, which is requested once`() {
    persistRollups(2)
    val resumePoint = SafeFuture<RollupAggregationResumePoint>()
    var supplierCalls = 0
    val coordinator = createCoordinator(proofsLimit = 2u, resumePointSupplier = {
      supplierCalls++
      resumePoint
    })

    coordinator.action().get()
    coordinator.action().get()
    assertThat(requests).isEmpty()

    resumePoint.complete(RollupAggregationResumePoint(0UL, timestampOf(0UL)))
    coordinator.action().get()

    assertThat(supplierCalls).isEqualTo(1)
    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `an aggregation request lists its rollups' proofs, and its proof is persisted with the aggregated batches`() {
    val (first, second) = persistRollups(2)
    val coordinator = createCoordinator(proofsLimit = 2u)

    coordinator.action().get()

    assertThat(requests.single().rollupProofs).containsExactly(
      BlockIntervalProofIndex(1UL, 10UL, first.startBlockTimestamp, first.proofHash),
      BlockIntervalProofIndex(11UL, 20UL, second.startBlockTimestamp, second.proofHash),
    )
    proverClient.delegate.responseProvider = ::dummyRollupAggregationProofResponse
    poller.action().get()
    val aggregation = aggregationsRepository.aggregations.values.single()
    assertThat(aggregation).isEqualTo(
      AggregationV2(
        startBlockNumber = 1UL,
        endBlockNumber = 20UL,
        startBlockTimestamp = first.startBlockTimestamp,
        batchCount = 4UL,
        aggregationProof = aggregation.aggregationProof,
      ),
    )
  }

  @Test
  fun `only rollups that follow the last fed one without a gap are fed`() {
    persistRollup(1UL, 10UL)
    persistRollup(11UL, 20UL)
    persistRollup(31UL, 40UL)
    val coordinator = createCoordinator(proofsLimit = 2u)

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)

    persistRollup(21UL, 30UL)
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `at most the configured number of rollups is fed per tick`() {
    persistRollups(4)
    val coordinator = createCoordinator(proofsLimit = 4u, maxRollupsToFeedPerTick = 3)

    coordinator.action().get()
    assertThat(requests).isEmpty()

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..40UL)
  }

  @Test
  fun `aggregations are cut by the blocks limit`() {
    persistRollups(5)

    createCoordinator(blocksLimit = 25u).action().get()

    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `aggregations are cut by the data limit`() {
    persistRollups(5, blobBytes = 1_000)

    createCoordinator(dataLimit = 2_500UL).action().get()

    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `aggregations end at the target end blocks`() {
    persistRollups(5)

    createCoordinator(targetEndBlocks = setOf(10UL, 40UL)).action().get()

    assertThat(requestedRanges).containsExactly(1UL..10UL, 11UL..40UL)
  }

  @Test
  fun `aggregations end before a hard fork, but not at one already behind the resume point`() {
    persistRollups(4)

    createCoordinator(hardForks = listOf(timestampOf(0UL), timestampOf(25UL))).action().get()

    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `the deadline ends the open aggregation`() {
    persistRollups(2)
    val coordinator = createCoordinator(deadline = 10.minutes)

    clock.setTimeTo(timestampOf(1UL) + 5.minutes)
    coordinator.action().get()
    assertThat(requests).isEmpty()

    clock.setTimeTo(timestampOf(1UL) + 11.minutes)
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `an aggregation whose proof already exists is not requested again`() {
    persistRollups(2)
    proverClient.delegate.responseProvider = ::dummyRollupAggregationProofResponse
    val coordinator = createCoordinator(proofsLimit = 2u)

    coordinator.action().get()
    assertThat(requests).isEmpty()

    poller.action().get()
    assertThat(aggregationsRepository.aggregations.values.map { it.startBlockNumber..it.endBlockNumber })
      .containsExactly(1UL..20UL)
  }

  @Test
  fun `a failed request is retried on the next tick, before the aggregations after it`() {
    persistRollups(4)
    proverClient.failures = 1
    val coordinator = createCoordinator(proofsLimit = 2u)

    assertThatThrownBy { coordinator.action().get() }.hasMessageContaining("prover unavailable")
    assertThat(requests).isEmpty()

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `a calculator error stops the stage`() {
    persistRollup(1UL, 10UL)
    persistRollup(11UL, 50UL)
    val coordinator = createCoordinator(blocksLimit = 20u)

    assertThatThrownBy { coordinator.action().get() }
      .hasMessageContaining("unit spans more blocks than the aggregation blocks limit")

    persistRollup(51UL, 60UL)
    coordinator.action().get()
    assertThat(requests).isEmpty()
  }

  @Test
  fun `a restart after a persisted aggregation rebuilds the next request identically`() {
    persistRollups(4)
    val uninterrupted = createCoordinator(proofsLimit = 2u)
    uninterrupted.action().get()
    val expectedSecondRequest = requests[1]
    proverClient.delegate.requests.clear()

    val restarted = createCoordinator(
      resumePoint = RollupAggregationResumePoint(20UL, timestampOf(20UL)),
      proofsLimit = 2u,
    )
    restarted.action().get()

    assertThat(requests.single()).isEqualTo(expectedSecondRequest)
  }
}
