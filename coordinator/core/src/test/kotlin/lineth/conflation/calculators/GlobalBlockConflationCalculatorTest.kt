package lineth.conflation.calculators
import linea.domain.BlockCounters
import linea.domain.BlockHeaderSummary
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import linea.kotlin.ByteArrayExt
import lineth.conflation.SafeBlockProvider
import lineth.conflation.ZERO_COINBASE
import net.consensys.FakeFixedClock
import net.consensys.linea.traces.TracesCountersV5
import net.consensys.linea.traces.fakeTracesCountersV5
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import org.mockito.invocation.InvocationOnMock
import org.mockito.kotlin.any
import org.mockito.kotlin.eq
import org.mockito.kotlin.inOrder
import org.mockito.kotlin.mock
import org.mockito.kotlin.never
import org.mockito.kotlin.verify
import org.mockito.kotlin.whenever
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Duration.Companion.hours
import kotlin.time.Duration.Companion.seconds
import kotlin.time.Instant

class GlobalBlockConflationCalculatorTest {
  private lateinit var calculatorByDealine: DeferredConflationTriggerCalculator
  private lateinit var calculatorByData: ConflationTriggerCalculator
  private lateinit var calculatorByTraces: ConflationTriggerCalculator
  private lateinit var globalCalculator: GlobalBlockConflationCalculator
  private val lastBlockNumber: ULong = 0uL
  private val fakeCountersAfterConflation = fakeTracesCountersV5(123u)
  private val fakeDataSizeAfterConflation = 123u
  val block1Counters =
    BlockCounters(
      blockNumber = 1uL,
      blockTimestamp = Instant.parse("2023-12-11T00:00:00.000Z"),
      tracesCounters = fakeTracesCountersV5(10u),
      blockRLPEncoded = ByteArray(0),
      coinbase = ZERO_COINBASE,
    )
  val block2Counters =
    BlockCounters(
      blockNumber = 2uL,
      blockTimestamp = Instant.parse("2023-12-11T00:00:02.000Z"),
      tracesCounters = fakeTracesCountersV5(20u),
      blockRLPEncoded = ByteArray(0),
      coinbase = ZERO_COINBASE,
    )

  private lateinit var conflations: MutableList<ConflationCalculationResult>

  @BeforeEach
  fun beforeEach() {
    val fakeUpdater = { invocationMock: InvocationOnMock ->
      val inflightCounters = invocationMock.arguments[0] as ConflationCounters
      // val blockCounters = invocationMock.arguments[1] as BlockCounters?
      inflightCounters.tracesCounters = fakeCountersAfterConflation
      inflightCounters.dataSize = fakeDataSizeAfterConflation
      Unit
    }
    calculatorByDealine =
      mock<DeferredConflationTriggerCalculator> {
        on { id }.thenAnswer { "TIME_LIMIT" }
        on { copyCountersTo(any<ConflationCounters>()) }
          .thenAnswer(fakeUpdater)
      }
    calculatorByTraces =
      mock<ConflationTriggerCalculator> {
        on { id }.thenAnswer { "TRACES_LIMIT" }
        on { copyCountersTo(any<ConflationCounters>()) }
          .thenAnswer(fakeUpdater)
      }
    calculatorByData =
      mock<ConflationTriggerCalculator> {
        on { id }.thenAnswer { "DATA_LIMIT" }
        on { copyCountersTo(any<ConflationCounters>()) }
          .thenAnswer(fakeUpdater)
      }

    globalCalculator =
      GlobalBlockConflationCalculator(
        lastBlockNumber = lastBlockNumber,
        syncCalculators = listOf(calculatorByTraces, calculatorByData),
        deferredTriggerConflationCalculators = listOf(calculatorByDealine),
        emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      )
    conflations = mutableListOf<ConflationCalculationResult>()
    globalCalculator.onConflatedBatch { trigger ->
      conflations.add(trigger)
      SafeFuture.completedFuture(Unit)
    }
  }

