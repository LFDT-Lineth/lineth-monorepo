package lineth.encoding

import linea.domain.toBesu
import linea.domain.toLinethBesu
import linea.rlp.RLP

object BlockRLPEncoder : BlockEncoder {
  override fun encode(block: linea.domain.Block): ByteArray = RLP.encodeBlock(block.toBesu())
}

/** The RLP of a Lineth (RISC-V) block, an Osaka or an Amsterdam one, as its node hashes it. */
object LinethBlockRLPEncoder : BlockEncoder {
  override fun encode(block: linea.domain.Block): ByteArray = RLP.encodeBlock(block.toLinethBesu())
}
