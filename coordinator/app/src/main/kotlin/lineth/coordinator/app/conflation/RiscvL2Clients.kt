package lineth.coordinator.app.conflation

import io.vertx.core.Vertx
import linea.ethapi.EthApiClient
import linea.ethapi.EthConfigClient
import linea.ethapi.ExecutionPayloadClient
import linea.ethapi.ExecutionWitnessClient
import linea.web3j.createWeb3jHttpService
import linea.web3j.ethapi.Web3jEthConfigClient
import linea.web3j.ethapi.Web3jExecutionPayloadClient
import linea.web3j.ethapi.Web3jExecutionWitnessClient
import linea.web3j.ethapi.createEthApiClient
import linea.web3j.ethapi.validateLinethBlock
import lineth.coordinator.config.v2.ConflationConfig
import org.apache.logging.log4j.LogManager

/** The L2 node clients [ConflationAppV2] reads blocks, witnesses, payloads and the chain config from. */
data class RiscvL2Clients(
  val ethApi: EthApiClient,
  val executionWitness: ExecutionWitnessClient,
  val executionPayload: ExecutionPayloadClient,
  val ethConfig: EthConfigClient,
) {
  companion object {
    fun create(vertx: Vertx, config: ConflationConfig): RiscvL2Clients {
      val l2Endpoint = config.l2Endpoint.toString()
      val web3jService = createWeb3jHttpService(rpcUrl = l2Endpoint)
      return RiscvL2Clients(
        ethApi = createEthApiClient(
          rpcUrl = l2Endpoint,
          log = LogManager.getLogger("clients.l2.eth.conflation"),
          requestRetryConfig = config.l2RequestRetries,
          vertx = vertx,
          blockValidator = ::validateLinethBlock,
        ),
        executionWitness = Web3jExecutionWitnessClient(web3jService),
        executionPayload = Web3jExecutionPayloadClient(
          createWeb3jHttpService(
            rpcUrl = requireNotNull(config.l2EngineEndpoint) {
              "conflation.l2-engine-endpoint must be set to use ConflationAppV2"
            }.toString(),
          ),
        ),
        ethConfig = Web3jEthConfigClient(web3jService),
      )
    }
  }
}
