import { describe, expect, it } from "@jest/globals";
import { encodeFunctionCall } from "@lfdt-lineth/shared-utils";

import {
  ZKEVM_EXCLUDED_PRECOMPILES,
  deployOpcodeOsakaTester,
  getMissingOsakaCoverage,
  sendContractCall,
  traceOpcodeCoverage,
} from "./common/test-helpers/opcode-coverage";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";
import { OpcodeOsakaTesterAbi, OpcodeTesterAbi } from "./generated";

import type { Address, Hash, TransactionReceipt } from "viem";

const context = createTestContext();
const l2AccountManager = context.getL2AccountManager();

// The zkEVM stack rejects transactions that call RIPEMD-160 (0x03) or BLAKE2f (0x09) (their trace limits are 0), so
// those run on the RISC-V stack only. CI sets E2E_STACK (see the Makefile and run-e2e-tests action).
const isRiscvStack = process.env.E2E_STACK === "riscv";
const itRiscvOnly = isRiscvStack ? it.concurrent : it.skip;

type OpcodeTesterFunction =
  | "executeAllOpcodes"
  | "executePrecompiles"
  | "executeG1BLSPrecompiles"
  | "executeG2BLSPrecompiles"
  | "executeBLSPairingAndMapPrecompiles";

type OpcodeOsakaTesterFunction =
  | "executeInvalidOpcode"
  | "executeEcRecoverSha256IdentityPrecompiles"
  | "executeModexpPrecompile"
  | "executeBn254Precompiles"
  | "executeRipemd160Precompile"
  | "executeBlake2fPrecompile";

const OPCODE_TESTER_FUNCTIONS: readonly OpcodeTesterFunction[] = [
  "executeAllOpcodes",
  "executePrecompiles",
  "executeG1BLSPrecompiles",
  "executeG2BLSPrecompiles",
  "executeBLSPairingAndMapPrecompiles",
];

const OPCODE_OSAKA_TESTER_FUNCTIONS: readonly OpcodeOsakaTesterFunction[] = [
  "executeInvalidOpcode",
  "executeEcRecoverSha256IdentityPrecompiles",
  "executeModexpPrecompile",
  "executeBn254Precompiles",
  ...(isRiscvStack ? (["executeRipemd160Precompile", "executeBlake2fPrecompile"] as const) : []),
];

type ExecutionResult = { hash: Hash; receipt: TransactionReceipt };

// Every tester function is sent once and its result shared: the test of that function checks the receipt, and the
// coverage test traces the same transactions. Sending executeAllOpcodes twice is not only wasteful: the Yul contract it
// calls runs CREATE2 with block.timestamp as the salt, so two calls in one block collide and the second runs out of gas.
// Promises, not beforeAll: Jest does not await beforeAll before starting it.concurrent tests.
const executions = new Map<string, Promise<ExecutionResult>>();

function executeOnce(key: string, execute: () => Promise<ExecutionResult>): Promise<ExecutionResult> {
  let execution = executions.get(key);
  if (!execution) {
    execution = execute();
    executions.set(key, execution);
  }
  return execution;
}

let rollingBlockDetailComputationsBefore: Promise<Hash> | undefined;

function executeOpcodeTesterFunction(functionName: OpcodeTesterFunction): Promise<ExecutionResult> {
  return executeOnce(`OpcodeTester.${functionName}`, async () => {
    const account = await l2AccountManager.generateAccount();
    const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
    const walletClient = context.l2WalletClient({ account });
    const opcodeTester = context.l2Contracts.opcodeTester(l2PublicClient);

    if (functionName === "executeAllOpcodes") {
      rollingBlockDetailComputationsBefore = opcodeTester.read.rollingBlockDetailComputations();
      await rollingBlockDetailComputationsBefore;
    }

    const result = await sendContractCall(
      l2PublicClient,
      walletClient,
      account,
      opcodeTester.address,
      encodeFunctionCall({ abi: OpcodeTesterAbi, functionName }),
      OpcodeTesterAbi,
    );
    logger.debug(`OpcodeTester.${functionName} executed. hash=${result.hash}`);
    return result;
  });
}

let opcodeOsakaTesterAddress: Promise<Address> | undefined;

function getOpcodeOsakaTesterAddress(): Promise<Address> {
  opcodeOsakaTesterAddress ??= (async () => {
    const deployer = await l2AccountManager.generateAccount();
    const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
    const walletClient = context.l2WalletClient({ account: deployer });

    const address = await deployOpcodeOsakaTester(l2PublicClient, walletClient, deployer);
    logger.debug(`OpcodeOsakaTester deployed. address=${address}`);
    return address;
  })();
  return opcodeOsakaTesterAddress;
}

