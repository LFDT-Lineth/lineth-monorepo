package lineth.conflation.calculators

import linea.domain.AggregationInterval
import lineth.coordination.riscv.aggregation.RollupToAggregate
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test

class AggregationTriggerCalculatorByBlocksLimitTest {
  private val calculator = AggregationTriggerCalculatorByBlocksLimit(maxBlocksPerAggregation = 10u)

  private fun feed(unit: RollupToAggregate): AggregationTrigger? =
    calculator.checkAggregationTrigger(unit).also { if (it == null) calculator.newBlob(unit) }

  private fun blocksLimitTrigger(start: ULong, end: ULong) =
    AggregationTrigger(AggregationTriggerType.BLOCKS_LIMIT, AggregationInterval(start, end))

  @Test
  fun `units under the limit do not trigger`() {
    assertThat(feed(rollup(1UL, 4UL))).isNull()
    assertThat(feed(rollup(5UL, 9UL))).isNull()
  }

  @Test
  fun `a unit reaching the limit exactly ends the aggregation with it`() {
    assertThat(feed(rollup(1UL, 4UL))).isNull()

    assertThat(
      calculator.checkAggregationTrigger(rollup(5UL, 10UL)),
    ).isEqualTo(blocksLimitTrigger(1UL, 10UL))
  }

  @Test
  fun `a single unit spanning exactly the limit is an aggregation on its own`() {
    assertThat(
      calculator.checkAggregationTrigger(rollup(1UL, 10UL)),
    ).isEqualTo(blocksLimitTrigger(1UL, 10UL))
  }

  @Test
  fun `a unit that would exceed the limit ends the aggregation before it`() {
    assertThat(feed(rollup(1UL, 4UL))).isNull()
    assertThat(feed(rollup(5UL, 8UL))).isNull()

    assertThat(
      calculator.checkAggregationTrigger(rollup(9UL, 12UL)),
    ).isEqualTo(blocksLimitTrigger(1UL, 8UL))
  }

  @Test
  fun `reset starts a new aggregation`() {
    assertThat(feed(rollup(1UL, 8UL))).isNull()

    calculator.reset()

    assertThat(feed(rollup(9UL, 17UL))).isNull()
  }

  @Test
  fun `a single unit spanning more blocks than the limit fails`() {
    assertThatThrownBy { calculator.checkAggregationTrigger(rollup(1UL, 11UL)) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("unit spans more blocks than the aggregation blocks limit")
  }

  @Test
  fun `the limit must be positive`() {
    assertThatThrownBy { AggregationTriggerCalculatorByBlocksLimit(maxBlocksPerAggregation = 0u) }
      .isInstanceOf(IllegalArgumentException::class.java)
  }
}
