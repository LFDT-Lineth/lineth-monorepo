/*
 * Copyright Consensys Incorporated
 *
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */

package lineth.rpc.methods;

import static lineth.sequencer.modulelimit.ModuleLineCountValidator.ModuleLineCountResult.MODULE_NOT_DEFINED;
import static lineth.sequencer.modulelimit.ModuleLineCountValidator.ModuleLineCountResult.TX_MODULE_LINE_COUNT_OVERFLOW;
import static org.hyperledger.besu.ethereum.api.jsonrpc.internal.results.Quantity.create;
import static org.hyperledger.besu.plugin.services.TransactionSimulationService.SimulationParameters.ALLOW_FUTURE_NONCE;

import com.fasterxml.jackson.annotation.JsonProperty;
import com.google.common.annotations.VisibleForTesting;
import java.math.BigDecimal;
import java.math.BigInteger;
import java.math.RoundingMode;
import java.util.EnumSet;
import java.util.Optional;
import java.util.concurrent.atomic.AtomicInteger;
import lineth.bl.TransactionProfitabilityCalculator;
import lineth.config.LineaProfitabilityConfiguration;
import lineth.config.LineaRpcConfiguration;
import lineth.config.LineaTracerConfiguration;
import lineth.config.LineaTransactionPoolValidatorConfiguration;
import lineth.sequencer.modulelimit.ModuleLimitsValidationResult;
import lineth.sequencer.modulelimit.ModuleLineCountValidator;
import lineth.sequencer.tracing.LineaTracerFactory;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.plugins.config.LineaL1L2BridgeSharedConfiguration;
import net.consensys.linea.zktracer.LineCountingTracer;
import org.apache.tuweni.bytes.Bytes;
import org.bouncycastle.asn1.sec.SECNamedCurves;
import org.bouncycastle.asn1.x9.X9ECParameters;
import org.bouncycastle.crypto.params.ECDomainParameters;
import org.hyperledger.besu.crypto.SECPSignature;
import org.hyperledger.besu.datatypes.Address;
import org.hyperledger.besu.datatypes.StateOverrideMap;
import org.hyperledger.besu.datatypes.Wei;
import org.hyperledger.besu.ethereum.api.jsonrpc.internal.exception.InvalidJsonRpcParameters;
import org.hyperledger.besu.ethereum.api.jsonrpc.internal.exception.InvalidJsonRpcRequestException;
import org.hyperledger.besu.ethereum.api.jsonrpc.internal.parameters.JsonRpcParameter;
import org.hyperledger.besu.ethereum.api.jsonrpc.internal.response.JsonRpcError;
import org.hyperledger.besu.ethereum.api.jsonrpc.internal.response.RpcErrorType;
import org.hyperledger.besu.ethereum.core.Transaction;
import org.hyperledger.besu.ethereum.transaction.CallParameter;
import org.hyperledger.besu.ethereum.transaction.ImmutableCallParameter;
import org.hyperledger.besu.evm.tracing.OperationTracer;
import org.hyperledger.besu.plugin.data.ProcessableBlockHeader;
import org.hyperledger.besu.plugin.services.BesuConfiguration;
import org.hyperledger.besu.plugin.services.BlockchainService;
import org.hyperledger.besu.plugin.services.InProcessRpcService;
import org.hyperledger.besu.plugin.services.TransactionSimulationService;
import org.hyperledger.besu.plugin.services.WorldStateService;
import org.hyperledger.besu.plugin.services.exception.PluginRpcEndpointException;
import org.hyperledger.besu.plugin.services.rpc.PluginRpcRequest;
import org.hyperledger.besu.plugin.services.rpc.RpcMethodError;
import org.hyperledger.besu.plugin.services.rpc.RpcResponseType;

@Slf4j
public class LineaEstimateGas {
  @VisibleForTesting public static final SECPSignature FAKE_SIGNATURE_FOR_SIZE_CALCULATION;

  private static final AtomicInteger LOG_SEQUENCE = new AtomicInteger();

  static {
    final X9ECParameters params = SECNamedCurves.getByName("secp256k1");
    final ECDomainParameters curve =
        new ECDomainParameters(params.getCurve(), params.getG(), params.getN(), params.getH());
    FAKE_SIGNATURE_FOR_SIZE_CALCULATION =
        SECPSignature.create(
            new BigInteger(
                "66397251408932042429874251838229702988618145381408295790259650671563847073199"),
            new BigInteger(
                "24729624138373455972486746091821238755870276413282629437244319694880507882088"),
            (byte) 0,
            curve.getN());
  }

