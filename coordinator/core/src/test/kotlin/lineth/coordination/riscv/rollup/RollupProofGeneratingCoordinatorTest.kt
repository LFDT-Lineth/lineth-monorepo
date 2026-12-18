package lineth.coordination.riscv.rollup

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import io.vertx.core.Vertx
import linea.clients.FakeRollupProverClient
import linea.clients.RollupProofRequestV1
import linea.clients.RollupProofResponseV1
import linea.clients.RollupProverClientV1
import linea.clients.dummyRollupProofResponse
import linea.da.RollupResumePoint
import linea.domain.Batch
import linea.domain.Block
import linea.domain.BlockIntervalProofIndex
import linea.domain.BlocksConflation
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import linea.kotlin.toInstantFromEpochSeconds
import lineth.conflation.calculators.BlobTriggerCalculator
import lineth.conflation.calculators.BlobTriggerCalculatorByHardForkTimestamp
import lineth.conflation.calculators.BlobTriggerCalculatorByTargetBlockNumbers
import lineth.conflation.calculators.DaTestConflations
import lineth.conflation.calculators.DaTestConflations.baseTime
import lineth.conflation.calculators.DaTestConflations.genesisDataRollingHash
import lineth.conflation.calculators.RollupTriggerCalculator
import lineth.conflation.calculators.RollupTriggerCalculatorByConflationCount
import lineth.coordination.riscv.da.FakeDaCompressorFactory
import lineth.coordination.riscv.da.FakeDaStream
import lineth.coordination.riscv.da.FakeDaStreamFactory
import lineth.da.DaCodecVersion
import lineth.da.DaConstants
import lineth.da.DaStreamPosition
import lineth.metrics.ConflationMetrics
import lineth.persistence.FakeBatchesRepository
import lineth.vertx.vertxTestOptions
import net.consensys.FakeFixedClock
import net.consensys.linea.async.get
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import net.consensys.linea.traces.TracesCountersV5
import org.apache.logging.log4j.LogManager
import org.apache.logging.log4j.Logger
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.AfterEach
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.Mockito
import org.mockito.kotlin.mock
import org.mockito.kotlin.verify
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.TimeUnit
import kotlin.time.Duration
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class RollupProofGeneratingCoordinatorTest {
  /** Fails the next [failures] proof request creations. */
  private class FlakyRollupProverClient(
    val delegate: FakeRollupProverClient,
  ) : RollupProverClientV1 by delegate {
    var failures = 0

    override fun createProofRequest(proofRequest: RollupProofRequestV1): SafeFuture<BlockIntervalProofIndex> {
      if (failures > 0) {
        failures--
        return SafeFuture.failedFuture(RuntimeException("prover unavailable"))
      }
      return delegate.createProofRequest(proofRequest)
    }
  }

  private val l2Blocks = mutableMapOf<ULong, Block>()

  // blob1 = [A, start of B], blob2 = [end of B, C, start of D], blob3 = [middle of D], blob4 = [end of D, E].
  // blob3 starts and ends inside D, so it has no cut.
  private val a = conflation(1UL, 50_000)
  private val b = conflation(2UL, 100_000)
  private val c = conflation(3UL, 40_000)
  private val d = conflation(4UL, 70_094 + DaConstants.BLOB_PAYLOAD_CAPACITY + 9_906)
  private val e = conflation(5UL, 30_000)

  private val batchesRepository = FakeBatchesRepository()
  private val proverClient = FlakyRollupProverClient(FakeRollupProverClient(responseProvider = { null }))
  private val requests: List<RollupProofRequestV1> get() = proverClient.delegate.requests
  private val handledProofs = CopyOnWriteArrayList<Pair<RollupProofResponseV1, RollupProofPoller.ProofContext>>()
  private val fetchedRanges = CopyOnWriteArrayList<ULongRange>()
  private val clock = FakeFixedClock(baseTime)

  private lateinit var vertx: Vertx
  private lateinit var rollupProofPoller: RollupProofPoller
  private val meterRegistry = SimpleMeterRegistry()
  private val conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(meterRegistry, "test"))

  @BeforeEach
  fun setUp() {
    vertx = Vertx.vertx(vertxTestOptions)
    rollupProofPoller = RollupProofPoller(
      rollupProverClient = proverClient,
      rollupProofHandler = { proof, context ->
        handledProofs.add(proof to context)
        SafeFuture.completedFuture(Unit)
      },
      vertx = vertx,
      config = RollupProofPoller.Config(pollingInterval = 1.seconds),
      conflationMetrics = ConflationMetrics(mock(defaultAnswer = Mockito.RETURNS_DEEP_STUBS)),
    )
  }

  @AfterEach
  fun tearDown() {
    vertx.close().get()
  }

  private fun conflation(number: ULong, segmentSize: Int): BlocksConflation =
    DaTestConflations.conflation(number, segmentSize).also { conflation ->
      conflation.blocks.forEach { l2Blocks[it.number] = it }
    }

  private fun merged(first: BlocksConflation, second: BlocksConflation): BlocksConflation =
    BlocksConflation(
      first.blocks + second.blocks,
      ConflationCalculationResult(
        first.startBlockNumber,
        second.endBlockNumber,
        ConflationTrigger.BLOCKS_LIMIT,
        TracesCountersV5.EMPTY_TRACES_COUNT,
      ),
    )

  private fun proofHash(conflation: BlocksConflation) = ByteArray(32) { conflation.startBlockNumber.toByte() }

  private fun prove(vararg conflations: BlocksConflation) {
    conflations.forEach {
      batchesRepository.saveNewBatch(Batch(it.startBlockNumber, it.endBlockNumber, proofHash(it))).get()
    }
  }

  private fun createCoordinator(
    resumePoint: RollupResumePoint = RollupResumePoint(0UL, DaStreamPosition.fresh(genesisDataRollingHash)),
    rollupTriggers: List<RollupTriggerCalculator> = listOf(RollupTriggerCalculatorByConflationCount(3)),
    blobTriggers: List<BlobTriggerCalculator> = emptyList(),
    hardForks: List<Instant> = emptyList(),
    rollupDeadline: Duration? = null,
    resumePointSupplier: () -> SafeFuture<RollupResumePoint> = { SafeFuture.completedFuture(resumePoint) },
    log: Logger = LogManager.getLogger(RollupProofGeneratingCoordinator::class.java),
  ): RollupProofGeneratingCoordinator =
    RollupProofGeneratingCoordinator(
      rollupProverClient = proverClient,
      batchesRepository = batchesRepository,
      resumePointSupplier = resumePointSupplier,
      rollupProofPoller = rollupProofPoller,
      l2BlocksFetcher = { start, end ->
        fetchedRanges += start..end
        SafeFuture.completedFuture((start..end).map { l2Blocks.getValue(it) })
      },
      daCompressorFactory = FakeDaCompressorFactory(),
      daStreamFactory = FakeDaStreamFactory(),
      blobTriggers = blobTriggers + listOfNotNull(
        hardForks.takeIf { it.isNotEmpty() }?.let(::BlobTriggerCalculatorByHardForkTimestamp),
      ),
      rollupTriggers = rollupTriggers,
      blockEncoder = DaTestConflations.encoder,
      config = RollupProofGeneratingCoordinator.Config(
        pollingInterval = 1.seconds,
        daCodecVersion = DaCodecVersion.FAKE,
        chainId = 1337UL,
        rollupDeadline = rollupDeadline,
      ),
      vertx = vertx,
      conflationMetrics = conflationMetrics,
      clock = clock,
      log = log,
    )

  /** Delivers the proofs of all tracked requests to the handler and returns their contexts, in request order. */
  private fun pollProofs(): List<RollupProofPoller.ProofContext> {
    proverClient.delegate.responseProvider = ::dummyRollupProofResponse
    rollupProofPoller.action().get()
    return handledProofs.map { it.second }.sortedBy { it.proofIndex.startBlockNumber }
  }

  @Test
  fun `conflations are fed only once their batch is persisted`() {
    val coordinator = createCoordinator()
    listOf(a, b, c, d).forEach { coordinator.handleConflatedBatch(it).get() }

    coordinator.action().get()
    assertThat(requests).isEmpty()

    // Rollup 1..3 ends inside blob2, which is sealed only once D is appended.
    prove(a, b, c)
    coordinator.action().get()
    assertThat(requests).isEmpty()

    prove(d)
    coordinator.action().get()
    assertThat(requests.single().startBlockNumber).isEqualTo(1UL)
    assertThat(requests.single().endBlockNumber).isEqualTo(3UL)
    assertThat(fetchedRanges).`as`("all blocks came from the cache").isEmpty()
  }

  @Test
  fun `requests carry packed blobs, and the next rollup starts inside the shared blob`() {
    val coordinator = createCoordinator(blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL))))
    listOf(a, b, c, d, e).forEach { coordinator.handleConflatedBatch(it).get() }
    prove(a, b, c, d, e)

    coordinator.action().get()

    val (request1, request2) = requests
    assertThat(request1.chunks).hasSize(2).allSatisfy { assertThat(it.blobBytes).hasSize(DaConstants.BLOB_BYTES) }
    // Each chunk carries the stream's KZG commitment and proof for its blob.
    assertThat(request1.chunks).allSatisfy {
      assertThat(it.kzgCommitment).isEqualTo(FakeDaStream.fakeKzgCommitment(it.blobBytes))
      assertThat(it.kzgProof).isEqualTo(FakeDaStream.fakeKzgProof(it.blobBytes))
    }
    assertThat(request1.parentDataRollingHash).isEqualTo(genesisDataRollingHash)
    assertThat(request1.parentSharedBlobCarryOverTailBytes).isEqualTo(0u)
    assertThat(request1.parentBlobDataRollingHash).isNull()
    assertThat(request1.l2Executions.map { it.hash }).containsExactly(proofHash(a), proofHash(b), proofHash(c))
    assertThat(request2.startBlockNumber).isEqualTo(4UL)
    assertThat(request2.chunks).hasSize(3)
    assertThat(request2.chunks.first()).isEqualTo(request1.chunks.last())
    assertThat(request2.parentSharedBlobCarryOverTailBytes).isEqualTo(70_094u)

    val (context1, context2) = pollProofs()
    assertThat(context1.finalSharedBlobCarryOverTailBytes).isEqualTo(70_094u)
    assertThat(context1.totalBatchesCount).isEqualTo(3)
    assertThat(request2.parentDataRollingHash).isEqualTo(context1.dataRollingHash)
    assertThat(request2.parentBlobDataRollingHash).isEqualTo(context1.blobsData.last().parentDataRollingHash)
    assertThat(context2.parentSharedBlobCarryOverTailBytes).isEqualTo(70_094u)
    assertThat(context2.finalSharedBlobCarryOverTailBytes).isEqualTo(0u)
  }

  @Test
  fun `ticks do not wait for a pending resume point, which is requested once`() {
    val resumePoint = SafeFuture<RollupResumePoint>()
    var supplierCalls = 0
    val coordinator = createCoordinator(
      blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(1UL))),
      resumePointSupplier = {
        supplierCalls++
        resumePoint
      },
    )
    prove(a)

    coordinator.action().get(1, TimeUnit.SECONDS)
    coordinator.action().get(1, TimeUnit.SECONDS)
    assertThat(supplierCalls).isEqualTo(1)
    assertThat(requests).isEmpty()

    resumePoint.complete(RollupResumePoint(0UL, DaStreamPosition.fresh(genesisDataRollingHash)))
    coordinator.action().get()
    assertThat(supplierCalls).isEqualTo(1)
    assertThat(requests).hasSize(1)
  }

  @Test
  fun `a failed resume point request is logged and retried on the next tick`() {
    var attempts = 0
    val log = mock<Logger>()
    val coordinator = createCoordinator(
      log = log,
      blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(1UL))),
      resumePointSupplier = {
        attempts++
        if (attempts == 1) {
          SafeFuture.failedFuture(IllegalStateException("L1 unavailable"))
        } else {
          SafeFuture.completedFuture(RollupResumePoint(0UL, DaStreamPosition.fresh(genesisDataRollingHash)))
        }
      },
    )
    prove(a)

    coordinator.action().get()
    verify(log).error("rollup stage not started, resume point failed, retrying: errorMessage={}", "L1 unavailable")
    assertThat(requests).isEmpty()
    coordinator.action().get()
    assertThat(attempts).isEqualTo(2)
    assertThat(requests).hasSize(1)
  }

  @Test
  fun `feeding uses the persisted batch boundaries, fetching blocks when the cache does not match`() {
    val coordinator = createCoordinator(blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(2UL))))
    coordinator.handleConflatedBatch(merged(a, b)).get()
    prove(a, b)

    coordinator.action().get()

    assertThat(fetchedRanges).containsExactly(1UL..1UL, 2UL..2UL)
    assertThat(requests.single().l2Executions.map { it.startBlockNumber..it.endBlockNumber })
      .containsExactly(1UL..1UL, 2UL..2UL)
  }

  @Test
  fun `a failed proof request is retried on the next tick and not lost`() {
    val coordinator = createCoordinator(blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(1UL))))
    prove(a)
    proverClient.failures = 1

    coordinator.action().get()
    assertThat(requests).isEmpty()
    assertThat(meterRegistry.get("test.rollup.queue.size").gauge().value()).isEqualTo(1.0)

    coordinator.action().get()
    coordinator.action().get()
    assertThat(requests.map { it.endBlockNumber }).containsExactly(1UL)
    assertThat(meterRegistry.get("test.rollup.queue.size").gauge().value()).isEqualTo(0.0)
  }

  @Test
  fun `each rollup cut and sealed blob is recorded in the metrics`() {
    val coordinator = createCoordinator(blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL))))
    val conflations = listOf(a, b, c, d, e)
    conflations.forEach { coordinator.handleConflatedBatch(it).get() }
    prove(a, b, c, d, e)
    assertThat(meterRegistry.get("test.rollup.highest.block.number").gauge().value()).isEqualTo(0.0)

    coordinator.action().get()

    val (request1, request2) = requests
    fun histogram(name: String) = meterRegistry.get("test.$name").summary()
    assertThat(meterRegistry.get("test.rollup.counter").counter().count()).isEqualTo(2.0)
    assertThat(histogram("rollup.batches.size").totalAmount()).isEqualTo(5.0)
    assertThat(histogram("rollup.blocks.size").totalAmount())
      .isEqualTo(conflations.sumOf { it.blocks.size }.toDouble())
    assertThat(histogram("rollup.gas").totalAmount())
      .isEqualTo(conflations.sumOf { conflation -> conflation.blocks.sumOf { it.gasUsed } }.toDouble())
    assertThat(histogram("rollup.uncompressed.data.size").totalAmount())
      .isEqualTo(conflations.sumOf { c -> c.blocks.sumOf { DaTestConflations.encoder.encode(it).size } }.toDouble())
    assertThat(histogram("rollup.compressed.data.size").totalAmount()).isGreaterThan(0.0)
    assertThat(meterRegistry.get("test.rollup.highest.block.number").gauge().value()).isEqualTo(5.0)
    assertThat(meterRegistry.get("test.rollup.queue.size").gauge().value()).isEqualTo(0.0)
    // The two rollups share one blob; only the last one, cut at the target block, is flushed.
    val blobs = request1.chunks.size + request2.chunks.size - 1
    assertThat(meterRegistry.get("test.blob.counter").counter().count()).isEqualTo(blobs.toDouble())
    assertThat(histogram("blob.compressed.data.size").count()).isEqualTo(blobs.toLong())
    assertThat(meterRegistry.get("test.blob.flushed").counter().count()).isEqualTo(1.0)
  }

  @Test
  fun `the rollup deadline flushes the open blob and ends the rollup`() {
    val coordinator = createCoordinator(rollupDeadline = 1.minutes)
    prove(a)

    clock.setTimeTo(baseTime)
    coordinator.action().get()
    assertThat(requests).isEmpty()

    clock.setTimeTo(baseTime + 2.minutes)
    coordinator.action().get()
    assertThat(requests.single().endBlockNumber).isEqualTo(1UL)
  }

  @Test
  fun `a restart from the persisted rollup reproduces the next request from persisted batches`() {
    val blobTriggers = { listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL))) }
    val uninterrupted = createCoordinator(blobTriggers = blobTriggers())
    prove(a, b, c, d, e)
    uninterrupted.action().get()
    val (_, expectedRequest2) = requests
    val context1 = pollProofs().first()
    proverClient.delegate.requests.clear()
    proverClient.delegate.responseProvider = { null }
    fetchedRanges.clear()

    val restarted = createCoordinator(resumePoint = resumePointAfter(context1), blobTriggers = blobTriggers())
    restarted.action().get()

    assertThat(fetchedRanges).containsExactly(4UL..4UL, 5UL..5UL)
    assertThat(requests.single()).isEqualTo(expectedRequest2)
  }

  @Test
  fun `a hard fork flushes the open blob before the fork's first block, which ends the rollup there`() {
    val fork = c.blocks.first().timestamp.toInstantFromEpochSeconds()
    val coordinator = createCoordinator(
      blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL))),
      hardForks = listOf(fork),
    )
    prove(a, b, c, d, e)

    coordinator.action().get()

    assertThat(requests.map { it.startBlockNumber..it.endBlockNumber }).containsExactly(1UL..2UL, 3UL..5UL)
    val (request1, request2) = requests
    assertThat(request2.parentSharedBlobCarryOverTailBytes).`as`("fresh blob after the fork").isEqualTo(0u)
    assertThat(request2.chunks.first()).isNotEqualTo(request1.chunks.last())
  }

  @Test
  fun `a restart after a hard fork does not cut at that fork again`() {
    // The fork falls before b, so rollup 1 is [a]; rollup 2 is [b, c, d] and ends inside the blob that e then fills.
    val hardForks = listOf(b.blocks.first().timestamp.toInstantFromEpochSeconds())
    val blobTriggers = { listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(5UL))) }
    val uninterrupted = createCoordinator(blobTriggers = blobTriggers(), hardForks = hardForks)
    prove(a, b, c, d, e)
    uninterrupted.action().get()
    assertThat(requests.map { it.startBlockNumber..it.endBlockNumber }).containsExactly(1UL..1UL, 2UL..4UL, 5UL..5UL)
    val expectedRequest3 = requests.last()
    val context2 = pollProofs()[1]
    assertThat(context2.finalSharedBlobCarryOverTailBytes).`as`("rollup 2 ends inside a shared blob").isNotEqualTo(0u)
    proverClient.delegate.requests.clear()
    proverClient.delegate.responseProvider = { null }

    val restarted = createCoordinator(
      resumePoint = resumePointAfter(context2),
      blobTriggers = blobTriggers(),
      hardForks = hardForks,
    )
    restarted.action().get()

    assertThat(requests.single()).isEqualTo(expectedRequest3)
  }

  @Test
  fun `a restart inside a short shared blob that the persisted batches fill exactly is ended by the rollup deadline`() {
    // A blob flushed after 2 holds [1 (10k), 2 (30k)]; one rollup per conflation, so rollup 1 ends inside it.
    val first = conflation(1UL, 10_000)
    val second = conflation(2UL, 30_000)
    val uninterrupted = createCoordinator(
      rollupTriggers = listOf(RollupTriggerCalculatorByConflationCount(1)),
      blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(2UL))),
    )
    prove(first, second)
    uninterrupted.action().get()
    val (_, expectedRequest2) = requests
    val context1 = pollProofs().first()
    proverClient.delegate.requests.clear()
    proverClient.delegate.responseProvider = { null }

    // After the restart, batch 2 reproduces the shared blob exactly, so appending it does not seal the blob, and no
    // further batch is persisted to seal it.
    val restarted = createCoordinator(
      resumePoint = resumePointAfter(context1),
      rollupTriggers = listOf(RollupTriggerCalculatorByConflationCount(1)),
      rollupDeadline = 1.minutes,
    )
    clock.setTimeTo(baseTime)
    restarted.action().get()
    assertThat(requests).isEmpty()

    clock.setTimeTo(baseTime + 2.minutes)
    restarted.action().get()
    assertThat(requests.single()).isEqualTo(expectedRequest2)
  }

  @Test
  fun `a rollup whose proof already exists is tracked without a new request`() {
    val coordinator = createCoordinator(blobTriggers = listOf(BlobTriggerCalculatorByTargetBlockNumbers(setOf(1UL))))
    prove(a)
    proverClient.delegate.responseProvider = ::dummyRollupProofResponse

    coordinator.action().get()
    rollupProofPoller.action().get()

    assertThat(requests).isEmpty()
    assertThat(handledProofs.map { it.second.proofIndex.endBlockNumber }).containsExactly(1UL)
  }

  @Test
  fun `a persisted batch that does not reproduce the shared blob stops the rollup stage`() {
    val uninterrupted = createCoordinator()
    prove(a, b, c, d)
    uninterrupted.action().get()
    val context1 = pollProofs().first()

    // After the restart, blocks 4..5 are persisted as one batch: its segment differs from D's.
    batchesRepository.deleteBatchesAfterBlockNumber(4L).get()
    prove(merged(d, e))
    val restarted = createCoordinator(resumePoint = resumePointAfter(context1))
    val f = conflation(6UL, 10_000)
    restarted.handleConflatedBatch(f).get()

    restarted.action().get()
    assertThat(restarted.cachedConflationsCount).`as`("the stopped stage drops its cache").isZero()

    restarted.handleConflatedBatch(conflation(7UL, 10_000)).get()
    assertThat(restarted.cachedConflationsCount).`as`("the stopped stage caches nothing more").isZero()
    fetchedRanges.clear()
    restarted.action().get()
    assertThat(fetchedRanges).`as`("the stopped stage reads nothing more").isEmpty()
  }

  /** The resume point the persisted row of [context] gives, as the rollup resume point providers build it. */
  private fun resumePointAfter(context: RollupProofPoller.ProofContext): RollupResumePoint {
    val tail = context.finalSharedBlobCarryOverTailBytes
    val lastBlob = context.blobsData.last()
    return RollupResumePoint(
      context.proofIndex.endBlockNumber,
      if (tail == 0u) {
        DaStreamPosition.fresh(context.dataRollingHash)
      } else {
        DaStreamPosition(
          dataRollingHash = context.dataRollingHash,
          parentBlobDataRollingHash = lastBlob.parentDataRollingHash,
          sharedBlobCarryOverTailBytes = tail,
          sharedBlob = lastBlob.blobBytes,
        )
      },
    )
  }
}
