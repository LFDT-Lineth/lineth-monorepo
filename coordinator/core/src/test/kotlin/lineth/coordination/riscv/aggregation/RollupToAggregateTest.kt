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
      createBlobData(parentDataRollingHash, middleDataRollingHash, blobBytes = Random.nextBytes(1_000)),
      createBlobData(middleDataRollingHash, dataRollingHash, blobBytes = Random.nextBytes(2_500)),
    ),
  )

  @Test
  fun `a rollup record becomes a unit of one proof whose data is its blobs' bytes`() {
    val rollup = record.toRollupToAggregate()

    assertThat(rollup).isEqualTo(
      RollupToAggregate(
        startBlockNumber = 11UL,
        endBlockNumber = 20UL,
        startBlockTimestamp = record.startBlockTimestamp,
        endBlockTimestamp = record.endBlockTimestamp,
        batchesCount = 4u,
        proofHash = record.proofHash,
        dataSizeBytes = 3_500UL,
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
