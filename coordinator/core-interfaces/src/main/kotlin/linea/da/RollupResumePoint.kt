package linea.da

import lineth.da.DaStream
import lineth.da.DaStreamPosition
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * Where the rollup stage resumes: the next rollup starts after [lastConflationEndBlock], and the [DaStream] opens at
 * [daPosition].
 */
data class RollupResumePoint(
  val lastConflationEndBlock: ULong,
  val daPosition: DaStreamPosition,
)

fun interface RollupResumePointProvider {
  fun getResumePoint(): SafeFuture<RollupResumePoint>
}
