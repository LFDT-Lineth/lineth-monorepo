package lineth.contract.l1

import linea.EthLogsSearcher
import linea.contract.ValidiumV1
import linea.contract.l1.BlockAndNonce
import linea.contract.l1.FinalizationDataV5
import linea.contract.l1.LinethValidiumSmartContractClient
import linea.contract.l1.Web3JLinethValidiumSmartContractClientReadOnly
import linea.domain.BlobRecord
import linea.domain.BlockParameter
import linea.domain.ProofToFinalize
import linea.domain.gas.GasPriceCaps
import linea.domain.toBlockParameter
import linea.kotlin.toULong
import linea.web3j.SmartContractErrors
import linea.web3j.transactionmanager.AsyncFriendlyTransactionManager
import net.consensys.linea.contract.Web3JContractAsyncHelper
import org.web3j.protocol.Web3j
import org.web3j.protocol.core.DefaultBlockParameter
import org.web3j.tx.gas.ContractGasProvider
import tech.pegasys.teku.infrastructure.async.SafeFuture
import java.math.BigInteger

class Web3JLinethValidiumSmartContractClient(
  web3j: Web3j,
  contractAddress: String,
  private val transactionManager: AsyncFriendlyTransactionManager,
  private val web3jContractHelper: Web3JContractAsyncHelper,
  private val web3jLineaClient: ValidiumV1,
  ethLogsSearcher: EthLogsSearcher,
  finalizedStateSearchInitialBlockParameter: BlockParameter = BlockParameter.Tag.EARLIEST,
) : Web3JLinethValidiumSmartContractClientReadOnly(
  web3j = web3j,
  contractAddress = contractAddress,
  ethLogsSearcher = ethLogsSearcher,
  finalizedStateSearchInitialBlockParameter = finalizedStateSearchInitialBlockParameter,
),
  LinethValidiumSmartContractClient {
  companion object {
    fun load(
      contractAddress: String,
      web3j: Web3j,
      transactionManager: AsyncFriendlyTransactionManager,
      contractGasProvider: ContractGasProvider,
      smartContractErrors: SmartContractErrors,
      ethLogsSearcher: EthLogsSearcher,
      useEthEstimateGas: Boolean,
      finalizedStateSearchInitialBlockParameter: BlockParameter = BlockParameter.Tag.EARLIEST,
    ): Web3JLinethValidiumSmartContractClient {
      val web3JContractAsyncHelper =
        Web3JContractAsyncHelper(
          contractAddress = contractAddress,
          web3j = web3j,
          transactionManager = transactionManager,
          contractGasProvider = contractGasProvider,
          smartContractErrors = smartContractErrors,
          useEthEstimateGas = useEthEstimateGas,
        )
      val lineaValidiumEnhancedWrapper =
        LineaValidiumEnhancedWrapper(
          contractAddress = contractAddress,
          web3j = web3j,
          transactionManager = transactionManager,
          contractGasProvider = contractGasProvider,
          web3jContractHelper = web3JContractAsyncHelper,
        )
      return Web3JLinethValidiumSmartContractClient(
        contractAddress = contractAddress,
        web3j = web3j,
        transactionManager = transactionManager,
        web3jContractHelper = web3JContractAsyncHelper,
        web3jLineaClient = lineaValidiumEnhancedWrapper,
        ethLogsSearcher = ethLogsSearcher,
        finalizedStateSearchInitialBlockParameter = finalizedStateSearchInitialBlockParameter,
      )
    }
  }

  override fun currentNonce(): ULong {
    return transactionManager.currentNonce().toULong()
  }

  private fun resetNonce(blockNumber: BigInteger): SafeFuture<ULong> {
    return transactionManager
      .resetNonce(blockNumber.toBlockParameter())
      .thenApply { currentNonce() }
  }

  override fun updateNonceAndReferenceBlockToLastL1Block(): SafeFuture<BlockAndNonce> {
    return web3jContractHelper.getCurrentBlock()
      .thenCompose { blockNumber ->
        web3jLineaClient.setDefaultBlockParameter(DefaultBlockParameter.valueOf(blockNumber))
        resetNonce(blockNumber)
          .thenApply { currentNonce -> BlockAndNonce(blockNumber.toULong(), currentNonce) }
      }
  }

  override fun acceptShnarfData(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String> {
    return getVersion()
      .thenCompose { version ->
        val function = Web3JLineaValidiumFunctionBuilders.buildAcceptShnarfDataFunction(version, blobs)
        web3jContractHelper.sendShnarfDataTransactionAndGetTxHash(
          function = function,
          gasPriceCaps = gasPriceCaps,
        )
      }
  }

  override fun acceptShnarfDataEthCall(blobs: List<BlobRecord>, gasPriceCaps: GasPriceCaps?): SafeFuture<String?> {
    return getVersion()
      .thenCompose { version ->
        val function = Web3JLineaValidiumFunctionBuilders.buildAcceptShnarfDataFunction(version, blobs)
        web3jContractHelper.executeEthCall(
          function = function,
          gasPriceCaps = gasPriceCaps,
        )
      }
  }

  override fun acceptDataRollingHash(
    parentDataRollingHash: ByteArray,
    storedDataRollingHash: ByteArray,
    gasPriceCaps: GasPriceCaps?,
    isEthCall: Boolean,
  ): SafeFuture<String?> {
    return getVersion()
      .thenCompose { version ->
        val function = Web3JLineaValidiumFunctionBuilders.buildAcceptDataRollingHashFunction(
          version,
          parentDataRollingHash,
          storedDataRollingHash,
        )
        val result: SafeFuture<String?> = if (isEthCall) {
          web3jContractHelper.executeEthCall(
            function = function,
            gasPriceCaps = gasPriceCaps,
          )
        } else {
          web3jContractHelper.sendShnarfDataTransactionAndGetTxHash(
            function = function,
            gasPriceCaps = gasPriceCaps,
          ).thenApply { it }
        }
        result
      }
  }

  override fun finalizeBlocksRiscv(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String> {
    return getVersion()
      .thenCompose { version ->
        val function =
          Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
            version = version,
            aggregationProof = aggregation,
            aggregationLastBlob = aggregationLastBlob,
            parentL1RollingHash = parentL1RollingHash,
            parentL1RollingHashMessageNumber = parentL1RollingHashMessageNumber,
          )
        web3jContractHelper
          .sendTransactionAsync(function, BigInteger.ZERO, gasPriceCaps)
          .thenApply { result -> result.transactionHash }
      }
  }

  override fun finalizeBlocksAfterEthCall(
    aggregation: ProofToFinalize,
    aggregationLastBlob: BlobRecord,
    parentL1RollingHash: ByteArray,
    parentL1RollingHashMessageNumber: Long,
    gasPriceCaps: GasPriceCaps?,
  ): SafeFuture<String> {
    return getVersion()
      .thenCompose { version ->
        val function =
          Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunction(
            version,
            aggregation,
            aggregationLastBlob,
            parentL1RollingHash,
            parentL1RollingHashMessageNumber,
          )
        web3jContractHelper.sendTransactionAfterEthCallAsync(function, BigInteger.ZERO, gasPriceCaps)
          .thenApply { result -> result.transactionHash }
      }
  }

  override fun finalizeBlocksRiscv(
    data: FinalizationDataV5,
    gasPriceCaps: GasPriceCaps?,
    preflightWithEthCall: Boolean,
  ): SafeFuture<String> {
    return getVersion()
      .thenApply { version ->
        Web3JLineaValidiumFunctionBuilders.buildFinalizeBlocksFunctionV3(version, data)
      }
      .thenCompose { function ->
        if (preflightWithEthCall) {
          web3jContractHelper.sendTransactionAfterEthCallAsync(function, BigInteger.ZERO, gasPriceCaps)
        } else {
          web3jContractHelper.sendTransactionAsync(function, BigInteger.ZERO, gasPriceCaps)
        }
          .thenApply { result -> result.transactionHash }
      }
  }
}
