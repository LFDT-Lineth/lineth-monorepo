package lineth.conflation.calculators
import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import linea.blob.BlobCompressor
import linea.domain.Blob
import linea.domain.BlockCounters
import linea.domain.BlockHeaderSummary
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import linea.kotlin.ByteArrayExt
import lineth.conflation.SafeBlockProvider
import lineth.conflation.ZERO_COINBASE
import lineth.coordination.blob.FakeBlobCompressor
import lineth.metrics.ConflationMetrics
import lineth.metrics.LineaMetricsCategory
import net.consensys.FakeFixedClock
import net.consensys.linea.metrics.FakeHistogram
import net.consensys.linea.metrics.MetricsFacade
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import net.consensys.linea.traces.TracesCountersV5
import net.consensys.linea.traces.fakeTracesCountersV5
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.Mockito
import org.mockito.Mockito.doReturn
import org.mockito.kotlin.any
import org.mockito.kotlin.anyOrNull
import org.mockito.kotlin.eq
import org.mockito.kotlin.mock
import org.mockito.kotlin.spy
import org.mockito.kotlin.whenever
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.ConcurrentSkipListSet
import kotlin.time.Duration.Companion.days
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class GlobalBlobAwareConflationCalculatorTest {
  // NOTE: this breaks the test isolation, but adds some confidence that the integration works
  private lateinit var blobCompressor: BlobCompressor
  private lateinit var calculatorByDealine: ConflationTriggerCalculatorByTimeDeadline
  private lateinit var calculatorByDataCompressed: ConflationTriggerCalculatorByDataCompressed
  private lateinit var calculatorByTraces: ConflationTriggerCalculator
  private lateinit var globalCalculator: GlobalBlockConflationCalculator
  private lateinit var calculator: GlobalBlobAwareConflationCalculator
  private lateinit var calculatorByTargetBlockNumber: ConflationTriggerCalculatorByTargetBlockNumbers
  private lateinit var calculatorByTimestampHardFork: ConflationTriggerCalculatorByHardForkTimestamp
  private lateinit var aggregationTargetEndBlockNumbers: MutableSet<ULong>
  private val lastBlockNumber: ULong = 0uL
  private lateinit var safeBlockProvider: SafeBlockProvider
  private lateinit var fakeClock: FakeFixedClock
  private val fakeClockTime = Instant.parse("2023-12-11T00:00:00.000Z")
  private val blockTime = 6.seconds
  private lateinit var conflations: MutableList<ConflationCalculationResult>
  private lateinit var blobs: MutableList<Blob>
  private val defaultBatchesLimit = 2U
  private val conflationTargetEndBlockNumbers: MutableSet<ULong> = mutableSetOf()
  private val conflationTargetHardForkTimestamps: MutableList<Instant> = mutableListOf()
  private lateinit var metricsFacade: MetricsFacade

  // histogram metrics mocks
  private lateinit var fakeGasUsedInBlobHistogram: FakeHistogram
  private lateinit var fakeCompressedDataSizeInBlobHistogram: FakeHistogram
  private lateinit var fakeUncompressedDataSizeInBlobHistogram: FakeHistogram
  private lateinit var fakeGasUsedInBatchHistogram: FakeHistogram
  private lateinit var fakeCompressedDataSizeInBatchHistogram: FakeHistogram
  private lateinit var fakeUncompressedDataSizeInBatchHistogram: FakeHistogram
  private lateinit var fakeAvgCompressedTxDataSizeInBatchHistogram: FakeHistogram
  private lateinit var fakeAvgUncompressedTxDataSizeInBatchHistogram: FakeHistogram

  @BeforeEach
  fun beforeEach() {
    fakeClock = FakeFixedClock(fakeClockTime)
    safeBlockProvider =
      mock<SafeBlockProvider> {
        on { getLatestSafeBlock() }.thenReturn(
          SafeFuture.failedFuture(RuntimeException("getLatestSafeBlock should not be called")),
        )
        on { getLatestSafeBlockHeader() }.thenReturn(
          SafeFuture.failedFuture(RuntimeException("getLatestSafeBlockHeader not mocked yet")),
        )
      }
    metricsFacade = spy(MicrometerMetricsFacade(registry = SimpleMeterRegistry()))
    doReturn(FakeHistogram().also { fakeGasUsedInBlobHistogram = it })
      .whenever(metricsFacade).createHistogram(
        eq(LineaMetricsCategory.BLOB),
        eq("gas"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeCompressedDataSizeInBlobHistogram = it })
      .whenever(metricsFacade).createHistogram(
        eq(LineaMetricsCategory.BLOB),
        eq("compressed.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeUncompressedDataSizeInBlobHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BLOB),
        eq("uncompressed.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeGasUsedInBatchHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BATCH),
        eq("gas"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeCompressedDataSizeInBatchHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BATCH),
        eq("compressed.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeUncompressedDataSizeInBatchHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BATCH),
        eq("uncompressed.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeAvgCompressedTxDataSizeInBatchHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BATCH),
        eq("avg.compressed.tx.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )
    doReturn(FakeHistogram().also { fakeAvgUncompressedTxDataSizeInBatchHistogram = it })
      .whenever(
        metricsFacade,
      ).createHistogram(
        eq(LineaMetricsCategory.BATCH),
        eq("avg.uncompressed.tx.data.size"),
        any(),
        any(),
        any(),
        anyOrNull(),
        any(),
      )

    calculatorByDealine =
      spy(
        ConflationTriggerCalculatorByTimeDeadline(
          config =
          ConflationTriggerCalculatorByTimeDeadline.Config(
            conflationDeadline = 2.seconds,
            conflationDeadlineLastBlockConfirmationDelay = 10.milliseconds,
          ),
          lastBlockNumber = lastBlockNumber,
          latestBlockProvider = safeBlockProvider,
        ),
      )
    blobCompressor = spy<BlobCompressor>(FakeBlobCompressor(dataLimit = 100, fakeCompressionRatio = 1.0))
    calculatorByDataCompressed = ConflationTriggerCalculatorByDataCompressed(blobCompressor = blobCompressor)
    calculatorByTraces =
      ConflationTriggerCalculatorByExecutionTraces(
        tracesCountersLimit = fakeTracesCountersV5(100u),
        conflationMetrics = ConflationMetrics(mock(defaultAnswer = Mockito.RETURNS_DEEP_STUBS)),
      )
    conflationTargetEndBlockNumbers.clear()
    calculatorByTargetBlockNumber =
      ConflationTriggerCalculatorByTargetBlockNumbers(
        targetEndBlockNumbers = conflationTargetEndBlockNumbers,
      )
    conflationTargetHardForkTimestamps.clear()
    conflationTargetHardForkTimestamps.add(Instant.DISTANT_FUTURE)
    calculatorByTimestampHardFork = ConflationTriggerCalculatorByHardForkTimestamp(
      hardForkTimestamps = conflationTargetHardForkTimestamps,
      initialTimestamp = fakeClockTime,
    )

    globalCalculator =
      GlobalBlockConflationCalculator(
        lastBlockNumber = lastBlockNumber,
        syncCalculators = listOf(
          calculatorByTraces, calculatorByDataCompressed, calculatorByTargetBlockNumber, calculatorByTimestampHardFork,
        ),
        deferredTriggerConflationCalculators = listOf(calculatorByDealine),
        emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      )
    aggregationTargetEndBlockNumbers = ConcurrentSkipListSet<ULong>()
    calculator =
      GlobalBlobAwareConflationCalculator(
        conflationCalculator = globalCalculator,
        blobCalculator = calculatorByDataCompressed,
        batchesLimit = defaultBatchesLimit,
        conflationMetrics = ConflationMetrics(metricsFacade),
        aggregationTargetEndBlocks = aggregationTargetEndBlockNumbers,
      )
    conflations = mutableListOf()
    blobs = mutableListOf()
    calculator.onConflatedBatch { trigger ->
      conflations.add(trigger)
      SafeFuture.completedFuture(Unit)
    }
    calculator.onBlobCreation { blob ->
      blobs.add(blob)
      SafeFuture.completedFuture(Unit)
    }
  }

  @Test
  fun `conflation, blob and aggregation boundary when conflation by hard fork timestamp set`() {
    conflationTargetHardForkTimestamps.clear()
    /*
     * Set hard fork timestamp so that it triggers at block 5. So block 4 is the boundary that should be included
     * in the last conflation, blob and aggregation pre fork.
     */
    conflationTargetHardForkTimestamps.add(fakeClockTime.plus(blockTime.times(5)))

    val blockCounters =
      (1uL..11uL).map {
        BlockCounters(
          blockNumber = it,
          blockTimestamp = fakeClockTime.plus(blockTime.times(it.toInt())),
          tracesCounters = fakeTracesCountersV5(1u),
          blockRLPEncoded = ByteArray(11),
          numOfTransactions = 1u,
          gasUsed = 10uL,
          coinbase = ZERO_COINBASE,
        )
      }
    blockCounters.forEach {
      calculator.newBlock(it)
    }
    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 4uL,
          conflationTrigger = ConflationTrigger.HARD_FORK,
          tracesCounters = fakeTracesCountersV5(4u),
        ),
      ),
    )
    assertThat(blobs).hasSize(1)
    assertThat(blobs[0].conflations).isEqualTo(conflations)
    assertThat(blobs[0].startBlockTime).isEqualTo(blockCounters[0].blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(blockCounters[3].blockTimestamp)

    assertThat(aggregationTargetEndBlockNumbers).containsExactly(4uL)
  }

  @Test
  fun `conflation and blob boundary when conflation by target end block number is set`() {
    conflationTargetEndBlockNumbers.add(5uL)
    conflationTargetEndBlockNumbers.add(10uL)

    val blockCounters =
      (1uL..11uL).map {
        BlockCounters(
          blockNumber = it,
          blockTimestamp = fakeClockTime,
          tracesCounters = fakeTracesCountersV5(1u),
          blockRLPEncoded = ByteArray(11),
          numOfTransactions = 1u,
          gasUsed = 10uL,
          coinbase = ZERO_COINBASE,
        )
      }
    blockCounters.forEach {
      calculator.newBlock(it)
    }
    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TARGET_BLOCK_NUMBER,
          tracesCounters = fakeTracesCountersV5(5u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 10uL,
          conflationTrigger = ConflationTrigger.TARGET_BLOCK_NUMBER,
          tracesCounters = fakeTracesCountersV5(5u),
        ),
      ),
    )
    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].startBlockTime).isEqualTo(blockCounters[0].blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(blockCounters[4].blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].startBlockTime).isEqualTo(blockCounters[5].blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(blockCounters[9].blockTimestamp)

    // verify histogram metrics
    assertThat(fakeGasUsedInBlobHistogram.records).isEqualTo(listOf(50.0, 50.0))
    assertThat(fakeCompressedDataSizeInBlobHistogram.records).isEqualTo(listOf(55.0, 55.0))
    assertThat(fakeUncompressedDataSizeInBlobHistogram.records).isEqualTo(listOf(55.0, 55.0))
    assertThat(fakeGasUsedInBatchHistogram.records).isEqualTo(listOf(50.0, 50.0))
    assertThat(fakeCompressedDataSizeInBatchHistogram.records).isEqualTo(listOf(55.0, 55.0))
    assertThat(fakeUncompressedDataSizeInBatchHistogram.records).isEqualTo(listOf(55.0, 55.0))
    assertThat(fakeAvgCompressedTxDataSizeInBatchHistogram.records).isEqualTo(listOf(11.0, 11.0))
    assertThat(fakeAvgUncompressedTxDataSizeInBatchHistogram.records).isEqualTo(listOf(11.0, 11.0))
  }

  @Test
  fun `when compressor is full, it should emit conflation and blob events - happy path`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        numOfTransactions = 1u,
        gasUsed = 10uL,
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        numOfTransactions = 1u,
        gasUsed = 10uL,
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(83),
        numOfTransactions = 1u,
        gasUsed = 10uL,
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(44),
        numOfTransactions = 1u,
        gasUsed = 10uL,
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)

    // up till now no batch and blob histogram metrics should be recorded
    assertThat(fakeGasUsedInBlobHistogram.records).isEmpty()
    assertThat(fakeCompressedDataSizeInBlobHistogram.records).isEmpty()
    assertThat(fakeUncompressedDataSizeInBlobHistogram.records).isEmpty()
    assertThat(fakeGasUsedInBatchHistogram.records).isEmpty()
    assertThat(fakeCompressedDataSizeInBatchHistogram.records).isEmpty()
    assertThat(fakeUncompressedDataSizeInBatchHistogram.records).isEmpty()
    assertThat(fakeAvgCompressedTxDataSizeInBatchHistogram.records).isEmpty()
    assertThat(fakeAvgUncompressedTxDataSizeInBatchHistogram.records).isEmpty()

    // block 3 goes over data limit, so it should emit conflation and blob events
    calculator.newBlock(block3Counters)

    // block 4 goes over data limit, so it should emit conflation and blob events
    calculator.newBlock(block4Counters)
    assertThat(calculator.lastBlockNumber).isEqualTo(4uL)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 2uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(20u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 3uL,
          endBlockNumber = 3uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(10u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block2Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].startBlockTime).isEqualTo(block3Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block3Counters.blockTimestamp)

    // verify batch and blob histogram metrics
    assertThat(fakeGasUsedInBlobHistogram.records).isEqualTo(listOf(20.0, 10.0))
    assertThat(fakeCompressedDataSizeInBlobHistogram.records).isEqualTo(listOf(23.0, 83.0))
    assertThat(fakeUncompressedDataSizeInBlobHistogram.records).isEqualTo(listOf(23.0, 83.0))
    assertThat(fakeGasUsedInBatchHistogram.records).isEqualTo(listOf(20.0, 10.0))
    assertThat(fakeCompressedDataSizeInBatchHistogram.records).isEqualTo(listOf(23.0, 83.0))
    assertThat(fakeUncompressedDataSizeInBatchHistogram.records).isEqualTo(listOf(23.0, 83.0))
    assertThat(fakeAvgCompressedTxDataSizeInBatchHistogram.records).isEqualTo(listOf(11.0, 83.0))
    assertThat(fakeAvgUncompressedTxDataSizeInBatchHistogram.records).isEqualTo(listOf(11.0, 83.0))
  }

  @Test
  fun `when compressor is full, it should emit conflation and blob events - traces oversized`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(90u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    // over sized block
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(200u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 0 bytes up to this point (fake compression, limit 100)
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 15 bytes up to this point (fake compression, limit 100)
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(61),
        coinbase = ZERO_COINBASE,
      )
    // block 7 does not fit on top of 6, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)
    calculator.newBlock(block6Counters)
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 2uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(20u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 3uL,
          endBlockNumber = 3uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(90u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 4uL,
          endBlockNumber = 4uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(200u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 5uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(20u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 2))
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block3Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(2, 4))
    assertThat(blobs[1].startBlockTime).isEqualTo(block4Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full right after time limit, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 65 bytes up to this point (fake compression, limit 100)
    // block 6 does not fit, so it should emit conflation and blob events
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(30u),
        blockRLPEncoded = ByteArray(61),
        coinbase = ZERO_COINBASE,
      )
    // block 7 does not fit on top of 6, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)

    // will trigger deadline overflow
    fakeClock.advanceBy(2.days)
    whenever(safeBlockProvider.getLatestSafeBlockHeader()).thenReturn(
      SafeFuture.completedFuture(
        BlockHeaderSummary(
          number = block5Counters.blockNumber,
          hash = ByteArrayExt.random32(),
          timestamp = block5Counters.blockTimestamp,
        ),
      ),
    )
    calculatorByDealine.checkConflationDeadline()

    // will trigger blob compressed data limit overflow
    calculator.newBlock(block6Counters)
    // will trigger blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TIME_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(30u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].compressedData.size).isEqualTo(65) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block5Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].compressedData.size).isEqualTo(61) // sum of compressed data in conflations
    assertThat(blobs[1].startBlockTime).isEqualTo(block6Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full right after traces limit, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(60u),
        blockRLPEncoded = ByteArray(16),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 71 bytes up to this point (fake compression, limit 100)
    // block 7 does not fit, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block6Counters)
    // will trigger blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(60u),
        ),
      ),
    )

    assertThat(blobs).hasSize(1)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 2))
    assertThat(blobs[0].compressedData.size).isEqualTo(81) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when blob batch limit is reached on traces limit, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(50u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(100u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(90u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(100u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(50u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // traces limit will be triggered and blob batch limit will be triggered
    // as well since there are three pending batches now in the blob aware
    // calculator
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(60u),
        blockRLPEncoded = ByteArray(16),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block2Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block3Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block4Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block5Counters)
    // will trigger traces limit overflow
    calculator.newBlock(block6Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 1uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 2uL,
          endBlockNumber = 2uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(100u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 3uL,
          endBlockNumber = 3uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(90u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 4uL,
          endBlockNumber = 4uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(100u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 5uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 2))
    assertThat(blobs[0].compressedData.size).isEqualTo(23) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block2Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(2, 4))
    assertThat(blobs[1].compressedData.size).isEqualTo(27) // sum of compressed data in conflations
    assertThat(blobs[1].startBlockTime).isEqualTo(block3Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block4Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full right after over-sized traces limit, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // over-sized block traces limit will be triggered
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(200u),
        blockRLPEncoded = ByteArray(16),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 71 bytes up to this point (fake compression, limit 100)
    // block 7 does not fit, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)
    // will trigger single over-sized block traces limit overflow
    calculator.newBlock(block6Counters)
    // will trigger blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(200u),
        ),
      ),
    )

    assertThat(blobs).hasSize(1)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 2))
    assertThat(blobs[0].compressedData.size).isEqualTo(81) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full with traces and data limit overflow, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // traces limit and data limit will be triggered
    // blob size is 55 bytes up to this point (fake compression, limit 100)
    // block 6 does not fit, so it should emit conflation and blob events
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(60u),
        blockRLPEncoded = ByteArray(61),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 61 bytes up to this point (fake compression, limit 100)
    // block 7 does not fit, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)
    // will trigger both traces and blob compressed data limit overflow
    calculator.newBlock(block6Counters)
    // will trigger another blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(60u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].compressedData.size).isEqualTo(65) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block5Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].compressedData.size).isEqualTo(61) // sum of compressed data in conflations
    assertThat(blobs[1].startBlockTime).isEqualTo(block6Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full with over-sized traces and data overflow, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // over-sized traces limit and data limit will be triggered
    // blob size is 55 bytes up to this point (fake compression, limit 100)
    // block 6 does not fit, so it should emit conflation and blob events
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(200u),
        blockRLPEncoded = ByteArray(61),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 61 bytes up to this point (fake compression, limit 100)
    // block 7 does not fit, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)
    // will trigger both over-sized traces and blob compressed data limit overflow
    calculator.newBlock(block6Counters)
    // will trigger another blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(200u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].compressedData.size).isEqualTo(65) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block5Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].compressedData.size).isEqualTo(61) // sum of compressed data in conflations
    assertThat(blobs[1].startBlockTime).isEqualTo(block6Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when compressor is full with multiple limit overflows, it should emit conflation and blob events`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )
    val block4Counters =
      BlockCounters(
        blockNumber = 4uL,
        blockTimestamp = block3Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(14),
        coinbase = ZERO_COINBASE,
      )
    val block5Counters =
      BlockCounters(
        blockNumber = 5uL,
        blockTimestamp = block4Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(15),
        coinbase = ZERO_COINBASE,
      )
    // over-sized block traces limit and data limit will be triggered
    // blob size is 55 bytes up to this point (fake compression, limit 100)
    // block 6 does not fit, so it should emit conflation and blob events
    val block6Counters =
      BlockCounters(
        blockNumber = 6uL,
        blockTimestamp = block5Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(200u),
        blockRLPEncoded = ByteArray(61),
        coinbase = ZERO_COINBASE,
      )
    // blob size is 61 bytes up to this point (fake compression, limit 100)
    // block 7 does not fit, so it should emit conflation and blob events
    val block7Counters =
      BlockCounters(
        blockNumber = 7uL,
        blockTimestamp = block6Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(71),
        coinbase = ZERO_COINBASE,
      )

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)
    calculator.newBlock(block4Counters)
    calculator.newBlock(block5Counters)

    // will trigger deadline overflow
    fakeClock.advanceBy(2.days)
    whenever(safeBlockProvider.getLatestSafeBlockHeader()).thenReturn(
      SafeFuture.completedFuture(
        BlockHeaderSummary(
          number = block5Counters.blockNumber,
          hash = ByteArrayExt.random32(),
          timestamp = block5Counters.blockTimestamp,
        ),
      ),
    )
    calculatorByDealine.checkConflationDeadline()

    // will trigger both over-sized traces and blob compressed data limit overflow
    calculator.newBlock(block6Counters)
    // will trigger another blob compressed data limit overflow
    calculator.newBlock(block7Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 5uL,
          conflationTrigger = ConflationTrigger.TIME_LIMIT,
          tracesCounters = fakeTracesCountersV5(50u),
        ),
        ConflationCalculationResult(
          startBlockNumber = 6uL,
          endBlockNumber = 6uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeTracesCountersV5(200u),
        ),
      ),
    )

    assertThat(blobs).hasSize(2)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].compressedData.size).isEqualTo(65) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block5Counters.blockTimestamp)
    assertThat(blobs[1].conflations).isEqualTo(conflations.subList(1, 2))
    assertThat(blobs[1].compressedData.size).isEqualTo(61) // sum of compressed data in conflations
    assertThat(blobs[1].startBlockTime).isEqualTo(block6Counters.blockTimestamp)
    assertThat(blobs[1].endBlockTime).isEqualTo(block6Counters.blockTimestamp)
  }

  @Test
  fun `when batch is triggered should check if current block fits into the blob`() {
    val block1Counters =
      BlockCounters(
        blockNumber = 1uL,
        blockTimestamp = fakeClockTime,
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(11),
        coinbase = ZERO_COINBASE,
      )
    val block2Counters =
      BlockCounters(
        blockNumber = 2uL,
        blockTimestamp = block1Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(10u),
        blockRLPEncoded = ByteArray(12),
        coinbase = ZERO_COINBASE,
      )
    val block3Counters =
      BlockCounters(
        blockNumber = 3uL,
        blockTimestamp = block2Counters.blockTimestamp.plus(blockTime),
        tracesCounters = fakeTracesCountersV5(90u),
        blockRLPEncoded = ByteArray(13),
        coinbase = ZERO_COINBASE,
      )

    whenever(blobCompressor.canAppendBlock(block3Counters.blockRLPEncoded))
      .thenReturn(true) // first check can be appended
      .thenReturn(false) // 2nd check cannot be appended after batch was triggered

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 2uL,
          conflationTrigger = ConflationTrigger.TRACES_LIMIT,
          tracesCounters = fakeTracesCountersV5(20u),
        ),
      ),
    )

    assertThat(blobs).hasSize(1)
    assertThat(blobs[0].conflations).isEqualTo(conflations.subList(0, 1))
    assertThat(blobs[0].compressedData.size).isEqualTo(23) // sum of compressed data in conflations
    assertThat(blobs[0].startBlockTime).isEqualTo(block1Counters.blockTimestamp)
    assertThat(blobs[0].endBlockTime).isEqualTo(block2Counters.blockTimestamp)
  }
}
