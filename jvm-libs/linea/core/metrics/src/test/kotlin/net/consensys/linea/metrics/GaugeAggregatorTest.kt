package net.consensys.linea.metrics

import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import java.util.concurrent.atomic.AtomicInteger

class GaugeAggregatorTest {

  @Test
  fun `should aggregate multiple counters`() {
    val counterA = AtomicInteger(1)
    val counterB = AtomicInteger(2)
    val aggregator = GaugeAggregator()

    aggregator.addReporter(counterA::get)
    aggregator.addReporter(counterB::get)

    assertThat(aggregator.get()).isEqualTo(3L)

    counterB.set(10)
    assertThat(aggregator.get()).isEqualTo(11L)
  }

  @Test
  fun `max reports the highest value`() {
    val blockNumberA = AtomicInteger(100)
    val blockNumberB = AtomicInteger(50)
    val aggregator = GaugeAggregator(GaugeAggregator.Combine.MAX)

    aggregator.addReporter(blockNumberA::get)
    aggregator.addReporter(blockNumberB::get)

    assertThat(aggregator.get()).isEqualTo(100L)

    blockNumberB.set(150)
    assertThat(aggregator.get()).isEqualTo(150L)
  }

  @Test
  fun `a single reporter's value passes through unchanged`() {
    val aggregator = GaugeAggregator()

    aggregator.addReporter { 0.25 }

    assertThat(aggregator.get()).isEqualTo(0.25)
  }

  @Test
  fun `no reporters report zero`() {
    assertThat(GaugeAggregator().get()).isEqualTo(0L)
    assertThat(GaugeAggregator(GaugeAggregator.Combine.MAX).get()).isEqualTo(0L)
  }
}
