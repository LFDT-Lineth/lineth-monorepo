package lineth.conflation.calculators

import linea.domain.AggregationInterval
import lineth.coordination.riscv.aggregation.RollupToAggregate
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test

class AggregationTriggerCalculatorByDataLimitTest {
  private val calculator = AggregationTriggerCalculatorByDataLimit<RollupToAggregate>(
    maxDataBytesPerAggregation = 1_000UL,
    dataSizeBytes = { it.dataSizeBytes },
  )

  private fun feed(unit: RollupToAggregate): AggregationTrigger? =
    calculator.checkAggregationTrigger(unit).also { if (it == null) calculator.newBlob(unit) }

  private fun dataLimitTrigger(start: ULong, end: ULong) =
    AggregationTrigger(AggregationTriggerType.DATA_LIMIT, AggregationInterval(start, end))

  @Test
  fun `units under the limit do not trigger`() {
    assertThat(feed(rollup(1UL, 10UL, dataSizeBytes = 400UL))).isNull()
    assertThat(feed(rollup(11UL, 20UL, dataSizeBytes = 599UL))).isNull()
  }

  @Test
  fun `a unit reaching the limit exactly ends the aggregation with it`() {
    assertThat(feed(rollup(1UL, 10UL, dataSizeBytes = 400UL))).isNull()

    assertThat(
      calculator.checkAggregationTrigger(rollup(11UL, 20UL, dataSizeBytes = 600UL)),
    ).isEqualTo(dataLimitTrigger(1UL, 20UL))
  }

  @Test
  fun `a single unit holding exactly the limit is an aggregation on its own`() {
    assertThat(
      calculator.checkAggregationTrigger(rollup(1UL, 10UL, dataSizeBytes = 1_000UL)),
    ).isEqualTo(dataLimitTrigger(1UL, 10UL))
  }

  @Test
  fun `a unit that would exceed the limit ends the aggregation before it`() {
    assertThat(feed(rollup(1UL, 10UL, dataSizeBytes = 400UL))).isNull()
    assertThat(feed(rollup(11UL, 20UL, dataSizeBytes = 400UL))).isNull()

    assertThat(
      calculator.checkAggregationTrigger(rollup(21UL, 30UL, dataSizeBytes = 400UL)),
    ).isEqualTo(dataLimitTrigger(1UL, 20UL))
  }

  @Test
  fun `reset starts a new aggregation`() {
    assertThat(feed(rollup(1UL, 10UL, dataSizeBytes = 900UL))).isNull()

    calculator.reset()

    assertThat(feed(rollup(11UL, 20UL, dataSizeBytes = 900UL))).isNull()
  }

  @Test
  fun `a single unit holding more data than the limit fails`() {
    assertThatThrownBy { calculator.checkAggregationTrigger(rollup(1UL, 10UL, dataSizeBytes = 1_001UL)) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessageContaining("unit holds more data than the aggregation data limit")
  }

  @Test
  fun `the limit must be positive`() {
    assertThatThrownBy { AggregationTriggerCalculatorByDataLimit<RollupToAggregate>(0UL) { it.dataSizeBytes } }
      .isInstanceOf(IllegalArgumentException::class.java)
  }
}
