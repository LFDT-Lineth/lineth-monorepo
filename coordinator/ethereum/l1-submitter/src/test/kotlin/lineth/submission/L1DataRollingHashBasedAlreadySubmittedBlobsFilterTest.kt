package lineth.submission

import linea.contract.l1.FakeLinethRollupSmartContractClientReadOnly
import linea.domain.createBlobData
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test

class L1DataRollingHashBasedAlreadySubmittedBlobsFilterTest {
  private val blobs = List(6) { createBlobData() }

  private fun filterWithSubmitted(vararg submittedIndexes: Int): L1DataRollingHashBasedAlreadySubmittedBlobsFilter {
    val contract = FakeLinethRollupSmartContractClientReadOnly()
    submittedIndexes.forEach { contract.storeDataRollingHash(blobs[it].dataRollingHash) }
    return L1DataRollingHashBasedAlreadySubmittedBlobsFilter(contract)
  }

  @Test
  fun `keeps all blobs when none is on L1`() {
    assertThat(filterWithSubmitted().invoke(blobs).get()).containsExactlyElementsOf(blobs)
  }

  @Test
  fun `filters out all blobs up to the last one found on L1`() {
    // b1 and b3 end transactions on L1: [b0, b1] and [b2, b3]
    assertThat(filterWithSubmitted(1, 3).invoke(blobs).get()).containsExactlyElementsOf(blobs.subList(4, 6))
  }

  @Test
  fun `returns no blob when the last one is on L1`() {
    assertThat(filterWithSubmitted(5).invoke(blobs).get()).isEmpty()
  }
}
