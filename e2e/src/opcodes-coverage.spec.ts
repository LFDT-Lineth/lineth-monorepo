import { describe, expect, it } from "@jest/globals";
import { encodeFunctionData, type Abi, type Address } from "viem";

import { collectTraceCoverage, findMissingCoverage, OSAKA_OPCODES, OSAKA_PRECOMPILES } from "./common/utils";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";
import { OpcodeOsakaTesterAbi, OpcodeTesterAbi } from "./generated";

import type { DebugStructLog } from "./config/clients/linea-rpc/debug-trace-call";

const context = createTestContext();

// A call is simulated with a gas price of 0, so the caller does not need any funds.
const TRACE_CALLER: Address = "0x000000000000000000000000000000000000dEaD";
// Stays under 2^24 = 16_777_216, the transaction gas cap of Osaka (EIP-7825).
const TRACE_GAS_LIMIT = 16_000_000n;
const TRACE_HTTP_TIMEOUT_MS = 2 * 60 * 1000;

// The functions of a tester that run its cases: `execute*()`, without arguments.
function getExecuteFunctionNames(abi: Abi): string[] {
  return abi.flatMap((item) =>
    item.type === "function" && item.name.startsWith("execute") && item.inputs.length === 0 ? [item.name] : [],
  );
}

/**
 * Keeps the claim that OpcodeTester and OpcodeOsakaTester together execute every opcode and every precompile of the
 * fork true. It traces each `execute*()` function of the two testers with `debug_traceCall`, and fails with the list of
 * what was not executed.
 *
 * `debug_traceCall` simulates the call: nothing is sent, so it also works on the zkEVM stack, where the transactions
 * that call RIPEMD-160 and BLAKE2f cannot be included (their tracer limits are 0). A new `execute*()` function is
 * traced without any change here.
 *
 * It cannot notice by itself that a new fork added an opcode or a precompile: when the stack moves to one, update the
 * tables in common/utils/evm-trace-coverage.ts and the sizes below, then add what is missing to the testers.
 */
describe("Opcodes and precompiles coverage test suite", () => {
  it("Should execute every Osaka opcode and precompile through the opcode testers", async () => {
    if (!context.isLocal()) {
      logger.warn("Skipped the opcodes and precompiles coverage test: the opcode testers are only on the local stack");
      return;
    }

    // 150 opcodes, and 0x01 - 0x11 + 0x100 for the precompiles. These are the sizes of the Osaka tables.
    expect(OSAKA_OPCODES.size).toBe(150);
    expect(OSAKA_PRECOMPILES.size).toBe(18);

    const l2PublicClient = context.l2PublicClient({
      type: L2RpcEndpoint.BesuNode,
      httpConfig: { timeout: TRACE_HTTP_TIMEOUT_MS },
    });

    const testers: { name: string; address: Address; abi: Abi }[] = [
      { name: "OpcodeTester", address: context.l2Contracts.opcodeTester(l2PublicClient).address, abi: OpcodeTesterAbi },
      {
        name: "OpcodeOsakaTester",
        address: context.l2Contracts.opcodeOsakaTester(l2PublicClient).address,
        abi: OpcodeOsakaTesterAbi,
      },
    ];

    const traces: DebugStructLog[][] = [];

    for (const { name, address, abi } of testers) {
      const functionNames = getExecuteFunctionNames(abi);
      expect(functionNames.length).toBeGreaterThan(0);

      for (const functionName of functionNames) {
        const trace = await l2PublicClient.debugTraceCall({
          from: TRACE_CALLER,
          to: address,
          data: encodeFunctionData({ abi, functionName }),
          gas: TRACE_GAS_LIMIT,
        });

        // A call that failed stops early: what it would have executed after that point would not be counted.
        if (trace.failed) {
          throw new Error(`${name}.${functionName}() failed when traced: returnValue=${trace.returnValue}`);
        }

        logger.debug(`Traced ${name}.${functionName}(): steps=${trace.structLogs.length} gas=${trace.gas}`);
        traces.push(trace.structLogs);
      }
    }

    const missing = findMissingCoverage(collectTraceCoverage(traces));

    expect(missing).toEqual({ opcodes: [], precompiles: [] });
  });
});
