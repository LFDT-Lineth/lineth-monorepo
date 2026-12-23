package linea.domain

import linea.clients.createRollupAggregationProofResponseV1
import linea.contract.l1.FinalizationDataV5
import linea.kotlin.encodeHex
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import kotlin.time.Instant

class DomainEqualityTest {
  @Test
  fun `BlobRecord equality includes expected shnarf`() {
    val record = createBlobRecord(startBlockNumber = 1UL, endBlockNumber = 1UL)
    val equalRecord = record.copy(
      blobHash = record.blobHash.copyOf(),
      expectedShnarf = record.expectedShnarf.copyOf(),
    )
    val differentRecord = record.copy(expectedShnarf = record.expectedShnarf.withFirstByteFlipped())

    assertThat(record).isEqualTo(equalRecord)
    assertThat(record.hashCode()).isEqualTo(equalRecord.hashCode())
    assertThat(record).isNotEqualTo(differentRecord)
  }

  @Test
  fun `RollupAggregationProofResponseV1 equality includes verifier hash`() {
    val response = createRollupAggregationProofResponseV1(startBlockNumber = 1UL, endBlockNumber = 10UL)
    val equalResponse = response.copy(verifierHash = response.verifierHash.copyOf())
    val differentResponse = response.copy(verifierHash = response.verifierHash.withFirstByteFlipped())

    assertThat(response).isEqualTo(equalResponse)
    assertThat(response.hashCode()).isEqualTo(equalResponse.hashCode())
    assertThat(response).isNotEqualTo(differentResponse)
  }

  @Test
  fun `FinalizationDataV5 equality includes verifier hash and aggregation program key`() {
    val data = finalizationDataV5()
    val equalData = data.copy(
      verifierHash = data.verifierHash.copyOf(),
      aggregationProgramKey = data.aggregationProgramKey.copyOf(),
    )

    assertThat(data).isEqualTo(equalData)
    assertThat(data.hashCode()).isEqualTo(equalData.hashCode())
    assertThat(data).isNotEqualTo(data.copy(verifierHash = data.verifierHash.withFirstByteFlipped()))
    assertThat(data).isNotEqualTo(
      data.copy(aggregationProgramKey = data.aggregationProgramKey.withFirstByteFlipped()),
    )
    assertThat(data.toString())
      .contains("verifierHash=${data.verifierHash.encodeHex()}")
      .contains("aggregationProgramKey=${data.aggregationProgramKey.encodeHex()}")
  }

  private fun finalizationDataV5() = FinalizationDataV5(
    aggregatedProof = ByteArray(64) { 0x01 },
    verifierHash = ByteArray(32) { 0x02 },
    parentBlockHash = ByteArray(32) { 0x03 },
    endBlockNumber = 20UL,
    lastFinalizedTimestamp = Instant.fromEpochSeconds(100),
    finalTimestamp = Instant.fromEpochSeconds(120),
    lastFinalizedL1RollingHashMessageNumber = 5UL,
    l1RollingHashMessageNumber = 9UL,
    l2MerkleTreesDepth = 5u,
    lastFinalizedForcedTransactionNumber = 3UL,
    finalForcedTransactionNumber = 4UL,
    finalBlockHash = ByteArray(32) { 0x04 },
    parentDataRollingHash = ByteArray(32) { 0x05 },
    endDataRollingHash = ByteArray(32) { 0x06 },
    parentDataTailTakeBytes = 0UL,
    finalDataTailDiscardBytes = 1000UL,
    aggregationProgramKey = ByteArray(32) { 0x07 },
    l2MerkleRoots = listOf(ByteArray(32) { 0x08 }),
    filteredAddresses = emptyList(),
    programKeys = listOf(ByteArray(32) { 0x09 }),
    l2MessagingBlocksOffsets = ByteArray(0),
  )

  private fun ByteArray.withFirstByteFlipped(): ByteArray =
    copyOf().also { it[0] = (it[0].toInt() xor 1).toByte() }
}
