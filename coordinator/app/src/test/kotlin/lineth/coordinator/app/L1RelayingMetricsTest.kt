package lineth.coordinator.app

import io.micrometer.core.instrument.Gauge
import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import linea.domain.gas.GasPriceCaps
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderForDataSubmission
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderForFinalization
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderWithHardCaps
import lineth.ethereum.gaspricing.dynamiccap.GasPriceCapProviderWithHardCapsV2
import lineth.gaspricing.GasPriceCapProvider
import lineth.gaspricing.GasPriceCapProviderV2
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Instant

class L1RelayingMetricsTest {
  private val registry = SimpleMeterRegistry()
  private val metricsFacade = MicrometerMetricsFacade(registry, "linea")
  private val relayingMetrics = L1RelayingMetrics(metricsFacade, lastFinalizedBlock = 0UL)

  private val hardCap = 1_000_000UL

  private fun caps(value: ULong) = GasPriceCaps(
    maxPriorityFeePerGasCap = value,
    maxFeePerGasCap = value,
    maxFeePerBlobGasCap = value,
  )

  private fun v1Delegate(caps: GasPriceCaps) = object : GasPriceCapProvider {
    override fun getGasPriceCaps(targetL2BlockNumber: Long) = SafeFuture.completedFuture<GasPriceCaps?>(caps)
    override fun getGasPriceCapsWithCoefficient(targetL2BlockNumber: Long) =
      SafeFuture.completedFuture<GasPriceCaps?>(caps)
  }

  private fun v2Delegate(caps: GasPriceCaps) = object : GasPriceCapProviderV2 {
    override fun getGasPriceCaps(timestamp: Instant) = SafeFuture.completedFuture<GasPriceCaps?>(caps)
    override fun getGasPriceCapsWithCoefficient(timestamp: Instant) = SafeFuture.completedFuture<GasPriceCaps?>(caps)
  }

  private fun v2HardCapsConfig(metricsPrefix: String, maxFeePerBlobGasCap: ULong?) =
    GasPriceCapProviderWithHardCaps.Config(
      maxPriorityFeePerGasCap = hardCap,
      maxFeePerGasCap = hardCap,
      maxFeePerBlobGasCap = maxFeePerBlobGasCap,
      metricsPrefix = metricsPrefix,
    )

  private fun gaugeValue(name: String): Double {
    val gauges = registry.meters.filterIsInstance<Gauge>().filter { it.id.name.endsWith(".$name") }
    assertThat(gauges).describedAs("gauges named $name").hasSize(1)
    return gauges.single().value()
  }

  @Test
  fun `gas price cap gauges follow V2's caps after the switch from V1`() {
    val v1DataSubmission = GasPriceCapProviderForDataSubmission(
      config = GasPriceCapProviderForDataSubmission.Config(hardCap, hardCap, hardCap),
      gasPriceCapProvider = v1Delegate(caps(100UL)),
      metricsFacade = metricsFacade,
      gauges = relayingMetrics.blobSubmissionGasPriceCapsGauges,
    )
    val v1Finalization = GasPriceCapProviderForFinalization(
      config = GasPriceCapProviderForFinalization.Config(hardCap, hardCap),
      gasPriceCapProvider = v1Delegate(caps(200UL)),
      metricsFacade = metricsFacade,
      gauges = relayingMetrics.finalizationGasPriceCapsGauges,
    )
    v1DataSubmission.getGasPriceCaps(1L).get()
    v1Finalization.getGasPriceCaps(1L).get()
    assertThat(gaugeValue("l1.blobsubmission.maxfeepergascap")).isEqualTo(100.0)
    assertThat(gaugeValue("l1.blobsubmission.maxfeeperblobgascap")).isEqualTo(100.0)
    assertThat(gaugeValue("l1.finalization.maxfeepergascap")).isEqualTo(200.0)

    // the switch: V2's providers are built with the same gauges, while V1's stay referenced by the registry
    val v2DataSubmission = GasPriceCapProviderWithHardCapsV2(
      config = v2HardCapsConfig("l1.blobsubmission", maxFeePerBlobGasCap = hardCap),
      delegate = v2Delegate(caps(300UL)),
      metricsFacade = metricsFacade,
      gauges = relayingMetrics.blobSubmissionGasPriceCapsGauges,
    )
    val v2Finalization = GasPriceCapProviderWithHardCapsV2(
      config = v2HardCapsConfig("l1.finalization", maxFeePerBlobGasCap = null),
      delegate = v2Delegate(caps(400UL)),
      metricsFacade = metricsFacade,
      gauges = relayingMetrics.finalizationGasPriceCapsGauges,
    )
    v2DataSubmission.getGasPriceCaps(Instant.fromEpochSeconds(0)).get()
    v2Finalization.getGasPriceCaps(Instant.fromEpochSeconds(0)).get()

    assertThat(gaugeValue("l1.blobsubmission.maxpriorityfeepergascap")).isEqualTo(300.0)
    assertThat(gaugeValue("l1.blobsubmission.maxfeepergascap")).isEqualTo(300.0)
    assertThat(gaugeValue("l1.blobsubmission.maxfeeperblobgascap")).isEqualTo(300.0)
    assertThat(gaugeValue("l1.finalization.maxpriorityfeepergascap")).isEqualTo(400.0)
    assertThat(gaugeValue("l1.finalization.maxfeepergascap")).isEqualTo(400.0)
    assertThat(registry.meters.map { it.id.name }).noneMatch { it.endsWith("l1.finalization.maxfeeperblobgascap") }
  }

  @Test
  fun `registers no gas price cap gauge until an app uses them`() {
    assertThat(registry.meters.map { it.id.name }).noneMatch { it.endsWith("maxfeepergascap") }
    assertThat(registry.meters.map { it.id.name }).noneMatch { it.endsWith("maxpriorityfeepergascap") }
    assertThat(registry.meters.map { it.id.name }).noneMatch { it.endsWith("maxfeeperblobgascap") }
  }
}
