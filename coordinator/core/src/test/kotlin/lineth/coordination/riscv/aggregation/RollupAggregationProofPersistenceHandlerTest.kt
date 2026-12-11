package lineth.coordination.riscv.aggregation

import linea.clients.createRollupAggregationProofResponseV1
import linea.domain.AggregationV2
import linea.domain.BlockIntervalProofIndex
import lineth.persistence.FakeAggregationsRepositoryV2
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test
import kotlin.random.Random
import kotlin.time.Instant

class RollupAggregationProofPersistenceHandlerTest {
  private val repository = FakeAggregationsRepositoryV2()
  private val handler = RollupAggregationProofPersistenceHandler(repository)
  private val context = RollupAggregationProofPoller.ProofContext(
    proofIndex = BlockIntervalProofIndex(
      startBlockNumber = 11UL,
      endBlockNumber = 40UL,
      startBlockTimestamp = Instant.fromEpochSeconds(1_700_000_000),
      hash = Random.nextBytes(32),
    ),
    batchesCount = 7u,
  )

  @Test
  fun `a proof of the requested blocks is persisted as the requested aggregation`() {
    val proof = createRollupAggregationProofResponseV1(startBlockNumber = 11UL, endBlockNumber = 40UL)

    handler.acceptNewAggregationProof(proof, context).get()

    assertThat(repository.aggregations.values).containsExactly(
      AggregationV2(
        startBlockNumber = 11UL,
        endBlockNumber = 40UL,
        startBlockTimestamp = Instant.fromEpochSeconds(1_700_000_000),
        batchCount = 7UL,
        aggregationProof = proof,
      ),
    )
  }

  @Test
  fun `a proof ending at another block is rejected and not persisted`() {
    // dev-mock used to report end block 0
    val proof = createRollupAggregationProofResponseV1(startBlockNumber = 11UL, endBlockNumber = 0UL)

    assertThatThrownBy { handler.acceptNewAggregationProof(proof, context).get() }
      .hasMessageContaining("rollup aggregation proof does not cover the requested blocks")
      .hasMessageContaining("requested=[11..40]")
    assertThat(repository.aggregations).isEmpty()
  }

  @Test
  fun `a proof starting at another block is rejected and not persisted`() {
    val proof = createRollupAggregationProofResponseV1(startBlockNumber = 12UL, endBlockNumber = 40UL)

    assertThatThrownBy { handler.acceptNewAggregationProof(proof, context).get() }
      .hasMessageContaining("rollup aggregation proof does not cover the requested blocks")
    assertThat(repository.aggregations).isEmpty()
  }
}
