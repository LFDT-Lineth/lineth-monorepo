/*
 * This file is dual-licensed under either the MIT license or Apache License 2.0.
 * See the LICENSE-MIT and LICENSE-APACHE files in the repository root for details.
 *
 * SPDX-License-Identifier: MIT OR Apache-2.0
 */
package lineth.plugin.acc.test

import lineth.txselection.LineaTransactionSelectionResult
import org.hyperledger.besu.datatypes.Hash
import org.hyperledger.besu.plugin.BesuPlugin
import org.hyperledger.besu.plugin.RegistrationContext
import org.hyperledger.besu.plugin.StartContext
import org.hyperledger.besu.plugin.data.ProcessableBlockHeader
import org.hyperledger.besu.plugin.data.TransactionProcessingResult
import org.hyperledger.besu.plugin.data.TransactionSelectionResult
import org.hyperledger.besu.plugin.services.RpcEndpointRegistry
import org.hyperledger.besu.plugin.services.TransactionSelectionService
import org.hyperledger.besu.plugin.services.rpc.PluginRpcRequest
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelector
import org.hyperledger.besu.plugin.services.txselection.PluginTransactionSelectorFactory
import org.hyperledger.besu.plugin.services.txselection.SelectorsStateManager
import org.hyperledger.besu.plugin.services.txselection.TransactionEvaluationContext
import java.util.concurrent.ConcurrentHashMap

/**
 * Acceptance-test-only plugin that observes transaction selection outcomes without affecting them.
 *
 * Registers a [PluginTransactionSelector] whose sole purpose is to record which transactions were
 * not selected and why. The recorded rejections can be queried via the companion object so that
 * acceptance tests can assert the exact rejection reason instead of relying on indirect signals
 * such as receipt absence.
 *
 * Besu's [TransactionSelectionService] maintains a list of factories (each registered by a
 * different plugin) and composes all resulting selectors via an internal
 * [AggregatedPluginTransactionSelector]. Because [RecordingTransactionSelector] always returns
 * [TransactionSelectionResult.SELECTED] from its evaluation methods, it does not influence which
 * transactions are chosen; it only observes the final outcome through
 * [PluginTransactionSelector.onTransactionNotSelected].
 *
 * Lives in main source so it is available on the classpath when the Besu node starts in CI (e.g.
 * when tests run in parallel forks or with different classpath ordering than local).
 */
class RecordingTransactionSelectorPlugin : BesuPlugin {

  private val rejections: ConcurrentHashMap<Hash, TransactionSelectionResult> = ConcurrentHashMap()
  private val lineaRejections: ConcurrentHashMap<Hash, LineaTransactionSelectionResult> = ConcurrentHashMap()

  override fun register(context: RegistrationContext) {
    // the selector needs nothing from later phases, so the factory is registered directly
    context.getBesuService(TransactionSelectionService::class.java).registerPluginTransactionSelectorFactory(
      object : PluginTransactionSelectorFactory {
        override fun create(
          pendingBlockHeader: ProcessableBlockHeader,
          selectorsStateManager: SelectorsStateManager,
        ): PluginTransactionSelector = RecordingTransactionSelector()
      },
    )

    val rpcEndpointRegistry = context.getBesuService(RpcEndpointRegistry::class.java)
    rpcEndpointRegistry.registerRPCEndpoint("test", "getRejectionReason") { request: PluginRpcRequest ->
      val txHashHex = request.params[0] as String
      val txHash = Hash.fromHexString(txHashHex)
      rejections[txHash]?.toString()
    }
    rpcEndpointRegistry.registerRPCEndpoint("test", "getLineaRejectionReason") { request: PluginRpcRequest ->
      val txHashHex = request.params[0] as String
      val txHash = Hash.fromHexString(txHashHex)
      lineaRejections[txHash]?.toString()
    }
  }

  override fun start(context: StartContext) {}

  override fun stop() {
  }

  private inner class RecordingTransactionSelector : PluginTransactionSelector {

    override fun evaluateTransactionPreProcessing(
      evaluationContext: TransactionEvaluationContext,
    ): TransactionSelectionResult = TransactionSelectionResult.SELECTED

    override fun evaluateTransactionPostProcessing(
      evaluationContext: TransactionEvaluationContext,
      processingResult: TransactionProcessingResult,
    ): TransactionSelectionResult {
      // Reaching post-processing means this pass evaluated the transaction all the way through
      // without any selector rejecting it, i.e. it is being selected for the block. Drop any
      // rejection recorded by an earlier pass: block building runs many selection passes over the
      // node's lifetime, and a transaction that is ultimately selected must not keep reporting a
      // stale rejection from a pass that was cancelled, timed out, or otherwise abandoned.
      rejections.remove(evaluationContext.pendingTransaction.transaction.hash)
      lineaRejections.remove(evaluationContext.pendingTransaction.transaction.hash)
      return TransactionSelectionResult.SELECTED
    }

    override fun onTransactionNotSelected(
      evaluationContext: TransactionEvaluationContext,
      transactionSelectionResult: TransactionSelectionResult,
    ) {
      val txHash = evaluationContext.pendingTransaction.transaction.hash
      if (transactionSelectionResult is LineaTransactionSelectionResult) {
        lineaRejections[txHash] = transactionSelectionResult
      } else {
        rejections[txHash] = transactionSelectionResult
      }
    }
  }
}
