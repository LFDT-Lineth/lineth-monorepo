package net.consensys.linea.metrics

import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.CopyOnWriteArrayList
import java.util.function.Supplier

/**
 * A [MetricsFacade] that combines gauges registered more than once under the same category, name and tags, instead of
 * keeping only the first one: a registry such as Micrometer silently ignores a second gauge with the same id.
 *
 * The first registration creates one gauge on [delegate]; later ones add their supplier to it. A gauge with a single
 * supplier reports that supplier's value unchanged. With several, it reports the max of their values when
 * [combineWithMax] is true for it, e.g. block numbers, and their sum otherwise, e.g. counts. Combined values are longs,
 * as in `GaugeAggregator`.
 *
 * Counters, histograms and timers pass through: registries already share those between registrations.
 */
class GaugeCombiningMetricsFacade(
  private val delegate: MetricsFacade,
  private val combineWithMax: (category: MetricsCategory, name: String) -> Boolean,
) : MetricsFacade by delegate {
  private data class GaugeId(val category: String, val name: String, val tags: List<Tag>)

  private class CombinedGauge(private val max: Boolean) : Supplier<Number> {
    private val suppliers = CopyOnWriteArrayList<Supplier<Number>>()

    fun add(supplier: Supplier<Number>) {
      suppliers.add(supplier)
    }

    override fun get(): Number {
      suppliers.singleOrNull()?.let { return it.get() }
      val values = suppliers.map { it.get().toLong() }
      return if (max) values.maxOrNull() ?: 0L else values.sum()
    }
  }

  private val gauges = ConcurrentHashMap<GaugeId, CombinedGauge>()

  override fun createGauge(
    category: MetricsCategory,
    name: String,
    description: String,
    measurementSupplier: Supplier<Number>,
    tags: List<Tag>,
  ) {
    gauges.computeIfAbsent(GaugeId(category.name, name, tags)) {
      CombinedGauge(max = combineWithMax(category, name))
        .also { delegate.createGauge(category, name, description, it, tags) }
    }.add(measurementSupplier)
  }
}