function executeOpcodeOsakaTesterFunction(functionName: OpcodeOsakaTesterFunction): Promise<ExecutionResult> {
  return executeOnce(`OpcodeOsakaTester.${functionName}`, async () => {
    const account = await l2AccountManager.generateAccount();
    const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
    const walletClient = context.l2WalletClient({ account });

    const result = await sendContractCall(
      l2PublicClient,
      walletClient,
      account,
      await getOpcodeOsakaTesterAddress(),
      encodeFunctionCall({ abi: OpcodeOsakaTesterAbi, functionName }),
      OpcodeOsakaTesterAbi,
    );
    logger.debug(`OpcodeOsakaTester.${functionName} executed. hash=${result.hash}`);
    return result;
  });
}

describe("Opcodes test suite", () => {
  it.concurrent("Should be able to execute all opcodes", async () => {
    const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
    const opcodeTester = context.l2Contracts.opcodeTester(l2PublicClient);

    const { receipt } = await executeOpcodeTesterFunction("executeAllOpcodes");
    expect(receipt.status).toBe("success");

    const valueBeforeExecution = await rollingBlockDetailComputationsBefore;
    const valueAfterExecution = await opcodeTester.read.rollingBlockDetailComputations();

    logger.debug(`Value before execution: ${valueBeforeExecution}, value after execution: ${valueAfterExecution}`);
    expect(valueBeforeExecution).not.toEqual(valueAfterExecution);

    logger.debug("All opcodes executed successfully");
  });

  it.concurrent("Should be able to execute precompiles (P256VERIFY, KZG)", async () => {
    const { receipt } = await executeOpcodeTesterFunction("executePrecompiles");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute G1 BLS precompiles", async () => {
    const { receipt } = await executeOpcodeTesterFunction("executeG1BLSPrecompiles");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute G2 BLS precompiles", async () => {
    const { receipt } = await executeOpcodeTesterFunction("executeG2BLSPrecompiles");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute BLS pairing and map precompiles", async () => {
    const { receipt } = await executeOpcodeTesterFunction("executeBLSPairingAndMapPrecompiles");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute the INVALID opcode in a failing sub-call", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeInvalidOpcode");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute the ECRECOVER, SHA-256 and IDENTITY precompiles", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeEcRecoverSha256IdentityPrecompiles");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute the MODEXP precompile with the Osaka gas and input limits", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeModexpPrecompile");
    expect(receipt.status).toBe("success");
  });

  it.concurrent("Should be able to execute the BN254 ECADD, ECMUL and ECPAIRING precompiles", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeBn254Precompiles");
    expect(receipt.status).toBe("success");
  });

  itRiscvOnly("Should be able to execute the RIPEMD-160 precompile (RISC-V stack only)", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeRipemd160Precompile");
    expect(receipt.status).toBe("success");
  });

  itRiscvOnly("Should be able to execute the BLAKE2f precompile (RISC-V stack only)", async () => {
    const { receipt } = await executeOpcodeOsakaTesterFunction("executeBlake2fPrecompile");
    expect(receipt.status).toBe("success");
  });

  it.concurrent(
    "Should execute every Osaka opcode and call every Osaka precompile",
    async () => {
      const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode, httpConfig: { timeout: 120_000 } });

      const results = await Promise.all([
        ...OPCODE_TESTER_FUNCTIONS.map(executeOpcodeTesterFunction),
        ...OPCODE_OSAKA_TESTER_FUNCTIONS.map(executeOpcodeOsakaTesterFunction),
      ]);
      for (const { receipt } of results) {
        expect(receipt.status).toBe("success");
      }

      const { missingOpcodes, missingPrecompiles } = getMissingOsakaCoverage(
        await traceOpcodeCoverage(
          l2PublicClient,
          results.map(({ hash }) => hash),
        ),
      );
      logger.debug(`Osaka coverage. missingOpcodes=${missingOpcodes} missingPrecompiles=${missingPrecompiles}`);

      const expectedMissingPrecompiles = isRiscvStack
        ? []
        : ZKEVM_EXCLUDED_PRECOMPILES.map((address) => `0x${address.toString(16).padStart(2, "0")}`);

      expect(missingOpcodes).toEqual([]);
      expect(missingPrecompiles).toEqual(expectedMissingPrecompiles);
    },
    300_000,
  );
});