  private final JsonRpcParameter parameterParser = new JsonRpcParameter();
  private final BesuConfiguration besuConfiguration;
  private TransactionSimulationService transactionSimulationService;
  private BlockchainService blockchainService;
  private InProcessRpcService inProcessRpcService;
  private WorldStateService worldStateService;
  private LineaRpcConfiguration rpcConfiguration;
  private LineaTransactionPoolValidatorConfiguration txValidatorConf;
  private LineaProfitabilityConfiguration profitabilityConf;
  private TransactionProfitabilityCalculator txProfitabilityCalculator;
  private LineaTracerFactory tracerFactory;
  private ModuleLineCountValidator moduleLineCountValidator;

  public LineaEstimateGas(final BesuConfiguration besuConfiguration) {
    this.besuConfiguration = besuConfiguration;
  }

  /**
   * Provides what this method needs from the plugin's start phase. The Besu services exist only
   * from there, while the endpoint itself is registered earlier.
   *
   * @param transactionSimulationService the transaction simulation service
   * @param blockchainService the blockchain service
   * @param inProcessRpcService the in-process RPC service
   * @param rpcConfiguration the RPC configuration
   * @param transactionValidatorConfiguration the pool validator configuration
   * @param profitabilityConf the profitability configuration
   * @param l1L2BridgeConfiguration the L1 L2 bridge configuration
   * @param tracerConfiguration the tracer configuration
   * @param worldStateService the world state service
   * @param transactionProfitabilityCalculator the profitability calculator
   */
  public void init(
      final TransactionSimulationService transactionSimulationService,
      final BlockchainService blockchainService,
      final InProcessRpcService inProcessRpcService,
      final LineaRpcConfiguration rpcConfiguration,
      final LineaTransactionPoolValidatorConfiguration transactionValidatorConfiguration,
      final LineaProfitabilityConfiguration profitabilityConf,
      final LineaL1L2BridgeSharedConfiguration l1L2BridgeConfiguration,
      final LineaTracerConfiguration tracerConfiguration,
      final WorldStateService worldStateService,
      final TransactionProfitabilityCalculator transactionProfitabilityCalculator) {
    this.transactionSimulationService = transactionSimulationService;
    this.blockchainService = blockchainService;
    this.inProcessRpcService = inProcessRpcService;
    this.rpcConfiguration = rpcConfiguration;
    this.txValidatorConf = transactionValidatorConfiguration;
    this.profitabilityConf = profitabilityConf;
    this.txProfitabilityCalculator = transactionProfitabilityCalculator;
    this.tracerFactory =
        LineaTracerFactory.fromBlockchainService(
            blockchainService, tracerConfiguration, l1L2BridgeConfiguration);
    this.moduleLineCountValidator =
        new ModuleLineCountValidator(tracerConfiguration.moduleLimitsMap());
    this.worldStateService = worldStateService;
  }

  public String getNamespace() {
    return "linea";
  }

  public String getName() {
    return "estimateGas";
  }

  public LineaEstimateGas.Response execute(final PluginRpcRequest request) {
    try {
      final long logId;
      if (log.isDebugEnabled()) {
        // no matter if it overflows, since it is only used to correlate logs for this request,
        // so we only print callParameters once at the beginning, and we can reference them using
        // the logId.
        logId = LOG_SEQUENCE.incrementAndGet();
      } else {
        logId = 0;
      }

      final var callParameters = parseCallParameters(request.getParams());
      final var maybeStateOverrides = getStateOverrideMap(request.getParams());
      final var minGasPrice = besuConfiguration.getMinGasPrice();
      final Wei baseFee =
          blockchainService
              .getNextBlockBaseFee()
              .orElseThrow(
                  () ->
                      new PluginRpcEndpointException(
                          RpcErrorType.INVALID_REQUEST, "Not on a baseFee market"));

      log.debug("[{}] Parsed call parameters: {}", logId, callParameters);
      final long gasEstimation = getGasEstimation(callParameters, maybeStateOverrides, logId);
      log.atDebug()
          .setMessage("[{}] Gas estimation {}")
          .addArgument(logId)
          .addArgument(gasEstimation)
          .log();

      final var updatedCallParameters =
          ImmutableCallParameter.builder().from(callParameters).gas(gasEstimation);

      if (callParameters.getMaxFeePerBlobGas().isEmpty()) {
        if (callParameters.getGasPrice().isEmpty()) {
          updatedCallParameters.gasPrice(baseFee);
          updatedCallParameters.maxFeePerGas(baseFee);
        }
      }

      validateLineCounts(maybeStateOverrides, updatedCallParameters.build(), logId);

      final var transaction =
          createTransactionForFeeEstimation(callParameters, gasEstimation, baseFee, logId);

      log.atDebug()
          .setMessage("[{}] Transaction for fee estimation: {}")
          .addArgument(logId)
          .addArgument(transaction::toTraceLog)
          .log();

      final Wei estimatedPriorityFee =
          getEstimatedPriorityFee(transaction, baseFee, minGasPrice, gasEstimation);

      final var response =
          new Response(create(gasEstimation), create(baseFee), create(estimatedPriorityFee));
      log.atDebug()
          .setMessage("[{}] Response for call params {} is {}")
          .addArgument(logId)
          .addArgument(callParameters)
          .addArgument(response)
          .log();

      return response;
    } catch (PluginRpcEndpointException | InvalidJsonRpcRequestException e) {
      throw e;
    } catch (Exception e) {
      throw new PluginRpcEndpointException(new EstimateGasError(e.getMessage()), null, e);
    }
  }

