package linea.contract.l1

import linea.domain.BlobRecord
import linea.domain.BlockParameter
import linea.domain.gas.GasPriceCaps
import linea.kotlin.encodeHex
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.util.concurrent.CopyOnWriteArrayList
import kotlin.random.Random

/**
 * [LinethValidiumSmartContractClient] for V3 data rolling hash submission, whose reads come from [readOnlyClient].
 * [acceptDataRollingHash] records each call and, unless it is only an eth_call, stores the stored data rolling hash in
 * [readOnlyClient] and increments the nonce, as the contract does. Other writes are not supported.
 */
class FakeLineaValidiumSmartContractClient(
  readOnlyClient: FakeLinethRollupSmartContractClientReadOnly = FakeLinethRollupSmartContractClientReadOnly(),
  @Volatile
  var contractVersion: LinethValidiumContractVersion = LinethValidiumContractVersion.V3,
) : FakeLineaSmartContractClient(readOnlyClient), LinethValidiumSmartContractClient {
  data class AcceptDataRollingHashCall(
    val parentDataRollingHash: ByteArray,
    val storedDataRollingHash: ByteArray,
    val gasPriceCaps: GasPriceCaps?,
    val nonce: ULong,
    val isEthCall: Boolean,
  ) {
    override fun equals(other: Any?): Boolean {
      if (this === other) return true
      if (javaClass != other?.javaClass) return false

      other as AcceptDataRollingHashCall

      if (!parentDataRollingHash.contentEquals(other.parentDataRollingHash)) return false
      if (!storedDataRollingHash.contentEquals(other.storedDataRollingHash)) return false
      if (gasPriceCaps != other.gasPriceCaps) return false
      if (nonce != other.nonce) return false
      if (isEthCall != other.isEthCall) return false

      return true
    }

    override fun hashCode(): Int {
      var result = parentDataRollingHash.contentHashCode()
      result = 31 * result + storedDataRollingHash.contentHashCode()
      result = 31 * result + (gasPriceCaps?.hashCode() ?: 0)
      result = 31 * result + nonce.hashCode()
      result = 31 * result + isEthCall.hashCode()
      return result
    }
  }

  val acceptDataRollingHashCalls: MutableList<AcceptDataRollingHashCall> = CopyOnWriteArrayList()

  /** Data rolling hash ranges sent as transactions, in order. */
  val submittedCalls: List<AcceptDataRollingHashCall>
    get() = acceptDataRollingHashCalls.filterNot { it.isEthCall }

  /** Data rolling hash ranges sent as eth_calls only, in order. */
  val ethCalledCalls: List<AcceptDataRollingHashCall>
    get() = acceptDataRollingHashCalls.filter { it.isEthCall }

  override fun getVersion(blockParameter: BlockParameter): SafeFuture<LinethValidiumContractVersion> =
    SafeFuture.completedFuture(contractVersion)

  /** Returns the transaction hash, or null for an eth_call. */
  @Synchronized
  override fun acceptDataRollingHash(
    parentDataRollingHash: ByteArray,
    storedDataRollingHash: ByteArray,
    gasPriceCaps: GasPriceCaps?,
    isEthCall: Boolean,
  ): SafeFuture<String?> {
    acceptDataRollingHashCalls += AcceptDataRollingHashCall(
      parentDataRollingHash = parentDataRollingHash,
      storedDataRollingHash = storedDataRollingHash,
      gasPriceCaps = gasPriceCaps,
      nonce = currentNonce(),
      isEthCall = isEthCall,
    )
    if (isEthCall) {
      return SafeFuture.completedFuture(null)
    }
    readOnlyClient.storeDataRollingHash(storedDataRollingHash)
    nonce.incrementAndGet()
    return SafeFuture.completedFuture(Random.nextBytes(32).encodeHex())
  }

  override fun acceptShnarfDataEthCall(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String?> =
    SafeFuture.failedFuture(UnsupportedOperationException("acceptShnarfDataEthCall is not supported"))

  override fun acceptShnarfData(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String> =
    SafeFuture.failedFuture(UnsupportedOperationException("acceptShnarfData is not supported"))

  override fun finalizeBlocksRiscv(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
  ): SafeFuture<String> = SafeFuture.failedFuture(UnsupportedOperationException("finalizeBlocksV9 is not supported"))
}
