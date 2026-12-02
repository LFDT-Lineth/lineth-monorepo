package lineth.coordinator.app.conflation

import linea.contract.l1.LineaSmartContractClientReadOnly
import linea.domain.BlockParameter
import linea.domain.RiscvGenesisDataRollingHashProvider
import linea.kotlin.encodeHex
import lineth.coordination.riscv.RiscvCutoverStatus
import org.apache.logging.log4j.LogManager
import tech.pegasys.teku.infrastructure.async.SafeFuture

/**
 * The RISC-V DA stream starts from the shnarf L1 finalized with the last pre-RISC-V block, [cutover]'s block: the
 * genesis shnarf when that is the genesis block.
 *
 * The shnarf is read between two reads of the finalized block number. Finalization only moves forward, so when both
 * reads return the expected block, the shnarf belongs to it and no RISC-V finalization has overwritten it.
 */
class L1FinalizedGenesisDataRollingHashProvider(
  private val contractClient: LineaSmartContractClientReadOnly,
  private val cutover: RiscvCutoverStatus.LastPreRiscvBlockFinalized,
) : RiscvGenesisDataRollingHashProvider {
  private val lastPreRiscvBlock: ULong = cutover.block

  private val log = LogManager.getLogger(L1FinalizedGenesisDataRollingHashProvider::class.java)

  override fun getGenesisDataRollingHash(): SafeFuture<ByteArray> =
    contractClient.finalizedL2BlockNumber(BlockParameter.Tag.LATEST).thenCompose { before ->
      contractClient.currentFinalizedShnarf(BlockParameter.Tag.LATEST).thenCompose { shnarf ->
        contractClient.finalizedL2BlockNumber(BlockParameter.Tag.LATEST).thenApply { after ->
          check(before == lastPreRiscvBlock && after == lastPreRiscvBlock) {
            "L1 finalized block changed while reading its shnarf: expected=$lastPreRiscvBlock " +
              "before=$before after=$after"
          }
          log.info(
            "RISC-V DA stream starts from the L1 finalized shnarf={} of block={}",
            shnarf.encodeHex(),
            after,
          )
          shnarf
        }
      }
    }
}