  @VisibleForTesting
  Long getGasEstimation(
      final CallParameter callParameter,
      final Optional<StateOverrideMap> maybeStateOverrides,
      final long logId) {
    final var estimateGasCallParameter = withStrictByDefault(callParameter);
    final var params =
        maybeStateOverrides.isPresent()
            ? new Object[] {estimateGasCallParameter, "pending", maybeStateOverrides.get()}
            : new Object[] {estimateGasCallParameter, "pending"};

    final var resp = inProcessRpcService.call("eth_estimateGas", params);
    if (!resp.getType().equals(RpcResponseType.SUCCESS)) {
      var errorResponse = (JsonRpcError) resp.getResult();
      throw new PluginRpcEndpointException(
          new EstimateGasError(errorResponse.getCode(), errorResponse.getMessage()),
          errorResponse.getData());
    }

    final Long gasEstimation = Long.decode((String) resp.getResult());
    log.atTrace()
        .setMessage("[{}] eth_estimateGas response is {}")
        .addArgument(logId)
        .addArgument(gasEstimation)
        .log();
    return gasEstimation;
  }

  /**
   * Sets {@code strict: true} on a call that does not set {@code strict}, so that eth_estimateGas
   * prices a call without fee fields at the base fee, like the line count simulation that follows.
   * Without it, a Besu version that estimates a call without fee fields at zero fees, as Geth does,
   * could return an estimate that the priced simulation then rejects. A {@code strict} value set by
   * the caller is kept.
   *
   * <p>Strict mode does not check the sender's balance against the gas cost, only against the
   * value. The line count simulation checks that the sender can pay at the base fee.
   */
  private static CallParameter withStrictByDefault(final CallParameter callParameter) {
    if (callParameter.getStrict().isPresent()) {
      return callParameter;
    }
    return ImmutableCallParameter.builder().from(callParameter).strict(true).build();
  }

  private Wei getEstimatedPriorityFee(
      final Transaction transaction,
      final Wei baseFee,
      final Wei minGasPrice,
      final long estimatedGasUsed) {
    final Wei priorityFeeLowerBound = minGasPrice.subtract(baseFee);

    if (rpcConfiguration.estimateGasCompatibilityModeEnabled()) {
      return Wei.of(
          rpcConfiguration
              .estimateGasCompatibilityMultiplier()
              .multiply(new BigDecimal(priorityFeeLowerBound.getAsBigInteger()))
              .setScale(0, RoundingMode.CEILING)
              .toBigInteger());
    }

    int compressedSize = txProfitabilityCalculator.getCompressedTxSize(transaction);
    return txProfitabilityCalculator.profitablePriorityFeePerGas(
        transaction,
        profitabilityConf.estimateGasMinMargin(),
        estimatedGasUsed,
        minGasPrice,
        compressedSize);
  }

