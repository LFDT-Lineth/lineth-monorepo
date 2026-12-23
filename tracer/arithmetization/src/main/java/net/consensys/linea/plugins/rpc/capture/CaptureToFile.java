/*
 * Copyright Consensys Incorporated
 *
 * Licensed under the Apache License, Version 2.0 (the "License"); you may not use this file except in compliance with
 * the License. You may obtain a copy of the License at
 *
 * http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software distributed under the License is distributed on
 * an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. See the License for the
 * specific language governing permissions and limitations under the License.
 *
 * SPDX-License-Identifier: Apache-2.0
 */

package net.consensys.linea.plugins.rpc.capture;

import static net.consensys.linea.zktracer.Fork.getForkFromBesuBlockchainService;
import static net.consensys.linea.zktracer.types.PublicInputs.retrieveHistoricalBlockHashes;

import com.google.common.base.Stopwatch;
import java.util.Map;
import lombok.extern.slf4j.Slf4j;
import net.consensys.linea.blockcapture.BlockCapturer;
import net.consensys.linea.zktracer.Fork;
import org.hyperledger.besu.datatypes.Hash;
import org.hyperledger.besu.plugin.services.BlockchainService;
import org.hyperledger.besu.plugin.services.TraceService;
import org.hyperledger.besu.plugin.services.rpc.PluginRpcRequest;

/**
 * Sets up an RPC endpoint for capturing a replay file. This includes all information needed to
 * replay a given conflation of blocks. For example, it includes the values of all storage locations
 * read whilst executing the conflation, the balances of all accounts accessed, etc.
 */
@Slf4j
public class CaptureToFile {
  private TraceService traceService;
  private BlockchainService blockchainService;

  /**
   * Provides the Besu services this method uses. Called from the plugin's start phase, since the
   * services exist only from there; the endpoint itself is registered earlier.
   *
   * @param traceService the trace service
   * @param blockchainService the blockchain service
   * @return this method object
   */
  public CaptureToFile init(
      final TraceService traceService, final BlockchainService blockchainService) {
    this.traceService = traceService;
    this.blockchainService = blockchainService;
    return this;
  }

  public String getNamespace() {
    return "linea";
  }

  public String getName() {
    return "captureConflation";
  }

  /**
   * Handles execution traces generation logic.
   *
   * @param request holds parameters of the RPC request.
   * @return an execution file trace.
   */
  public Capture execute(final PluginRpcRequest request) {
    final CaptureParams params = CaptureParams.createTraceParams(request.getParams());
    final long fromBlock = params.fromBlock();
    final long toBlock = params.toBlock();

    // Retrieve fork from Besu plugin API with block number
    final Fork fork = getForkFromBesuBlockchainService(blockchainService, fromBlock, toBlock);
    final Map<Long, Hash> historicalBlockHashes =
        retrieveHistoricalBlockHashes(blockchainService, fromBlock, toBlock);

    final BlockCapturer tracer = new BlockCapturer(fork, historicalBlockHashes);

    Stopwatch sw = Stopwatch.createStarted();
    traceService.trace(
        fromBlock,
        toBlock,
        worldStateBeforeTracing -> {
          tracer.setWorld(worldStateBeforeTracing);
          tracer.traceStartConflation(toBlock - fromBlock + 1);
        },
        tracer::traceEndConflation,
        tracer);
    log.info("[CAPTURE] capture for {}-{} computed in {}", fromBlock, toBlock, sw);
    return new Capture(tracer.toJson());
  }
}
