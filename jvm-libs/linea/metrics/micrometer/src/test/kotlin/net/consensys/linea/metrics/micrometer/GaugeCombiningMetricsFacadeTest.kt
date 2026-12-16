package net.consensys.linea.metrics.micrometer

import io.micrometer.core.instrument.MeterRegistry
import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import net.consensys.linea.metrics.GaugeCombiningMetricsFacade
import net.consensys.linea.metrics.MetricsCategory
import net.consensys.linea.metrics.Tag
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test

class GaugeCombiningMetricsFacadeTest {
  private lateinit var meterRegistry: MeterRegistry
  private lateinit var metricsFacade: GaugeCombiningMetricsFacade

  enum class TestCategory : MetricsCategory {
    TEST_CATEGORY,
  }

  @BeforeEach
  fun beforeEach() {
    meterRegistry = SimpleMeterRegistry()
    metricsFacade = GaugeCombiningMetricsFacade(
      delegate = MicrometerMetricsFacade(meterRegistry, metricsPrefix = "test"),
      combineWithMax = { _, name -> name.endsWith("block.number") },
    )
  }

  private fun gauge(name: String, value: () -> Number, tags: List<Tag> = emptyList()) =
    metricsFacade.createGauge(TestCategory.TEST_CATEGORY, name, "description", value, tags)

  private fun gaugeValue(name: String): Double = meterRegistry.get("test.test.category.$name").gauge().value()

  @Test
  fun `a gauge registered once reports its supplier's value unchanged`() {
    gauge("ratio", { 0.25 })

    assertThat(gaugeValue("ratio")).isEqualTo(0.25)
  }

  @Test
  fun `a gauge registered twice reports the sum of both suppliers`() {
    var first = 2
    gauge("queue.size", { first })
    gauge("queue.size", { 3 })

    assertThat(meterRegistry.find("test.test.category.queue.size").gauges()).hasSize(1)
    assertThat(gaugeValue("queue.size")).isEqualTo(5.0)
    first = 10
    assertThat(gaugeValue("queue.size")).isEqualTo(13.0)
  }

  @Test
  fun `a gauge picked for max reports the highest value`() {
    gauge("last.block.number", { 100 })
    gauge("last.block.number", { 250 })

    assertThat(gaugeValue("last.block.number")).isEqualTo(250.0)
  }

  @Test
  fun `gauges with different tags stay separate`() {
    gauge("queue.size", { 1 }, listOf(Tag("stage", "a")))
    gauge("queue.size", { 2 }, listOf(Tag("stage", "b")))

    assertThat(meterRegistry.get("test.test.category.queue.size").tag("stage", "a").gauge().value()).isEqualTo(1.0)
    assertThat(meterRegistry.get("test.test.category.queue.size").tag("stage", "b").gauge().value()).isEqualTo(2.0)
  }

  @Test
  fun `counters pass through to the delegate`() {
    metricsFacade.createCounter(TestCategory.TEST_CATEGORY, "counter", "description").increment()
    metricsFacade.createCounter(TestCategory.TEST_CATEGORY, "counter", "description").increment()

    assertThat(meterRegistry.get("test.test.category.counter").counter().count()).isEqualTo(2.0)
  }
}
