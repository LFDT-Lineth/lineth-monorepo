package net.consensys.linea.metrics

import java.util.function.Supplier

/**
 * Util class to aggregate multiple counters/gauges into a single one.
 * Useful for gauges where the value needs to come from multiple sources.
 *
 * A single reporter's value passes through unchanged. Several are combined as longs, by [combine]: their sum, e.g. for
 * counts, or their max, e.g. for block numbers.
 *
 * Note: it was considered using a WeakHashMap to store the reporters,
 * but if the supplier is a lambda, it will be garbage collected and the value will be lost.
 * Reporters are expected to be long-lived objects for the whole application lifespan
 * so it should not be a problem.
 */
class GaugeAggregator(
  private val combine: Combine = Combine.SUM,
) : Supplier<Number> {
  enum class Combine {
    SUM,
    MAX,
  }

  private val reporters = mutableSetOf<Supplier<Number>>()

  @Synchronized
  fun addReporter(reporter: Supplier<Number>) {
    reporters.add(reporter)
  }

  @Synchronized
  override fun get(): Number {
    reporters.singleOrNull()?.let { return it.get() }
    val values = reporters.map { it.get().toLong() }
    return when (combine) {
      Combine.SUM -> values.sum()
      Combine.MAX -> values.maxOrNull() ?: 0L
    }
  }
}