  private void validateLineCounts(
      final Optional<StateOverrideMap> maybeStateOverrides,
      final CallParameter callParameter,
      final long logId) {

    final var pendingBlockHeader = transactionSimulationService.simulatePendingBlockHeader();
    final var lineCountingTracer = tracerFactory.create(pendingBlockHeader.getTimestamp());
    lineCountingTracer.ifPresent(tracer -> initializeTracer(tracer, pendingBlockHeader));
    final OperationTracer operationTracer =
        lineCountingTracer
            .<OperationTracer>map(tracer -> tracer)
            .orElse(OperationTracer.NO_TRACING);

    final var maybeSimulationResults =
        transactionSimulationService.simulate(
            callParameter,
            maybeStateOverrides,
            pendingBlockHeader,
            operationTracer,
            EnumSet.of(ALLOW_FUTURE_NONCE));

    lineCountingTracer.ifPresent(
        tracer -> {
          ModuleLimitsValidationResult moduleLimitResult =
              moduleLineCountValidator.validate(tracer.getModulesLineCount());
          if (moduleLimitResult.getResult()
              != ModuleLineCountValidator.ModuleLineCountResult.VALID) {
            handleModuleOverLimit(moduleLimitResult);
          }
        });

    maybeSimulationResults.ifPresentOrElse(
        r -> {
          // if the transaction is invalid or doesn't have enough gas with the max it never will
          if (r.isInvalid()) {
            log.atDebug()
                .setMessage("[{}] Invalid simulation with call parameters {}, reason {}")
                .addArgument(logId)
                .addArgument(callParameter)
                .addArgument(r.result())
                .log();
            throw new PluginRpcEndpointException(
                new EstimateGasError(r.result().getInvalidReason().orElse("")));
          }
          if (!r.isSuccessful()) {
            log.atDebug()
                .setMessage("[{}] Failed simulation with call parameters {}, reason {}")
                .addArgument(logId)
                .addArgument(callParameter)
                .addArgument(r.result())
                .log();
            r.getRevertReason()
                .ifPresent(
                    rr -> {
                      throw new PluginRpcEndpointException(
                          RpcErrorType.REVERT_ERROR, rr.toHexString());
                    });
            final var invalidReason = r.result().getInvalidReason();
            throw new PluginRpcEndpointException(
                new EstimateGasError(
                    "Failed simulation" + invalidReason.map(ir -> ", reason: " + ir).orElse("")));
          }
        },
        () ->
            new PluginRpcEndpointException(
                RpcErrorType.PLUGIN_INTERNAL_ERROR, "Empty result from simulation"));
  }

  private CallParameter parseCallParameters(final Object[] params) {
    final CallParameter callParameters;
    try {
      callParameters = parameterParser.required(params, 0, CallParameter.class);
    } catch (JsonRpcParameter.JsonRpcParameterException e) {
      throw new InvalidJsonRpcParameters(
          "Invalid call parameters (index 0)", RpcErrorType.INVALID_CALL_PARAMS);
    }
    validateCallParameters(callParameters);
    return callParameters;
  }

  private void validateCallParameters(final CallParameter callParameters) {
    if (callParameters.getGasPrice().isPresent() && isBaseFeeTransaction(callParameters)) {
      throw new InvalidJsonRpcParameters(
          "gasPrice cannot be used with maxFeePerGas or maxPriorityFeePerGas or maxFeePerBlobGas");
    }

    final var gasLimit = callParameters.getGas().orElse(0L);
    if (gasLimit > txValidatorConf.maxTxGasLimit()) {
      throw new InvalidJsonRpcParameters(
          "gasLimit above maximum of: " + txValidatorConf.maxTxGasLimit());
    }
  }

  protected Optional<StateOverrideMap> getStateOverrideMap(final Object[] params) {
    try {
      return parameterParser.optional(params, 1, StateOverrideMap.class);
    } catch (JsonRpcParameter.JsonRpcParameterException e) {
      throw new InvalidJsonRpcRequestException(
          "Invalid account overrides parameter (index 1)", RpcErrorType.INVALID_CALL_PARAMS, e);
    }
  }

  private boolean isBaseFeeTransaction(final CallParameter callParameters) {
    return (callParameters.getMaxFeePerGas().isPresent()
        || callParameters.getMaxPriorityFeePerGas().isPresent()
        || callParameters.getMaxFeePerBlobGas().isPresent());
  }

