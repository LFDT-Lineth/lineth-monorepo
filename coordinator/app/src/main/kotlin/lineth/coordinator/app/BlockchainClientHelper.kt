package lineth.coordinator.app

import io.vertx.core.Vertx
import linea.contract.l1.LinethSmartContractClient
import linea.domain.BlockParameter
import linea.ethapi.EthLogsSearcherImpl
import linea.web3j.ECKeypairSignerAdapter
import linea.web3j.SmartContractErrors
import linea.web3j.ethapi.createEthApiClient
import linea.web3j.transactionmanager.AsyncFriendlyTransactionManager
import lineth.contract.l1.Web3JLinethRollupSmartContractClient
import lineth.contract.l1.Web3JLinethValidiumSmartContractClient
import lineth.coordinator.config.v2.L1SubmissionConfig
import lineth.coordinator.config.v2.SignerConfig
import lineth.ethereum.gaspricing.BoundableFeeCalculator
import lineth.ethereum.gaspricing.FeesCalculator
import lineth.ethereum.gaspricing.FeesFetcher
import lineth.ethereum.gaspricing.WMAGasProvider
import org.web3j.crypto.Credentials
import org.web3j.protocol.Web3j
import org.web3j.service.TxSignServiceImpl
import org.web3j.tx.gas.ContractGasProvider

fun createTransactionManager(
  vertx: Vertx,
  signerConfig: SignerConfig,
  client: Web3j,
  signerFactory: SignerFactory = DefaultSignerFactory,
): AsyncFriendlyTransactionManager {
  val signer = signerFactory.create(vertx, signerConfig)
  val credentials = Credentials.create(ECKeypairSignerAdapter(signer))
  return AsyncFriendlyTransactionManager(client, TxSignServiceImpl(credentials), -1L)
}

/**
 * @param useEthEstimateGas `eth_estimateGas` may revert for multi-blob data-submission txs;
 * disable it if it's the case.
 * @param contractDeploymentBlockNumber the L1 block the contract was deployed at, which the search for its
 * `FinalizedStateUpdated` event starts from; from the earliest block when null.
 */
fun createLinethContractClient(
  vertx: Vertx,
  dataAvailabilityType: L1SubmissionConfig.DataAvailability,
  contractAddress: String,
  transactionManager: AsyncFriendlyTransactionManager,
  contractGasProvider: ContractGasProvider,
  web3jClient: Web3j,
  smartContractErrors: SmartContractErrors,
  useEthEstimateGas: Boolean,
  contractDeploymentBlockNumber: BlockParameter.BlockNumber?,
): LinethSmartContractClient {
  val finalizedStateSearchInitialBlockParameter = contractDeploymentBlockNumber ?: BlockParameter.Tag.EARLIEST
  return when (dataAvailabilityType) {
    L1SubmissionConfig.DataAvailability.ROLLUP ->
      Web3JLinethRollupSmartContractClient.load(
        contractAddress = contractAddress,
        web3j = web3jClient,
        transactionManager = transactionManager,
        contractGasProvider = contractGasProvider,
        smartContractErrors = smartContractErrors,
        ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = createEthApiClient(web3jClient)),
        useEthEstimateGas = useEthEstimateGas,
        finalizedStateSearchInitialBlockParameter = finalizedStateSearchInitialBlockParameter,
      )

    L1SubmissionConfig.DataAvailability.VALIDIUM ->
      Web3JLinethValidiumSmartContractClient.load(
        contractAddress = contractAddress,
        web3j = web3jClient,
        transactionManager = transactionManager,
        contractGasProvider = contractGasProvider,
        smartContractErrors = smartContractErrors,
        ethLogsSearcher = EthLogsSearcherImpl(vertx = vertx, ethApiClient = createEthApiClient(web3jClient)),
        useEthEstimateGas = useEthEstimateGas,
        finalizedStateSearchInitialBlockParameter = finalizedStateSearchInitialBlockParameter,
      )
  }
}

/**
 * @param useEthEstimateGas `eth_estimateGas` may revert for multi-blob data-submission txs;
 * disable it if it's the case.
 * @param contractDeploymentBlockNumber the L1 block the contract was deployed at, which the search for its
 * `FinalizedStateUpdated` event starts from; from the earliest block when null.
 */
fun createLinethContractClient(
  l1ChainId: ULong,
  contractAddress: String,
  smartContractErrors: SmartContractErrors,
  vertx: Vertx,
  l1Web3jClient: Web3j,
  feesFetcher: FeesFetcher,
  signerConfig: SignerConfig,
  gasConfig: L1SubmissionConfig.GasConfig,
  l1MinPriorityFeeCalculator: FeesCalculator,
  dataAvailabilityType: L1SubmissionConfig.DataAvailability,
  contractDeploymentBlockNumber: BlockParameter.BlockNumber?,
  signerFactory: SignerFactory = DefaultSignerFactory,
  useEthEstimateGas: Boolean = false,
): LinethSmartContractClient {
  val l1PriorityFeeCalculator: FeesCalculator = BoundableFeeCalculator(
    BoundableFeeCalculator.Config(
      feeUpperBound = gasConfig.fallback.priorityFeePerGasUpperBound.toDouble(),
      feeLowerBound = gasConfig.fallback.priorityFeePerGasLowerBound.toDouble(),
      feeMargin = 0.0,
    ),
    l1MinPriorityFeeCalculator,
  )
  // The below gas provider will act as the primary gas provider if L1
  // dynamic gas pricing is disabled and will act as a fallback gas provider
  // if L1 dynamic gas pricing is enabled
  val primaryOrFallbackGasProvider = WMAGasProvider(
    chainId = l1ChainId.toLong(),
    feesFetcher = feesFetcher,
    priorityFeeCalculator = l1PriorityFeeCalculator,
    config = WMAGasProvider.Config(
      gasLimit = gasConfig.gasLimit,
      maxFeePerGasCap = gasConfig.maxFeePerGasCap,
      maxPriorityFeePerGasCap = gasConfig.maxPriorityFeePerGasCap,
      maxFeePerBlobGasCap = gasConfig.maxFeePerBlobGasCap,
    ),
  )
  val transactionManager = createTransactionManager(
    vertx = vertx,
    signerConfig = signerConfig,
    client = l1Web3jClient,
    signerFactory = signerFactory,
  )
  return createLinethContractClient(
    vertx = vertx,
    dataAvailabilityType = dataAvailabilityType,
    contractAddress = contractAddress,
    transactionManager = transactionManager,
    contractGasProvider = primaryOrFallbackGasProvider,
    web3jClient = l1Web3jClient,
    smartContractErrors = smartContractErrors,
    useEthEstimateGas = useEthEstimateGas,
    contractDeploymentBlockNumber = contractDeploymentBlockNumber,
  )
}
