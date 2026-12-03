package lineth.coordination.riscv.rollup

import linea.da.RollupResumePoint
import lineth.coordination.riscv.RiscvCutoverStatus
import lineth.da.DaStreamPosition
import lineth.persistence.FakeRiscvRollupsDao
import org.assertj.core.api.Assertions.assertThat
import org.assertj.core.api.Assertions.assertThatThrownBy
import org.junit.jupiter.api.Test

class RiscvFinalizedRollupResumePointProviderTest {
  private val rollupsDao = FakeRiscvRollupsDao()

  private fun resume(lastFinalizedBlock: ULong): RollupResumePoint =
    RiscvFinalizedRollupResumePointProvider(rollupsDao, RiscvCutoverStatus.RiscvBlockFinalized(lastFinalizedBlock))
      .getResumePoint().get()

  @Test
  fun `with no rows after the finalized block it resumes after the row ending at it`() {
    val anchor = rollupsDao.addRow(91UL, 100UL)

    assertThat(resume(100UL)).isEqualTo(RollupResumePoint(100UL, DaStreamPosition.fresh(anchor.dataRollingHash)))
  }

  @Test
  fun `rows following the finalized block are used without reading the row at it`() {
    rollupsDao.addRow(101UL, 110UL)
    val last = rollupsDao.addRow(111UL, 120UL)
    rollupsDao.addRow(131UL, 140UL) // after a gap

    assertThat(resume(100UL)).isEqualTo(RollupResumePoint(120UL, DaStreamPosition.fresh(last.dataRollingHash)))
  }

  @Test
  fun `a last row ending inside a blob resumes inside that shared blob`() {
    rollupsDao.addRow(91UL, 100UL)
    val last = rollupsDao.addRow(101UL, 110UL, finalSharedBlobCarryOverTailBytes = 500u)

    val lastBlob = last.blobsData.last()
    assertThat(resume(100UL)).isEqualTo(
      RollupResumePoint(
        110UL,
        DaStreamPosition(
          dataRollingHash = last.dataRollingHash,
          parentBlobDataRollingHash = lastBlob.parentDataRollingHash,
          sharedBlobCarryOverTailBytes = 500u,
          sharedBlob = lastBlob.blobBytes,
        ),
      ),
    )
  }

  @Test
  fun `a missing row at the finalized block is an error`() {
    assertThatThrownBy { resume(100UL) }
      .hasCauseInstanceOf(IllegalStateException::class.java)
      .hasMessageContaining("L1 finalized RISC-V block 100 but no rollup row ends at it")
  }
}
