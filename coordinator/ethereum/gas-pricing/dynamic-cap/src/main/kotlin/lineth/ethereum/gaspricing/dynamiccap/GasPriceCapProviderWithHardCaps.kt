package lineth.ethereum.gaspricing.dynamiccap

import linea.domain.gas.GasPriceCaps
import linea.kotlin.toBigDecimal
import linea.kotlin.toULong
import lineth.gaspricing.GasPriceCapProvider
import lineth.gaspricing.GasPriceCapProviderV2
import lineth.metrics.LineaMetricsCategory
import net.consensys.linea.metrics.MetricsFacade
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.atomic.AtomicReference
import kotlin.time.Instant

/**
 * @param gauges the gauges of the last coerced caps. Pass the same instance to the providers that take over from one
 * another, such as before and after the RISC-V switch: a gauge keeps the supplier it was first registered with, so a
 * provider registering its own gauges under the same names would never be reported.
 */
class GasPriceCapProviderWithHardCaps(
  config: Config,
  private val delegate: GasPriceCapProvider,
  metricsFacade: MetricsFacade,
  gauges: GasPriceCapsGauges = GasPriceCapsGauges.forConfig(config, metricsFacade),
) : GasPriceCapProvider {
  private val hardCaps = GasPriceHardCaps(config, gauges)

  override fun getGasPriceCaps(targetL2BlockNumber: Long): SafeFuture<GasPriceCaps?> =
    hardCaps.coerceAndTrack(delegate.getGasPriceCaps(targetL2BlockNumber))

  override fun getGasPriceCapsWithCoefficient(targetL2BlockNumber: Long): SafeFuture<GasPriceCaps?> =
    hardCaps.coerceAndTrack(delegate.getGasPriceCapsWithCoefficient(targetL2BlockNumber))

  data class Config(
    val maxPriorityFeePerGasCap: ULong,
    val maxFeePerGasCap: ULong,
    // null means no blob transactions (e.g. finalization): blob cap is forced to 0
    val maxFeePerBlobGasCap: ULong?,
    val capMultiplier: Double = 1.0,
    val metricsPrefix: String,
  )
}

/**
 * [GasPriceCapProviderWithHardCaps] for the timestamp-based [GasPriceCapProviderV2], used after the RISC-V cutover.
 * Pass it the [gauges] of the [GasPriceCapProviderWithHardCaps] it takes over from, for the gauges to follow its caps.
 */
class GasPriceCapProviderWithHardCapsV2(
  config: GasPriceCapProviderWithHardCaps.Config,
  private val delegate: GasPriceCapProviderV2,
  metricsFacade: MetricsFacade,
  gauges: GasPriceCapsGauges = GasPriceCapsGauges.forConfig(config, metricsFacade),
) : GasPriceCapProviderV2 {
  private val hardCaps = GasPriceHardCaps(config, gauges)

  override fun getGasPriceCaps(timestamp: Instant): SafeFuture<GasPriceCaps?> =
    hardCaps.coerceAndTrack(delegate.getGasPriceCaps(timestamp))

  override fun getGasPriceCapsWithCoefficient(timestamp: Instant): SafeFuture<GasPriceCaps?> =
    hardCaps.coerceAndTrack(delegate.getGasPriceCapsWithCoefficient(timestamp))
}

/**
 * Gauges of the last gas price caps, registered once under `<metricsPrefix>.maxpriorityfeepergascap`,
 * `.maxfeepergascap` and, [withBlobGasCap], `.maxfeeperblobgascap`.
 */
class GasPriceCapsGauges(
  metricsFacade: MetricsFacade,
  metricsPrefix: String,
  withBlobGasCap: Boolean,
) {
  private val lastGasPriceCaps: AtomicReference<GasPriceCaps?> = AtomicReference(null)

  init {
    metricsFacade.createGauge(
      category = LineaMetricsCategory.GAS_PRICE_CAP,
      name = "$metricsPrefix.maxpriorityfeepergascap",
      description = "Max priority fee per gas cap for $metricsPrefix on L1",
      measurementSupplier = { lastGasPriceCaps.get()?.maxPriorityFeePerGasCap?.toLong() ?: 0 },
    )
    metricsFacade.createGauge(
      category = LineaMetricsCategory.GAS_PRICE_CAP,
      name = "$metricsPrefix.maxfeepergascap",
      description = "Max fee per gas cap for $metricsPrefix on L1",
      measurementSupplier = { lastGasPriceCaps.get()?.maxFeePerGasCap?.toLong() ?: 0 },
    )
    if (withBlobGasCap) {
      metricsFacade.createGauge(
        category = LineaMetricsCategory.GAS_PRICE_CAP,
        name = "$metricsPrefix.maxfeeperblobgascap",
        description = "Max fee per blob gas cap for $metricsPrefix on L1",
        measurementSupplier = { lastGasPriceCaps.get()?.maxFeePerBlobGasCap?.toLong() ?: 0 },
      )
    }
  }

  fun record(caps: GasPriceCaps?) {
    lastGasPriceCaps.set(caps)
  }

  companion object {
    /** The gauges for [config]'s metrics prefix, with the blob gas cap gauge when [config] caps the blob gas fee. */
    fun forConfig(config: GasPriceCapProviderWithHardCaps.Config, metricsFacade: MetricsFacade): GasPriceCapsGauges =
      GasPriceCapsGauges(
        metricsFacade = metricsFacade,
        metricsPrefix = config.metricsPrefix,
        withBlobGasCap = config.maxFeePerBlobGasCap != null,
      )
  }
}

/** Coerces gas price caps to the configured hard caps, and records the last coerced caps in [gauges]. */
private class GasPriceHardCaps(
  private val config: GasPriceCapProviderWithHardCaps.Config,
  private val gauges: GasPriceCapsGauges,
) {
  init {
    require(config.capMultiplier >= 0.0) {
      "capMultiplier must be no less than 0. Value=${config.capMultiplier}"
    }
  }

  // If the value after coercion is 0, fall back to the hard cap so transactions are never priced out.
  private fun ULong.coerceWithFallback(cap: ULong): ULong =
    coerceAtMost(cap).let { if (it == 0uL) cap else it }

  private fun effectiveCap(base: ULong): ULong =
    (base.toBigDecimal() * config.capMultiplier.toBigDecimal()).toULong()

  private fun coerce(caps: GasPriceCaps): GasPriceCaps {
    val priorityCap = effectiveCap(config.maxPriorityFeePerGasCap)
    val feeCap = effectiveCap(config.maxFeePerGasCap)

    val priority = caps.maxPriorityFeePerGasCap.coerceWithFallback(priorityCap)
    val fee = (caps.maxBaseFeePerGasCap?.let { it + priority } ?: caps.maxFeePerGasCap)
      .coerceWithFallback(feeCap)
    val blobFee = config.maxFeePerBlobGasCap
      ?.let { hardCap -> caps.maxFeePerBlobGasCap.coerceWithFallback(hardCap) }
      ?: 0uL

    return GasPriceCaps(
      maxPriorityFeePerGasCap = priority,
      maxFeePerGasCap = fee,
      maxFeePerBlobGasCap = blobFee,
    )
  }

  fun coerceAndTrack(caps: SafeFuture<GasPriceCaps?>): SafeFuture<GasPriceCaps?> =
    caps.thenApply { it?.let(::coerce) }.thenPeek(gauges::record)
}
