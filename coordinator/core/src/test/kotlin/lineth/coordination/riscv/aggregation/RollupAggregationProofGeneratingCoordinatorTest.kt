package lineth.coordination.riscv.aggregation

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import linea.clients.FakeRollupAggregationProverClient
import linea.clients.RollupAggregationProofRequestV1
import linea.clients.RollupAggregationProverClientV1
import linea.clients.dummyRollupAggregationProofResponse
import linea.domain.AggregationInterval
import linea.domain.AggregationV2
import linea.domain.BlockHeaderSummary
import linea.domain.BlockIntervalProofIndex
import linea.domain.RiscvRollupRecord
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import linea.kotlin.ByteArrayExt
import lineth.conflation.SafeBlockProvider
import lineth.conflation.calculators.CalculatorsFactory
import lineth.conflation.calculators.RiscvAggregationCalculators
import lineth.metrics.ConflationMetrics
import lineth.persistence.FakeAggregationsRepositoryV2
import lineth.persistence.FakeRiscvRollupsDao
import lineth.persistence.RiscvRollupsDao
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import net.consensys.linea.async.get
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.awaitility.Awaitility.await
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.Test
import org.mockito.kotlin.any
import org.mockito.kotlin.eq
import org.mockito.kotlin.mock
import org.mockito.kotlin.spy
import org.mockito.kotlin.times
import org.mockito.kotlin.verify
import org.mockito.kotlin.whenever
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.random.Random
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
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

  /** Fails the next [loadFailures] loads of consecutive rollups. */
  private class FlakyRollupsDao(
    val delegate: FakeRiscvRollupsDao,
  ) : RiscvRollupsDao by delegate {
    var loadFailures = 0

    override fun getConsecutiveRollupsFromBlockNumber(
      startingBlockNumberInclusive: ULong,
      endBlockCreatedBefore: Instant,
    ): SafeFuture<List<RiscvRollupRecord>> {
      if (loadFailures > 0) {
        loadFailures--
        return SafeFuture.failedFuture(RuntimeException("database unavailable"))
      }
      return delegate.getConsecutiveRollupsFromBlockNumber(startingBlockNumberInclusive, endBlockCreatedBefore)
    }
  }

  private val baseTime = Instant.parse("2026-10-01T00:00:00Z")
  private val vertx = Vertx.vertx(vertxTestOptions)
  private val clock = FakeFixedClock(baseTime)
  private val rollupsDao = FlakyRollupsDao(FakeRiscvRollupsDao())
  private val aggregationsRepository = FakeAggregationsRepositoryV2()
  private val proverClient = FlakyProverClient(FakeRollupAggregationProverClient(responseProvider = { null }))
  private val requests: List<RollupAggregationProofRequestV1> get() = proverClient.delegate.requests
  private val poller = RollupAggregationProofPoller(
    proverClient = proverClient,
    proofHandler = RollupAggregationProofPersistenceHandler(aggregationsRepository),
    vertx = vertx,
    config = RollupAggregationProofPoller.Config(pollingInterval = 1.seconds),
    conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(SimpleMeterRegistry())),
  )

  @AfterEach
  fun tearDown() {
    vertx.close().get()
  }

  private fun timestampOf(blockNumber: ULong): Instant = baseTime + (blockNumber.toLong() * 2).seconds

  /** Persists a rollup of [start]..[end] covering 2 batches and one blob. */
  private fun persistRollup(start: ULong, end: ULong): RiscvRollupRecord {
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
      blobsData = listOf(createBlobData(parentDataRollingHash, dataRollingHash)),
    ).also { rollupsDao.saveRollupWithBlobs(it).get() }
  }

  /** Persists rollups of 10 blocks each, from block 1. */
  private fun persistRollups(count: Int): List<RiscvRollupRecord> =
    (0UL until count.toULong()).map { persistRollup(it * 10UL + 1UL, it * 10UL + 10UL) }

  private fun createCoordinator(
    resumePoint: RollupAggregationResumePoint = RollupAggregationResumePoint(0UL, timestampOf(0UL)),
    resumePointSupplier: () -> SafeFuture<RollupAggregationResumePoint> = { SafeFuture.completedFuture(resumePoint) },
    rollupsLimit: UInt = 1024u,
    blocksLimit: UInt = 65_535u,
    targetEndBlocks: Set<ULong> = emptySet(),
    hardForks: List<Instant> = emptyList(),
    deadline: Duration? = null,
    deadlineNoL2ActivityTimeout: Duration = Duration.ZERO,
    safeBlockProvider: SafeBlockProvider = mock<SafeBlockProvider>(),
    calculatorsFactory: ((RollupAggregationResumePoint) -> RiscvAggregationCalculators)? = null,
    adjustCalculators: (RiscvAggregationCalculators) -> Unit = {},
    pollingInterval: Duration = 1.seconds,
    log: Logger = LogManager.getLogger(RollupAggregationProofGeneratingCoordinator::class.java),
  ): RollupAggregationProofGeneratingCoordinator =
    RollupAggregationProofGeneratingCoordinator(
      proverClient = proverClient,
      rollupsDao = rollupsDao,
      resumePointSupplier = resumePointSupplier,
      calculatorsFactory = calculatorsFactory ?: { known ->
        CalculatorsFactory.createForRiscvAggregation(
          lastAggregatedBlockNumber = known.lastAggregatedBlockNumber,
          lastAggregatedTimestamp = known.lastAggregatedBlockTimestamp,
          rollupsLimit = rollupsLimit,
          blocksLimit = blocksLimit,
          aggregationTargetEndBlockNumbers = targetEndBlocks,
          timestampBasedHardForks = hardForks,
          deadline = deadline,
          deadlineNoL2ActivityTimeout = deadlineNoL2ActivityTimeout,
          safeBlockProvider = safeBlockProvider,
          clock = clock,
          conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(SimpleMeterRegistry())),
        ).also(adjustCalculators)
      },
      proofPoller = poller,
      config = RollupAggregationProofGeneratingCoordinator.Config(pollingInterval = pollingInterval),
      vertx = vertx,
      log = log,
    )

  private val requestedRanges: List<ULongRange>
    get() = requests.map { it.startBlockNumber..it.endBlockNumber }

  @Test
  fun `ticks do not wait for a pending resume point, which is requested once`() {
    persistRollups(2)
    val resumePoint = SafeFuture<RollupAggregationResumePoint>()
    var supplierCalls = 0
    val coordinator = createCoordinator(rollupsLimit = 2u, resumePointSupplier = {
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
    val coordinator = createCoordinator(rollupsLimit = 2u)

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
    val coordinator = createCoordinator(rollupsLimit = 2u)

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)

    persistRollup(21UL, 30UL)
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `aggregations are cut by the blocks limit`() {
    persistRollups(5)

    createCoordinator(blocksLimit = 25u).action().get()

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
  fun `with the no-L2-activity wait, a failed safe block read delays the deadline cut to a later tick`() {
    persistRollups(2)
    val safeBlockProvider = mock<SafeBlockProvider>()
    whenever(safeBlockProvider.getLatestSafeBlockHeader())
      .thenReturn(SafeFuture.failedFuture(RuntimeException("safe block unavailable")))
      .thenReturn(
        SafeFuture.completedFuture(
          BlockHeaderSummary(number = 20UL, hash = ByteArrayExt.random32(), timestamp = timestampOf(20UL)),
        ),
      )
    val coordinator = createCoordinator(
      deadline = 10.minutes,
      deadlineNoL2ActivityTimeout = 1.minutes,
      safeBlockProvider = safeBlockProvider,
    )
    clock.setTimeTo(timestampOf(1UL) + 11.minutes)

    coordinator.action().get()
    assertThat(requests).isEmpty()

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `a calculator error while the deadline cuts an aggregation stops the stage`() {
    persistRollups(2)
    lateinit var coordinator: RollupAggregationProofGeneratingCoordinator
    coordinator = createCoordinator(
      rollupsLimit = 3u,
      deadline = 10.minutes,
      // The deadline cuts an aggregation that does not end at a fed rollup.
      adjustCalculators = { calculators ->
        calculators.deadlineTrigger!!.onAggregationTrigger { coordinator.onAggregation(AggregationInterval(1UL, 15UL)) }
      },
    )
    clock.setTimeTo(timestampOf(1UL) + 11.minutes)

    coordinator.action().get()

    persistRollup(21UL, 30UL)
    coordinator.action().get()
    assertThat(requests).isEmpty()
  }

  @Test
  fun `an aggregation that does not match the fed rollups removes none of them`() {
    persistRollups(2)
    val coordinator = createCoordinator()
    coordinator.action().get()

    assertThatThrownBy { coordinator.onAggregation(AggregationInterval(1UL, 15UL)) }
      .hasMessageContaining("does not match the fed rollups")

    coordinator.onAggregation(AggregationInterval(1UL, 20UL))
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `a failed resume point is requested again on the next tick`() {
    persistRollups(2)
    var supplierCalls = 0
    val coordinator = createCoordinator(rollupsLimit = 2u, resumePointSupplier = {
      supplierCalls++
      if (supplierCalls == 1) {
        SafeFuture.failedFuture(RuntimeException("resume point unavailable"))
      } else {
        SafeFuture.completedFuture(RollupAggregationResumePoint(0UL, timestampOf(0UL)))
      }
    })

    coordinator.action().get()
    assertThat(requests).isEmpty()

    coordinator.action().get()
    assertThat(supplierCalls).isEqualTo(2)
    assertThat(requestedRanges).containsExactly(1UL..20UL)
  }

  @Test
  fun `failing to build the calculators stops the stage`() {
    persistRollups(2)
    var supplierCalls = 0
    val coordinator = createCoordinator(
      resumePointSupplier = {
        supplierCalls++
        SafeFuture.completedFuture(RollupAggregationResumePoint(0UL, timestampOf(0UL)))
      },
      calculatorsFactory = { throw IllegalArgumentException("invalid aggregation limit") },
    )

    coordinator.action().get()

    coordinator.action().get()
    assertThat(supplierCalls).isEqualTo(1)
    assertThat(requests).isEmpty()
  }

  @Test
  fun `a failed rollups load still submits the aggregations already cut, and loads again on the next tick`() {
    persistRollups(2)
    proverClient.failures = 1
    val coordinator = createCoordinator(rollupsLimit = 2u)
    coordinator.action().get()
    assertThat(requests).isEmpty()

    rollupsDao.loadFailures = 1
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL)

    persistRollup(21UL, 30UL)
    persistRollup(31UL, 40UL)
    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `an aggregation whose proof already exists is not requested again`() {
    persistRollups(2)
    proverClient.delegate.responseProvider = ::dummyRollupAggregationProofResponse
    val coordinator = createCoordinator(rollupsLimit = 2u)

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
    val coordinator = createCoordinator(rollupsLimit = 2u)

    coordinator.action().get()
    assertThat(requests).isEmpty()

    coordinator.action().get()
    assertThat(requestedRanges).containsExactly(1UL..20UL, 21UL..40UL)
  }

  @Test
  fun `a calculator error stops the stage`() {
    persistRollup(1UL, 10UL)
    persistRollup(11UL, 50UL) // 40 blocks, over the aggregation blocks limit of 20: fails the calculator
    val coordinator = createCoordinator(blocksLimit = 20u)

    coordinator.action().get()

    persistRollup(51UL, 60UL)
    coordinator.action().get()
    assertThat(requests).isEmpty()
  }

  @Test
  fun `a calculator error stops the timer and is logged once`() {
    persistRollup(1UL, 10UL)
    persistRollup(11UL, 50UL) // 40 blocks, over the aggregation blocks limit of 20: fails the calculator
    val log = spy(LogManager.getLogger(RollupAggregationProofGeneratingCoordinator::class.java))
    var calculatorsBuilt = 0
    val coordinator = createCoordinator(
      blocksLimit = 20u,
      pollingInterval = 10.milliseconds,
      log = log,
      adjustCalculators = { calculatorsBuilt++ },
    )

    coordinator.start().get()
    await().untilAsserted {
      verify(
        log,
      ).error(
        eq("aggregation calculator failed, stopping the rollup aggregation stage: errorMessage={}"),
        any(),
        any<Throwable>(),
      )
    }

    // The timer is gone: stopping the stage finds nothing running.
    coordinator.stop().get()
    verify(log).info("Service is not running to stop it!")
    verify(log, times(1))
      .error(
        eq("aggregation calculator failed, stopping the rollup aggregation stage: errorMessage={}"),
        any(),
        any<Throwable>(),
      )
    assertThat(calculatorsBuilt).isEqualTo(1)
    assertThat(requests).isEmpty()
  }

  @Test
  fun `a restart after a persisted aggregation rebuilds the next request identically`() {
    persistRollups(4)
    val uninterrupted = createCoordinator(rollupsLimit = 2u)
    uninterrupted.action().get()
    val expectedSecondRequest = requests[1]
    proverClient.delegate.requests.clear()

    val restarted = createCoordinator(
      resumePoint = RollupAggregationResumePoint(20UL, timestampOf(20UL)),
      rollupsLimit = 2u,
    )
    restarted.action().get()

    assertThat(requests.single()).isEqualTo(expectedSecondRequest)
  }
}