  @Test
  fun `should not allow duplicated calculators`() {
    assertThatThrownBy {
      GlobalBlockConflationCalculator(
        lastBlockNumber = lastBlockNumber,
        syncCalculators = listOf(calculatorByTraces, calculatorByData, calculatorByDealine),
        deferredTriggerConflationCalculators = listOf(calculatorByDealine),
        emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      )
    }.isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("calculators must not contain duplicates")
  }

  @Test
  fun `should not accept blocks out of order`() {
    assertThatThrownBy { globalCalculator.newBlock(block2Counters) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("Blocks to conflate must be sequential: lastBlockNumber=0, new blockNumber=2")
  }

  @Test
  fun `when a calculator returns TriggerOverflow, it should trigger conflation listener`() {
    whenever(calculatorByData.checkOverflow(eq(block2Counters)))
      .thenAnswer {
        ConflationTriggerCalculator.OverflowTrigger(
          ConflationTrigger.DATA_LIMIT,
          singleBlockOverSized = false,
        )
      }

    globalCalculator.newBlock(block1Counters)
    globalCalculator.newBlock(block2Counters)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 1uL,
          conflationTrigger = ConflationTrigger.DATA_LIMIT,
          tracesCounters = fakeCountersAfterConflation,
        ),
      ),
    )

    calculatorByData.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().reset()
      verify().appendBlock(block2Counters)
    }
    calculatorByTraces.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().reset()
      verify().appendBlock(block2Counters)
    }
    calculatorByDealine.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().reset()
      verify().appendBlock(block2Counters)
    }
  }

  @Test
  fun `when a async calculator triggers, should trigger conflation listener`() {
    globalCalculator.newBlock(block1Counters)
    globalCalculator.newBlock(block2Counters)

    globalCalculator.handleConflationTrigger(ConflationTrigger.TIME_LIMIT)

    assertThat(conflations).isEqualTo(
      listOf(
        ConflationCalculationResult(
          startBlockNumber = 1uL,
          endBlockNumber = 2uL,
          conflationTrigger = ConflationTrigger.TIME_LIMIT,
          tracesCounters = fakeCountersAfterConflation,
        ),
      ),
    )

    calculatorByData.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().appendBlock(block2Counters)
      verify().reset()
    }
    calculatorByTraces.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().appendBlock(block2Counters)
      verify().reset()
    }
    calculatorByDealine.inOrder {
      verify().checkOverflow(block1Counters)
      verify().appendBlock(block1Counters)
      verify().checkOverflow(block2Counters)
      verify().appendBlock(block2Counters)
      verify().reset()
    }
  }

  private val cutoverTimestamp = Instant.parse("2023-12-11T00:00:04.000Z")
  private val block3AtCutover =
    BlockCounters(
      blockNumber = 3uL,
      blockTimestamp = cutoverTimestamp,
      tracesCounters = fakeTracesCountersV5(30u),
      blockRLPEncoded = ByteArray(0),
      coinbase = ZERO_COINBASE,
    )

  private fun calculatorWithCutover(
    lastBlockNumber: ULong = this.lastBlockNumber,
    syncCalculators: List<ConflationTriggerCalculator> = listOf(calculatorByTraces, calculatorByData),
    deferredCalculators: List<DeferredConflationTriggerCalculator> = listOf(calculatorByDealine),
    lastBlockTimestampExclusive: Instant? = cutoverTimestamp,
  ): GlobalBlockConflationCalculator =
    GlobalBlockConflationCalculator(
      lastBlockNumber = lastBlockNumber,
      syncCalculators = syncCalculators,
      deferredTriggerConflationCalculators = deferredCalculators,
      emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      lastBlockTimestampExclusive = lastBlockTimestampExclusive,
    ).also {
      it.onConflatedBatch { conflation ->
        conflations.add(conflation)
        SafeFuture.completedFuture(Unit)
      }
    }

  @Test
  fun `a block at the last block timestamp seals the conflation in progress without being conflated`() {
    val calculator = calculatorWithCutover()

    calculator.newBlock(block1Counters)
    calculator.newBlock(block2Counters)
    calculator.newBlock(block3AtCutover)

    assertThat(conflations).containsExactly(
      ConflationCalculationResult(
        startBlockNumber = 1uL,
        endBlockNumber = 2uL,
        conflationTrigger = ConflationTrigger.HARD_FORK,
        tracesCounters = fakeCountersAfterConflation,
      ),
    )
    assertThat(calculator.lastBlockNumber).isEqualTo(2uL)
    listOf(calculatorByTraces, calculatorByData, calculatorByDealine).forEach {
      verify(it, never()).checkOverflow(block3AtCutover)
      verify(it, never()).appendBlock(block3AtCutover)
      verify(it).reset()
    }
  }

  @Test
  fun `a block at the last block timestamp with no conflation in progress cuts nothing`() {
    val calculator = calculatorWithCutover(lastBlockNumber = 2uL)

    calculator.newBlock(block3AtCutover)

    assertThat(conflations).isEmpty()
    assertThat(calculator.lastBlockNumber).isEqualTo(2uL)
    listOf(calculatorByTraces, calculatorByData, calculatorByDealine).forEach {
      verify(it, never()).appendBlock(block3AtCutover)
    }
  }

  @Test
  fun `the deadline does not conflate the block at the last block timestamp`() {
    // The L2 chain stops at the cutover block, long enough ago for the deadline to fire on a conflation in progress.
    val clock = FakeFixedClock(cutoverTimestamp.plus(1.hours))
    val safeBlockProvider = mock<SafeBlockProvider> {
      on { getLatestSafeBlockHeader() }.thenReturn(
        SafeFuture.completedFuture(
          BlockHeaderSummary(number = 3uL, timestamp = cutoverTimestamp, hash = ByteArrayExt.random32()),
        ),
      )
    }
    fun deadlineCalculator() =
      ConflationTriggerCalculatorByTimeDeadline(
        config = ConflationTriggerCalculatorByTimeDeadline.Config(
          conflationDeadline = 6.seconds,
          conflationDeadlineLastBlockConfirmationDelay = 2.seconds,
        ),
        lastBlockNumber = lastBlockNumber,
        clock = clock,
        latestBlockProvider = safeBlockProvider,
      )
    fun conflateUpToCutoverThenCheckDeadline(lastBlockTimestampExclusive: Instant?): List<ConflationCalculationResult> {
      conflations.clear()
      val deadline = deadlineCalculator()
      val calculator = calculatorWithCutover(
        syncCalculators = listOf(
          ConflationTriggerCalculatorByHardForkTimestamp(
            hardForkTimestamps = listOf(cutoverTimestamp),
            initialTimestamp = block1Counters.blockTimestamp,
          ),
        ),
        deferredCalculators = listOf(deadline),
        lastBlockTimestampExclusive = lastBlockTimestampExclusive,
      )
      calculator.newBlock(block1Counters)
      calculator.newBlock(block2Counters)
      calculator.newBlock(block3AtCutover)
      deadline.checkConflationDeadline()
      return conflations.map { it }
    }

    // Without it, the cutover block starts a conflation that the deadline then cuts.
    assertThat(conflateUpToCutoverThenCheckDeadline(lastBlockTimestampExclusive = null).map { it.blocksRange })
      .containsExactly(1uL..2uL, 3uL..3uL)
    assertThat(conflateUpToCutoverThenCheckDeadline(lastBlockTimestampExclusive = cutoverTimestamp))
      .singleElement()
      .satisfies({
        assertThat(it.blocksRange).isEqualTo(1uL..2uL)
        assertThat(it.conflationTrigger).isEqualTo(ConflationTrigger.HARD_FORK)
      })
  }
}
