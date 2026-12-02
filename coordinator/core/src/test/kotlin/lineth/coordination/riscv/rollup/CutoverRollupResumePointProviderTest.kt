package lineth.coordination.riscv.rollup

import linea.da.RollupResumePoint
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.da.DaStreamPosition
import lineth.persistence.FakeRiscvRollupsDao
import org.assertj.core.api.Assertions.assertThat
import org.junit.jupiter.api.Test
import tech.pegasys.teku.infrastructure.async.SafeFuture

class CutoverRollupResumePointProviderTest {
  private val genesisDataRollingHash = ByteArray(32) { 0x11 }
  private val rollupsDao = FakeRiscvRollupsDao()
  private var genesisRequests = 0

  private fun resume(lastPreRiscvBlock: ULong): RollupResumePoint =
    CutoverRollupResumePointProvider(
      rollupsDao = rollupsDao,
      cutover = RiscvCutoverStatus.LastPreRiscvBlockFinalized(lastPreRiscvBlock),
      genesisDataRollingHashProvider = {
        genesisRequests++
        SafeFuture.completedFuture(genesisDataRollingHash)
      },
    ).getResumePoint().get()

  @Test
  fun `with no rows it resumes after the last pre-RISC-V block from its genesis data rolling hash`() {
    assertThat(resume(99UL)).isEqualTo(RollupResumePoint(99UL, DaStreamPosition.fresh(genesisDataRollingHash)))
    assertThat(genesisRequests).isEqualTo(1)
  }

  @Test
  fun `it resumes after the rows that follow the last pre-RISC-V block, up to the first gap`() {
    rollupsDao.addRow(100UL, 110UL)
    val last = rollupsDao.addRow(111UL, 120UL)
    rollupsDao.addRow(131UL, 140UL) // after a gap

    assertThat(resume(99UL)).isEqualTo(RollupResumePoint(120UL, DaStreamPosition.fresh(last.dataRollingHash)))
    assertThat(genesisRequests).isZero()
  }

  @Test
  fun `a chain that is RISC-V from genesis resumes after the genesis block`() {
    assertThat(resume(0UL)).isEqualTo(RollupResumePoint(0UL, DaStreamPosition.fresh(genesisDataRollingHash)))

    val last = rollupsDao.addRow(1UL, 10UL)
    assertThat(resume(0UL)).isEqualTo(RollupResumePoint(10UL, DaStreamPosition.fresh(last.dataRollingHash)))
  }
}
