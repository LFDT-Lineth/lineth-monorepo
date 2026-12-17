package linea.contract.l1

import linea.domain.BlockParameter
import tech.pegasys.teku.infrastructure.async.SafeFuture
import kotlin.time.Duration
import kotlin.time.Instant

enum class LinethRollupContractVersion : Comparable<LinethRollupContractVersion> {
  V6, // more efficient data submission and new events for state recovery
  V7, // Native Yield (no practical changes for the coordinator)
  V8, // Forced Transactions
  V9, // RISCV
  ;

  companion object {
    val latest: LinethRollupContractVersion = entries.last()
  }
}

enum class LineaValidiumContractVersion : Comparable<LineaValidiumContractVersion> {
  V1,
  V2, // forced transactions + address filter (FinalizationDataV4)
  V3, // RISCV
  ;

  companion object {
    val latest: LineaValidiumContractVersion = entries.last()
  }
}

interface LineaSmartContractClientReadOnly {

  fun getAddress(): String

  /**
   * Get the current L2 block number
   */
  fun finalizedL2BlockNumber(blockParameter: BlockParameter = BlockParameter.Tag.LATEST): SafeFuture<ULong>

  fun getMessageRollingHash(
    blockParameter: BlockParameter = BlockParameter.Tag.LATEST,
    messageNumber: Long,
  ): SafeFuture<ByteArray>

  /**
   * Checks if a blob's shnarf is already present in the smart contract
   * It meant blob was sent to l1 and accepted by the smart contract.
   * Note: snarf in the future may be cleanned up after finalization.
   */
  fun isBlobShnarfPresent(
    blockParameter: BlockParameter = BlockParameter.Tag.LATEST,
    shnarf: ByteArray,
  ): SafeFuture<Boolean>

  /**
   * Gets Type 2 StateRootHash for a Lineth block.
   * The [lineaL2BlockNumber] parameter name is kept for backwards compatibility.
   */
  fun blockStateRootHash(blockParameter: BlockParameter, lineaL2BlockNumber: ULong): SafeFuture<ByteArray>

  /**
   * Data rolling hash of the last finalized block, the parent the next finalization must continue from. Before V9 it is
   * the finalized shnarf; the V9 upgrade carries that shnarf over as the data rolling hash, and RISC-V finalizations
   * advance it.
   */
  fun currentDataRollingHash(blockParameter: BlockParameter): SafeFuture<ByteArray>

  /**
   * Checks if a blob's data rolling hash is already present in the smart contract
   * It meant blob was sent to l1 and accepted by the smart contract.
   */
  fun dataRollingHashExists(
    blockParameter: BlockParameter = BlockParameter.Tag.LATEST,
    dataRollingHash: ByteArray,
  ): SafeFuture<Boolean>
}

interface LinethRollupSmartContractClientReadOnly :
  LineaSmartContractClientReadOnly,
  ContractVersionProvider<LinethRollupContractVersion>

data class LinethRollupFinalizedState(
  val blockNumber: ULong,
  val blockTimestamp: Instant,
  val messageNumber: ULong,
  val forcedTransactionNumber: ULong,
)

interface LinethRollupSmartContractClientReadOnlyFinalizedStateProvider {
  /**
   * Provides the latest finalized state, as of [blockParameter]. Every field is read at the same L1 block.
   * The contract version used is the one at [blockParameter], not necessarily the latest one.
   * - V8: relies on the `FinalizedStateUpdated` event of the last finalized block.
   * - V9: reads the contract storage, which also holds the genesis state on a fresh deployment.
   *
   * @throws UnsupportedOperationException when the contract is V6 or V7, or, on V8, when the 1st event was not
   * emitted yet
   */
  fun getLatestFinalizedState(
    blockParameter: BlockParameter = BlockParameter.Tag.LATEST,
  ): SafeFuture<LinethRollupFinalizedState>
}

interface LineaValidiumSmartContractClientReadOnly :
  LineaSmartContractClientReadOnly,
  ContractVersionProvider<LineaValidiumContractVersion>

/**
 * A read-only client that also provides the finalized state data the finalization monitor consumes.
 * Implemented by both the rollup and validium read-only clients so DA-aware wiring can use either
 * without a runtime cast.
 */
interface FinalizedStateDataClientReadOnly :
  LineaSmartContractClientReadOnly,
  FinalizedStateDataProvider

/**
 * Polls contract's version until contract's is equal or greater than target version.
 *
 * This is useful for components that depend on a Contract upcoming feature and
 * need to wait for contract upgrade before starting normal operation.
 */
interface ContractVersionAwaiter<VersionType : Comparable<VersionType>> {
  /**
   * Waits until contract version reaches target version
   *
   * @param minTargetVersion minimum contractVersion to wait for
   * @param highestBlockTag Highest block tag (LATEST, SAFE, FINALIZED) to consider for version check
   * @param timeout Maximum time to wait for contractVersion to reach minTargetVersion
   *
   * @return Future that completes with the target version once reached, with
   */
  fun awaitVersion(
    minTargetVersion: VersionType,
    highestBlockTag: BlockParameter,
    timeout: Duration? = null,
  ): SafeFuture<VersionType>
}