  private Transaction createTransactionForFeeEstimation(
      final CallParameter callParameters,
      final long gasEstimation,
      final Wei baseFee,
      final long logId) {

    final var txBuilder =
        Transaction.builder()
            .sender(callParameters.getSender().orElse(Address.ZERO))
            .nonce(callParameters.getNonce().orElseGet(() -> getSenderNonce(callParameters, logId)))
            .gasLimit(gasEstimation)
            .payload(callParameters.getPayload().orElse(Bytes.EMPTY))
            .value(callParameters.getValue().orElse(Wei.ZERO))
            .signature(FAKE_SIGNATURE_FOR_SIZE_CALCULATION);

    callParameters.getTo().ifPresent(txBuilder::to);

    if (isBaseFeeTransaction(callParameters)) {
      txBuilder.maxFeePerGas(callParameters.getMaxFeePerGas().orElse(Wei.ZERO));
      txBuilder.maxPriorityFeePerGas(callParameters.getMaxPriorityFeePerGas().orElse(Wei.ZERO));
    } else {
      txBuilder.gasPrice(callParameters.getGasPrice().orElse(baseFee));
    }

    callParameters.getAccessList().ifPresent(txBuilder::accessList);

    final var txType = txBuilder.guessType().getTransactionType();

    if (txType.supportsBlob()) {
      txBuilder.maxFeePerBlobGas(callParameters.getMaxFeePerBlobGas().orElse(Wei.ZERO));
    }

    callParameters
        .getChainId()
        .ifPresentOrElse(
            txBuilder::chainId,
            () -> {
              if (txType.requiresChainId()) {
                blockchainService.getChainId().ifPresent(txBuilder::chainId);
              }
            });

    return txBuilder.build();
  }

  private long getSenderNonce(final CallParameter callParameters, final long logId) {

    return callParameters
        .getSender()
        .map(
            sender -> {
              final var resp =
                  inProcessRpcService.call(
                      "eth_getTransactionCount",
                      new Object[] {sender.getBytes().toHexString(), "latest"});

              if (!resp.getType().equals(RpcResponseType.SUCCESS)) {
                throw new PluginRpcEndpointException(
                    new EstimateGasError("Unable to query sender nonce"));
              }

              final Long nonce = Long.decode((String) resp.getResult());

              log.atTrace()
                  .setMessage("[{}] eth_getTransactionCount response for {} is {}, nonce {}")
                  .addArgument(logId)
                  .addArgument(sender)
                  .addArgument(resp::getResult)
                  .addArgument(nonce)
                  .log();

              return nonce;
            })
        .orElse(0L);
  }

  private void initializeTracer(
      final LineCountingTracer lineCountingTracer,
      final ProcessableBlockHeader pendingBlockHeader) {
    lineCountingTracer.traceStartConflation(1L);
    lineCountingTracer.traceStartBlock(
        worldStateService.getWorldView(), pendingBlockHeader, pendingBlockHeader.getCoinbase());
  }

  private void handleModuleOverLimit(ModuleLimitsValidationResult moduleLimitResult) {
    // Throw specific exceptions based on the type of limit exceeded
    if (moduleLimitResult.getResult() == MODULE_NOT_DEFINED) {
      String moduleNotDefinedMsg =
          String.format(
              "Module %s does not exist in the limits file.", moduleLimitResult.getModuleName());
      log.error(moduleNotDefinedMsg);
      throw new PluginRpcEndpointException(new EstimateGasError(moduleNotDefinedMsg));
    }
    if (moduleLimitResult.getResult() == TX_MODULE_LINE_COUNT_OVERFLOW) {
      String txOverflowMsg =
          String.format(
              "Transaction line count for module %s=%s is above the limit %s",
              moduleLimitResult.getModuleName(),
              moduleLimitResult.getModuleLineCount(),
              moduleLimitResult.getModuleLineLimit());
      log.warn(txOverflowMsg);
      throw new PluginRpcEndpointException(new EstimateGasError(txOverflowMsg));
    }

    final String internalErrorMsg =
        String.format("Do not know what to do with result %s", moduleLimitResult.getResult());
    log.error(internalErrorMsg);
    throw new PluginRpcEndpointException(RpcErrorType.PLUGIN_INTERNAL_ERROR, internalErrorMsg);
  }

  public record Response(
      @JsonProperty String gasLimit,
      @JsonProperty String baseFeePerGas,
      @JsonProperty String priorityFeePerGas) {}

  private record EstimateGasError(int errorCode, String errorReason) implements RpcMethodError {
    public EstimateGasError(String errorReason) {
      this(-32000, errorReason);
    }

    @Override
    public int getCode() {
      return errorCode;
    }

    @Override
    public String getMessage() {
      return errorReason;
    }
  }
}
