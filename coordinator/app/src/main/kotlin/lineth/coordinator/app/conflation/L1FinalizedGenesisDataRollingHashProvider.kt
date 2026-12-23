package lineth.coordinator.app.conflation

import linea.contract.l1.LinethSmartContractClientReadOnly
import linea.domain.BlockParameter
import linea.domain.RiscvGenesisDataRollingHashProvider
import linea.kotlin.encodeHex
import lineth.coordination.riscv.RiscvCutoverStatus
import org.apache.logging.log4j.LogManager
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * The RISC-V DA stream starts from the data rolling hash L1 finalized with the last pre-RISC-V block, [cutover]'s block:
 * the finalized shnarf before the V9 contract, which carries it over as its data rolling hash on upgrade.
 *
 * The data rolling hash is read between two reads of the finalized block number. Finalization only moves forward, so
 * when both reads return the expected block, the hash belongs to it and no RISC-V finalization has advanced it.
 *
 * All three reads are at [l1QueryBlockTag], the tag the L1 finalization monitor reads finalization at.
 */
class L1FinalizedGenesisDataRollingHashProvider(
  private val contractClient: LinethSmartContractClientReadOnly,
  private val cutover: RiscvCutoverStatus.LastPreRiscvBlockFinalized,
  private val l1QueryBlockTag: BlockParameter,
) : RiscvGenesisDataRollingHashProvider {
  private val lastPreRiscvBlock: ULong = cutover.block

  private val log = LogManager.getLogger(L1FinalizedGenesisDataRollingHashProvider::class.java)

  override fun getGenesisDataRollingHash(): SafeFuture<ByteArray> =
    contractClient.finalizedL2BlockNumber(l1QueryBlockTag).thenCompose { before ->
      contractClient.currentDataRollingHash(l1QueryBlockTag).thenCompose { dataRollingHash ->
        contractClient.finalizedL2BlockNumber(l1QueryBlockTag).thenApply { after ->
          check(before == lastPreRiscvBlock && after == lastPreRiscvBlock) {
            "L1 finalized block changed while reading its data rolling hash: expected=$lastPreRiscvBlock " +
              "before=$before after=$after"
          }
          log.info(
            "RISC-V DA stream starts from the L1 finalized dataRollingHash={} of block={}",
            dataRollingHash.encodeHex(),
            after,
          )
          dataRollingHash
        }
      }
    }
}
