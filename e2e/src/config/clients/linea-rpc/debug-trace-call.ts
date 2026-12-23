import { numberToHex } from "viem";

import type { Account, Address, Chain, Client, Hex, Transport } from "viem";

export type DebugTraceCallParameters = {
  from: Address;
  to: Address;
  data: Hex;
  /** Gas limit of the simulated call. Stay at or below 2^24 (EIP-7825, the Osaka transaction gas cap). */
  gas: bigint;
  blockTag?: string;
};

export type DebugStructLog = {
  pc: number;
  op: string;
  gas: number;
  gasCost: number;
  depth: number;
  /** Bottom of the stack first, so the top is the last element. Values are hex without padding. */
  stack?: string[];
  error?: string;
};

export type DebugTraceCallReturnType = {
  gas: number;
  failed: boolean;
  returnValue: string;
  structLogs: DebugStructLog[];
};

export type DebugTraceCallRpc = {
  Method: "debug_traceCall";
  Parameters: [
    call: { from: Address; to: Address; data: Hex; gas: Hex },
    blockTag: string,
    options: { disableStack: boolean; disableMemory: boolean; disableStorage: boolean },
  ];
  ReturnType: DebugTraceCallReturnType;
};

/**
 * Simulates a call and returns its struct logs: one entry per executed opcode, sub-calls included (flattened, with
 * their `depth`). Nothing is sent or mined, so it is not subject to the sequencer's tracer limits. Needs the DEBUG
 * API on the node.
 *
 * The stack is kept: it holds the target address of the CALL-family opcodes. Memory and storage are left out to keep
 * the response small.
 */
export async function debugTraceCall(
  client: Client<Transport, Chain | undefined, Account | undefined, [DebugTraceCallRpc]>,
  params: DebugTraceCallParameters,
): Promise<DebugTraceCallReturnType> {
  const { from, to, data, gas, blockTag = "latest" } = params;

  return client.request({
    method: "debug_traceCall",
    params: [
      { from, to, data, gas: numberToHex(gas) },
      blockTag,
      { disableStack: false, disableMemory: true, disableStorage: true },
    ],
  });
}
