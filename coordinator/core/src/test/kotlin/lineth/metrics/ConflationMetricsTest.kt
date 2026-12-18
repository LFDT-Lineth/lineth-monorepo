package lineth.metrics

import io.micrometer.core.instrument.simple.SimpleMeterRegistry
import net.consensys.linea.metrics.micrometer.MicrometerMetricsFacade
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.BeforeEach
import org.junit.jupiter.api.Test
import java.lang.reflect.Modifier
import java.util.concurrent.atomic.AtomicLong

class ConflationMetricsTest {
  private lateinit var meterRegistry: SimpleMeterRegistry
  private lateinit var conflationMetrics: ConflationMetrics

  @BeforeEach
  fun setUp() {
    meterRegistry = SimpleMeterRegistry()
    conflationMetrics = ConflationMetrics(MicrometerMetricsFacade(meterRegistry, "linea"))
  }

  private fun publishedNames(): Set<String> = meterRegistry.meters.map { it.id.name }.toSet()

  /** Reads every metric property, through the groups, so each one registers. */
  private fun readAll(group: Any) {
    group.javaClass.declaredMethods
      .filter { Modifier.isPublic(it.modifiers) && it.parameterCount == 0 && it.name.startsWith("get") }
      .forEach { getter ->
        val value = getter.invoke(group)
        if (value.javaClass.enclosingClass == ConflationMetrics::class.java) readAll(value)
      }
  }

  @Test
  fun `publishes the conflation metrics under their names`() {
    readAll(conflationMetrics)
    conflationMetrics.conflation.overflowEvm("ADD")

    assertThat(publishedNames()).containsExactlyInAnyOrder(
      "linea.conflation.blocks.imported",
      "linea.conflation.blocks.size",
      "linea.conflation.inprogress.blocks",
      "linea.conflation.queue.size",
      "linea.conflation.last.block.number",
      "linea.conflation.counter",
      "linea.conflation.overflow.evm",
      "linea.batch.prover.pendingproofs",
      "linea.batch.proven.highest.block.number",
      "linea.batch.proven.highest.consecutive.block.number",
      "linea.batch.gas",
      "linea.batch.compressed.data.size",
      "linea.batch.uncompressed.data.size",
      "linea.batch.avg.compressed.tx.data.size",
      "linea.batch.avg.uncompressed.tx.data.size",
      "linea.blob.counter",
      "linea.blob.flushed",
      "linea.blob.blocks.size",
      "linea.blob.batches.size",
      "linea.blob.gas",
      "linea.blob.compressed.data.size",
      "linea.blob.uncompressed.data.size",
      "linea.blob.compression.queue.size",
      "linea.blob.prover.pendingproofs",
      "linea.blob.proven.highest.block.number",
      "linea.blob.proven.highest.consecutive.block.number",
      "linea.blob.unproven.highest.block.number",
      "linea.rollup.prover.pendingproofs",
      "linea.rollup.counter",
      "linea.rollup.blocks.size",
      "linea.rollup.batches.size",
      "linea.rollup.gas",
      "linea.rollup.uncompressed.data.size",
      "linea.rollup.compressed.data.size",
      "linea.rollup.queue.size",
      "linea.rollup.highest.block.number",
      "linea.rollup.proven.highest.block.number",
      "linea.rollup.proven.highest.consecutive.block.number",
      "linea.aggregation.prover.pendingproofs",
      "linea.aggregation.calculator.batches.accepted",
      "linea.aggregation.proofs.ready",
      "linea.aggregation.batches.ready",
      "linea.aggregation.blocks.size",
      "linea.aggregation.batches.size",
      "linea.aggregation.blobs.size",
      "linea.aggregation.proven.highest.block.number",
      "linea.aggregation.proven.highest.consecutive.block.number",
      "linea.aggregation.calculator.blobs.accepted",
      "linea.aggregation.blobs.ready",
      "linea.aggregation.calculator.rollups.accepted",
      "linea.aggregation.rollups.ready",
    )
  }

  @Test
  fun `a metric is published only once read`() {
    assertThat(publishedNames()).isEmpty()

    conflationMetrics.batch.proverPendingProofs.addReporter { 1 }

    assertThat(publishedNames()).containsExactly("linea.batch.prover.pendingproofs")
  }

  @Test
  fun `a gauge reported by both apps sums their values`() {
    conflationMetrics.batch.proverPendingProofs.addReporter { 3 }
    conflationMetrics.batch.proverPendingProofs.addReporter { 4 }

    assertThat(meterRegistry.get("linea.batch.prover.pendingproofs").gauge().value()).isEqualTo(7.0)
  }

  @Test
  fun `a block number gauge reported by both apps takes the highest`() {
    val preRiscvLastBlock = AtomicLong(100)
    val riscvLastBlock = AtomicLong(0)
    conflationMetrics.conflation.lastBlockNumber.addReporter(preRiscvLastBlock::get)
    conflationMetrics.conflation.lastBlockNumber.addReporter(riscvLastBlock::get)

    assertThat(meterRegistry.get("linea.conflation.last.block.number").gauge().value()).isEqualTo(100.0)

    riscvLastBlock.set(150)
    assertThat(meterRegistry.get("linea.conflation.last.block.number").gauge().value()).isEqualTo(150.0)
  }

  @Test
  fun `each traces counter module overflow counter is described with its module`() {
    conflationMetrics.conflation.overflowEvm("ADD").increment()
    conflationMetrics.conflation.overflowEvm("MUL").increment()

    val addCounter = meterRegistry.get("linea.conflation.overflow.evm").tag("module", "ADD").counter()
    val mulCounter = meterRegistry.get("linea.conflation.overflow.evm").tag("module", "MUL").counter()
    assertThat(addCounter.id.description).isEqualTo("Number of times ADD traces counter has overflown")
    assertThat(mulCounter.id.description).isEqualTo("Number of times MUL traces counter has overflown")
    assertThat(addCounter.count()).isEqualTo(1.0)
  }

  @Test
  fun `a counter recorded by both apps is one counter`() {
    conflationMetrics.aggregation.calculatorBatchesAccepted.increment(2.0)
    conflationMetrics.aggregation.calculatorBatchesAccepted.increment(3.0)

    assertThat(meterRegistry.get("linea.aggregation.calculator.batches.accepted").counter().count()).isEqualTo(5.0)
  }
}
