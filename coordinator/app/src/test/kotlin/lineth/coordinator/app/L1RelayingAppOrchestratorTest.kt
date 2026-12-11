package lineth.coordinator.app

import linea.LongRunningService
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CompletableFuture
import java.util.concurrent.CopyOnWriteArrayList

class L1RelayingAppOrchestratorTest {
  private val events = CopyOnWriteArrayList<String>()

  private val cutoverCrossed = SafeFuture<Unit>()

  private inner class RecordingApp(private val name: String) : LongRunningService {
    override fun start(): CompletableFuture<Unit> = SafeFuture.completedFuture(Unit).thenApply {
      events.add("$name started")
    }
    override fun stop(): CompletableFuture<Unit> = SafeFuture.completedFuture(Unit).thenApply {
      events.add("$name stopped")
    }
  }

  private fun orchestrator(riscvCutoverConfigured: Boolean, riscvCutoverCrossed: Boolean) =
    L1RelayingAppOrchestrator(
      riscvCutoverConfigured = riscvCutoverConfigured,
      riscvCutoverCrossed = riscvCutoverCrossed,
      awaitRiscvCutoverCrossed = { cutoverCrossed },
      l1FeeHistoryCachingService = RecordingApp("fee-history-caching"),
      l1RelayingAppV1Factory = {
        events.add("v1 built")
        RecordingApp("v1")
      },
      l1RelayingAppV2Factory = {
        events.add("v2 built")
        RecordingApp("v2")
      },
    )

  @Test
  fun `runs V1 only without a RISC-V cutover`() {
    val orchestrator = orchestrator(riscvCutoverConfigured = false, riscvCutoverCrossed = false)

    orchestrator.start().get()
    cutoverCrossed.complete(Unit)
    orchestrator.stop().get()

    assertThat(events).containsExactly(
      "fee-history-caching started",
      "v1 built",
      "v1 started",
      "v1 stopped",
      "fee-history-caching stopped",
    )
  }

  @Test
  fun `runs V2 only when the cutover was crossed before startup`() {
    val orchestrator = orchestrator(riscvCutoverConfigured = true, riscvCutoverCrossed = true)

    orchestrator.start().get()
    orchestrator.stop().get()

    assertThat(events).containsExactly(
      "fee-history-caching started",
      "v2 built",
      "v2 started",
      "v2 stopped",
      "fee-history-caching stopped",
    )
  }

  @Test
  fun `switches from V1 to V2 once the cutover is crossed, never running both`() {
    val orchestrator = orchestrator(riscvCutoverConfigured = true, riscvCutoverCrossed = false)

    orchestrator.start().get()
    // started without waiting for the cutover
    assertThat(events).containsExactly("fee-history-caching started", "v1 built", "v1 started")

    // the fee history caching keeps running through the switch
    cutoverCrossed.complete(Unit)
    assertThat(events).containsExactly(
      "fee-history-caching started",
      "v1 built",
      "v1 started",
      "v1 stopped",
      "v2 built",
      "v2 started",
    )

    orchestrator.stop().get()
    assertThat(events.takeLast(2)).containsExactly("v2 stopped", "fee-history-caching stopped")
  }

  @Test
  fun `does not start V2 when stopped before the cutover is crossed`() {
    val orchestrator = orchestrator(riscvCutoverConfigured = true, riscvCutoverCrossed = false)

    orchestrator.start().get()
    orchestrator.stop().get()
    cutoverCrossed.complete(Unit)

    assertThat(events).containsExactly(
      "fee-history-caching started",
      "v1 built",
      "v1 started",
      "v1 stopped",
      "fee-history-caching stopped",
    )
  }

  @Test
  fun `keeps V1 running when waiting for the cutover fails`() {
    val orchestrator = orchestrator(riscvCutoverConfigured = true, riscvCutoverCrossed = false)

    orchestrator.start().get()
    cutoverCrossed.completeExceptionally(IllegalStateException("L2 unreachable"))

    assertThat(events).containsExactly("fee-history-caching started", "v1 built", "v1 started")
  }

  @Test
  fun `rejects a crossed cutover that is not configured`() {
    assertThatThrownBy { orchestrator(riscvCutoverConfigured = false, riscvCutoverCrossed = true) }
      .hasMessageContaining("cannot be crossed when none is configured")
  }
}
