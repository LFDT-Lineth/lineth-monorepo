package linea.ethapi.extensions

import linea.domain.toBlockParameter
import linea.ethapi.FakeEthApiClient
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test

class EthApiBlockClientExtensionsTest {
  private val ethApiClient = FakeEthApiClient().also { it.setLatestBlockTag(20UL) }

  @Test
  fun `blocks of a range are fetched in order with full transactions`() {
    val blocks = ethApiClient.ethGetBlocksByNumberRangeFullTxs(5UL, 8UL).get()

    assertThat(blocks.map { it.number }).containsExactly(5UL, 6UL, 7UL, 8UL)
    assertThat(blocks).containsExactlyElementsOf(
      (5UL..8UL).map {
        ethApiClient.ethGetBlockByNumberFullTxs(it.toBlockParameter()).get()
      },
    )
  }

  @Test
  fun `a single block range is fetched`() {
    assertThat(ethApiClient.ethGetBlocksByNumberRangeFullTxs(5UL, 5UL).get().map { it.number }).containsExactly(5UL)
  }

  @Test
  fun `an inverted range is rejected`() {
    assertThatThrownBy { ethApiClient.ethGetBlocksByNumberRangeFullTxs(8UL, 5UL) }
      .isInstanceOf(IllegalArgumentException::class.java)
      .hasMessage("invalid block range 8..5")
  }
}
