package lineth.conflation.calculators

import linea.domain.BlockCounters
import linea.domain.ConflationCalculationResult
import linea.domain.ConflationTrigger
import lineth.conflation.ZERO_COINBASE
import net.consensys.linea.traces.TracesCountersV5
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

class ConflationTriggerCalculatorsBySumTest {
  private fun block(number: ULong, rlpBytes: Int = 0, gasUsed: ULong = 0UL, txCount: UInt = 0u) =
    BlockCounters(
      blockNumber = number,
      blockTimestamp = Instant.parse("2021-01-01T00:00:00Z"),
      tracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      blockRLPEncoded = ByteArray(rlpBytes),
      numOfTransactions = txCount,
      gasUsed = gasUsed,
      coinbase = ZERO_COINBASE,
    )

  private fun overflow(trigger: ConflationTrigger, singleBlockOverSized: Boolean) =
    ConflationTriggerCalculator.OverflowTrigger(trigger, singleBlockOverSized)

  @Test
  fun `data limit sums the block RLP bytes, allows reaching the limit, and resets`() {
    val calculator = ConflationTriggerCalculatorByUncompressedDataLimit(1_000UL)
    calculator.appendBlock(block(1UL, rlpBytes = 400))
    calculator.appendBlock(block(2UL, rlpBytes = 300))

    // 700 so far: 300 reaches the limit exactly, 301 exceeds it.
    assertThat(calculator.checkOverflow(block(3UL, rlpBytes = 300))).isNull()
    assertThat(calculator.checkOverflow(block(3UL, rlpBytes = 301)))
      .isEqualTo(overflow(ConflationTrigger.DATA_LIMIT_UNCOMPRESSED, singleBlockOverSized = false))
    calculator.reset()
    assertThat(calculator.checkOverflow(block(3UL, rlpBytes = 1_000))).isNull()
    assertThat(calculator.checkOverflow(block(3UL, rlpBytes = 1_001)))
      .isEqualTo(overflow(ConflationTrigger.DATA_LIMIT_UNCOMPRESSED, singleBlockOverSized = true))
  }

  @Test
  fun `gas limit sums the gas used, allows reaching the limit, and resets`() {
    val calculator = ConflationTriggerCalculatorByGasLimit(1_000UL)
    calculator.appendBlock(block(1UL, gasUsed = 700UL))

    assertThat(calculator.checkOverflow(block(2UL, gasUsed = 300UL))).isNull()
    assertThat(calculator.checkOverflow(block(2UL, gasUsed = 301UL)))
      .isEqualTo(overflow(ConflationTrigger.GAS_LIMIT, singleBlockOverSized = false))
    calculator.reset()
    assertThat(calculator.checkOverflow(block(2UL, gasUsed = 1_000UL))).isNull()
    assertThat(calculator.checkOverflow(block(2UL, gasUsed = 1_001UL)))
      .isEqualTo(overflow(ConflationTrigger.GAS_LIMIT, singleBlockOverSized = true))
  }

  @Test
  fun `tx count limit sums the transactions, allows reaching the limit, and resets`() {
    val calculator = ConflationTriggerCalculatorByTxCountLimit(10UL)
    calculator.appendBlock(block(1UL, txCount = 7u))

    assertThat(calculator.checkOverflow(block(2UL, txCount = 3u))).isNull()
    assertThat(calculator.checkOverflow(block(2UL, txCount = 4u)))
      .isEqualTo(overflow(ConflationTrigger.TX_LIMIT, singleBlockOverSized = false))
    calculator.reset()
    assertThat(calculator.checkOverflow(block(2UL, txCount = 10u))).isNull()
    assertThat(calculator.checkOverflow(block(2UL, txCount = 11u)))
      .isEqualTo(overflow(ConflationTrigger.TX_LIMIT, singleBlockOverSized = true))
  }

  @Test
  fun `appends a block over the limit only to an empty conflation`() {
    val calculator = ConflationTriggerCalculatorByTxCountLimit(10UL)
    // An empty-measure block still makes the conflation non-empty.
    calculator.appendBlock(block(1UL, txCount = 0u))

    assertThatThrownBy { calculator.appendBlock(block(2UL, txCount = 11u)) }
      .isInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("Block 2 overflows the TX_LIMIT conflation limit")

    calculator.reset()
    calculator.appendBlock(block(2UL, txCount = 11u))
    // The oversized block's conflation is already over the limit, so any next block ends it.
    assertThat(calculator.checkOverflow(block(3UL, txCount = 0u)))
      .isEqualTo(overflow(ConflationTrigger.TX_LIMIT, singleBlockOverSized = false))
  }

  @Test
  fun `rejects a zero limit`() {
    assertThatThrownBy { ConflationTriggerCalculatorByUncompressedDataLimit(0UL) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("dataLimit must be > 0")
    assertThatThrownBy { ConflationTriggerCalculatorByGasLimit(0UL) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("gasLimit must be > 0")
    assertThatThrownBy { ConflationTriggerCalculatorByTxCountLimit(0UL) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("txCountLimit must be > 0")
  }

  @Test
  fun `ends conflations before the block that would exceed a limit and keeps an oversized block on its own`() {
    val conflations = mutableListOf<ConflationCalculationResult>()
    val calculator = GlobalBlockConflationCalculator(
      lastBlockNumber = 0UL,
      syncCalculators = listOf(
        ConflationTriggerCalculatorByUncompressedDataLimit(1_000UL),
        ConflationTriggerCalculatorByGasLimit(1_000UL),
        ConflationTriggerCalculatorByTxCountLimit(10UL),
      ),
      deferredTriggerConflationCalculators = emptyList(),
      emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
    )
    calculator.onConflatedBatch {
      conflations.add(it)
      SafeFuture.completedFuture(Unit)
    }

    listOf(
      block(1UL, rlpBytes = 600),
      block(2UL, rlpBytes = 400),
      block(3UL, rlpBytes = 1),
      block(4UL, rlpBytes = 2_000),
      block(5UL, gasUsed = 600UL),
      block(6UL, gasUsed = 500UL),
      block(7UL, txCount = 6u),
      block(8UL, txCount = 5u),
      block(9UL),
    ).forEach(calculator::newBlock)

    assertThat(conflations.map { Triple(it.startBlockNumber, it.endBlockNumber, it.conflationTrigger) })
      .containsExactly(
        Triple(1UL, 2UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
        Triple(3UL, 3UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
        Triple(4UL, 4UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
        Triple(5UL, 5UL, ConflationTrigger.GAS_LIMIT),
        Triple(6UL, 7UL, ConflationTrigger.TX_LIMIT),
      )
  }
}
