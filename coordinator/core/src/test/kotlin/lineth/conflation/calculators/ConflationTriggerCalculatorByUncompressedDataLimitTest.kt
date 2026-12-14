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

class ConflationTriggerCalculatorByUncompressedDataLimitTest {
  private fun block(number: ULong, rlpBytes: Int) =
    BlockCounters(
      blockNumber = number,
      blockTimestamp = Instant.parse("2021-01-01T00:00:00Z"),
      tracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
      blockRLPEncoded = ByteArray(rlpBytes),
      coinbase = ZERO_COINBASE,
    )

  @Test
  fun `sums the block RLP bytes, allows reaching the limit, and resets`() {
    val calculator = ConflationTriggerCalculatorByUncompressedDataLimit(1_000UL)
    calculator.appendBlock(block(1UL, 400))
    calculator.appendBlock(block(2UL, 300))

    // 700 so far: 300 reaches the limit exactly, 301 exceeds it.
    assertThat(calculator.checkOverflow(block(3UL, 300))).isNull()
    assertThat(calculator.checkOverflow(block(3UL, 301)))
      .isEqualTo(
        ConflationTriggerCalculator.OverflowTrigger(
          ConflationTrigger.DATA_LIMIT_UNCOMPRESSED,
          singleBlockOverSized = false,
        ),
      )
    calculator.reset()
    assertThat(calculator.checkOverflow(block(3UL, 1_000))).isNull()
  }

  @Test
  fun `flags a single block over the limit as oversized`() {
    val calculator = ConflationTriggerCalculatorByUncompressedDataLimit(1_000UL)

    assertThat(calculator.checkOverflow(block(1UL, 1_001)))
      .isEqualTo(
        ConflationTriggerCalculator.OverflowTrigger(
          ConflationTrigger.DATA_LIMIT_UNCOMPRESSED,
          singleBlockOverSized = true,
        ),
      )
  }

  @Test
  fun `rejects a zero limit`() {
    assertThatThrownBy { ConflationTriggerCalculatorByUncompressedDataLimit(0UL) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("dataLimit must be > 0")
  }

  @Test
  fun `ends conflations before the block that would exceed the limit and keeps an oversized block on its own`() {
    val conflations = mutableListOf<ConflationCalculationResult>()
    val calculator = GlobalBlockConflationCalculator(
      lastBlockNumber = 0UL,
      syncCalculators = listOf(ConflationTriggerCalculatorByUncompressedDataLimit(1_000UL)),
      deferredTriggerConflationCalculators = emptyList(),
      emptyTracesCounters = TracesCountersV5.EMPTY_TRACES_COUNT,
    )
    calculator.onConflatedBatch {
      conflations.add(it)
      SafeFuture.completedFuture(Unit)
    }

    listOf(block(1UL, 600), block(2UL, 400), block(3UL, 1), block(4UL, 2_000), block(5UL, 10))
      .forEach(calculator::newBlock)

    assertThat(conflations.map { Triple(it.startBlockNumber, it.endBlockNumber, it.conflationTrigger) })
      .containsExactly(
        Triple(1UL, 2UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
        Triple(3UL, 3UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
        Triple(4UL, 4UL, ConflationTrigger.DATA_LIMIT_UNCOMPRESSED),
      )
  }
}
