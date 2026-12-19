package linea.contract.l1

import linea.domain.BlobRecord
import linea.domain.ProofToFinalize
import linea.domain.gas.GasPriceCaps
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.atomic.AtomicLong

/**
 * [LinethSmartContractClient] whose reads come from [readOnlyClient]. It tracks a nonce, advanced by subclasses on each
 * submitted transaction, and an L1 block number, advanced on each [updateNonceAndReferenceBlockToLastL1Block].
 * Finalization is not supported.
 */
open class FakeLinethSmartContractClient(
  val readOnlyClient: FakeLinethRollupSmartContractClientReadOnly = FakeLinethRollupSmartContractClientReadOnly(),
) : LinethSmartContractClient,
  LinethSmartContractClientReadOnly by readOnlyClient,
  LinethSmartContractFinalizedStateProvider by readOnlyClient {
  protected val nonce = AtomicLong(0)
  private val l1BlockNumber = AtomicLong(0)

  override fun currentNonce(): ULong = nonce.get().toULong()

  override fun updateNonceAndReferenceBlockToLastL1Block(): SafeFuture<BlockAndNonce> =
    SafeFuture.completedFuture(
      BlockAndNonce(blockNumber = l1BlockNumber.incrementAndGet().toULong(), nonce = nonce.get().toULong()),
    )

  override fun finalizeBlocksRiscv(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String> = SafeFuture.failedFuture(UnsupportedOperationException("finalizeBlocks is not supported"))

  override fun finalizeBlocksAfterEthCall(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String> =
    SafeFuture.failedFuture(UnsupportedOperationException("finalizeBlocksAfterEthCall is not supported"))

  override fun finalizeBlocksRiscv(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
  ): SafeFuture<String> = SafeFuture.failedFuture(UnsupportedOperationException("finalizeBlocks is not supported"))
}
