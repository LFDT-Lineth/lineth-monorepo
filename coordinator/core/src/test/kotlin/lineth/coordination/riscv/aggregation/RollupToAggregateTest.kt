package lineth.coordination.riscv.aggregation

import linea.domain.BlockIntervalProofIndex
import linea.domain.createBlobData
import linea.domain.createRiscvRollupRecord
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import kotlin.random.Random

class RollupToAggregateTest {
  private val parentDataRollingHash = Random.nextBytes(32)
  private val middleDataRollingHash = Random.nextBytes(32)
  private val dataRollingHash = Random.nextBytes(32)
  private val record = createRiscvRollupRecord(
    startBlockNumber = 11UL,
    endBlockNumber = 20UL,
    totalBatchesCount = 4u,
    parentDataRollingHash = parentDataRollingHash,
    dataRollingHash = dataRollingHash,
    blobsData = listOf(
      createBlobData(parentDataRollingHash, middleDataRollingHash),
      createBlobData(middleDataRollingHash, dataRollingHash),
    ),
  )

  @Test
  fun `a rollup record becomes a unit of one proof`() {
    val rollup = record.toRollupToAggregate()

    assertThat(rollup).isEqualTo(
      RollupToAggregate(
        startBlockNumber = 11UL,
        endBlockNumber = 20UL,
        startBlockTimestamp = record.startBlockTimestamp,
        endBlockTimestamp = record.endBlockTimestamp,
        batchesCount = 4u,
        proofHash = record.proofHash,
      ),
    )
    assertThat(rollup.proofsCount).isEqualTo(1u)
  }

  @Test
  fun `its proof index names the rollup proof`() {
    assertThat(record.toRollupToAggregate().toProofIndex()).isEqualTo(
      BlockIntervalProofIndex(
        startBlockNumber = 11UL,
        endBlockNumber = 20UL,
        startBlockTimestamp = record.startBlockTimestamp,
        hash = record.proofHash,
      ),
    )
  }
}
