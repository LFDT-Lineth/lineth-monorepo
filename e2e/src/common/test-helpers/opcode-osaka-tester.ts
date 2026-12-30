import { expect } from "@jest/globals";
import { encodeFunctionCall } from "@lfdt-lineth/shared-utils";
import { parseEventLogs, toFunctionSelector } from "viem";

import { L2RpcEndpoint } from "../../config/clients/l2-client";
import { createTestLogger } from "../../config/logger";
import { OpcodeOsakaTesterAbi } from "../../generated";
import { estimateLineaGas, sendTransactionWithRetry } from "../utils";

import type { TestContext } from "../../config/setup/index";

const logger = createTestLogger();

/** The functions of OpcodeOsakaTester that run a set of cases: each one ends with an `Executed` event. */
export type OpcodeOsakaTesterFunction =
  | "executeInvalidOpcode"
  | "executeBasicPrecompiles"
  | "executeModexpPrecompile"
  | "executeBn254Precompiles"
  | "executeRipemd160Precompile"
  | "executeBlake2fPrecompile";

/**
 * Sends `OpcodeOsakaTester.<functionName>()` from a new account and checks that it ran to the end.
 *
 * The contract reverts when a call does not behave as expected, so a successful receipt means every case passed. The
 * `Executed` event is checked on top of that, so that a transaction that succeeded without running the function
 * (for example a call that reaches no code) is not taken for a pass.
 */
export async function expectOpcodeOsakaTesterFunctionToSucceed(
  context: TestContext,
  functionName: OpcodeOsakaTesterFunction,
): Promise<void> {
  const account = await context.getL2AccountManager().generateAccount();
  const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
  const opcodeOsakaTester = context.l2Contracts.opcodeOsakaTester(context.l2WalletClient({ account }));

  const estimatedGasFees = await estimateLineaGas(l2PublicClient, {
    account,
    to: opcodeOsakaTester.address,
    data: encodeFunctionCall({ abi: opcodeOsakaTester.abi, functionName }),
  });
  const nonce = await l2PublicClient.getTransactionCount({ address: account.address });

  const { receipt } = await sendTransactionWithRetry(
    l2PublicClient,
    (fees) => opcodeOsakaTester.write[functionName]({ nonce, ...estimatedGasFees, ...fees }),
    { abi: opcodeOsakaTester.abi },
  );

  expect(receipt.status).toBe("success");

  const executedSelectors = parseEventLogs({ abi: OpcodeOsakaTesterAbi, eventName: "Executed", logs: receipt.logs })
    .filter((log) => log.address.toLowerCase() === opcodeOsakaTester.address.toLowerCase())
    .map((log) => log.args.functionSelector);
  expect(executedSelectors).toEqual([toFunctionSelector(`${functionName}()`)]);

  logger.debug(`OpcodeOsakaTester.${functionName} executed successfully. gasUsed=${receipt.gasUsed}`);
}
