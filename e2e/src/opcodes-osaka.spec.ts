import { describe, expect, it } from "@jest/globals";
import { encodeFunctionCall } from "@lfdt-lineth/shared-utils";

import {
  ZKEVM_EXCLUDED_PRECOMPILES,
  deployIsolatedOpcodeTester,
  deployOpcodeOsakaTester,
  getMissingOsakaCoverage,
  sendContractCall,
  traceOpcodeCoverage,
} from "./common/test-helpers/opcode-coverage";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";
import { OpcodeOsakaTesterAbi, OpcodeTesterAbi } from "./generated";

import type { Address, Hash } from "viem";

const context = createTestContext();
const l2AccountManager = context.getL2AccountManager();

// The zkEVM stack rejects transactions that call RIPEMD-160 (0x03) or BLAKE2f (0x09) (their trace limits are 0), so
// those run on the RISC-V stack only. CI sets E2E_STACK (see the Makefile and run-e2e-tests action).
const isRiscvStack = process.env.E2E_STACK === "riscv";
const itRiscvOnly = isRiscvStack ? it.concurrent : it.skip;

type OsakaTesterFunction =
  | "executeInvalidOpcode"
  | "executeEcRecoverSha256IdentityPrecompiles"
  | "executeModexpPrecompile"
  | "executeBn254Precompiles"
  | "executeRipemd160Precompile"
  | "executeBlake2fPrecompile";

const ALL_STACKS_FUNCTIONS: readonly OsakaTesterFunction[] = [
  "executeInvalidOpcode",
  "executeEcRecoverSha256IdentityPrecompiles",
  "executeModexpPrecompile",
  "executeBn254Precompiles",
];
const RISCV_ONLY_FUNCTIONS: readonly OsakaTesterFunction[] = ["executeRipemd160Precompile", "executeBlake2fPrecompile"];

const OPCODE_TESTER_FUNCTIONS = [
  "executeAllOpcodes",
  "executePrecompiles",
  "executeG1BLSPrecompiles",
  "executeG2BLSPrecompiles",
  "executeBLSPairingAndMapPrecompiles",
] as const;

describe("Opcodes Osaka test suite", () => {
  // Deployed once and shared. Not in beforeAll: Jest does not await beforeAll before starting it.concurrent tests.
  let osakaTesterAddressPromise: Promise<Address> | undefined;
  function getOsakaTesterAddress(): Promise<Address> {
    osakaTesterAddressPromise ??= (async () => {
      const deployer = await l2AccountManager.generateAccount();
      const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
      const walletClient = context.l2WalletClient({ account: deployer });

      const address = await deployOpcodeOsakaTester(l2PublicClient, walletClient, deployer);
      logger.debug(`OpcodeOsakaTester deployed. address=${address}`);
      return address;
    })();
    return osakaTesterAddressPromise;
  }

  async function executeOsakaTesterFunction(functionName: OsakaTesterFunction): Promise<Hash> {
    const account = await l2AccountManager.generateAccount();
    const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
    const walletClient = context.l2WalletClient({ account });

    const { hash, receipt } = await sendContractCall(
      l2PublicClient,
      walletClient,
      account,
      await getOsakaTesterAddress(),
      encodeFunctionCall({ abi: OpcodeOsakaTesterAbi, functionName }),
      OpcodeOsakaTesterAbi,
    );

    expect(receipt.status).toBe("success");
    logger.debug(`OpcodeOsakaTester.${functionName} executed. hash=${hash}`);
    return hash;
  }

  it.concurrent("Should execute the INVALID opcode in a failing sub-call", async () => {
    await executeOsakaTesterFunction("executeInvalidOpcode");
  });

  it.concurrent("Should execute the ECRECOVER, SHA-256 and IDENTITY precompiles", async () => {
    await executeOsakaTesterFunction("executeEcRecoverSha256IdentityPrecompiles");
  });

  it.concurrent("Should execute the MODEXP precompile with the Osaka gas and input limits", async () => {
    await executeOsakaTesterFunction("executeModexpPrecompile");
  });

  it.concurrent("Should execute the BN254 ECADD, ECMUL and ECPAIRING precompiles", async () => {
    await executeOsakaTesterFunction("executeBn254Precompiles");
  });

  itRiscvOnly("Should execute the RIPEMD-160 precompile (RISC-V stack only)", async () => {
    await executeOsakaTesterFunction("executeRipemd160Precompile");
  });

  itRiscvOnly("Should execute the BLAKE2f precompile (RISC-V stack only)", async () => {
    await executeOsakaTesterFunction("executeBlake2fPrecompile");
  });

  it.concurrent(
    "Should execute every Osaka opcode and call every Osaka precompile across OpcodeTester and OpcodeOsakaTester",
    async () => {
      const account = await l2AccountManager.generateAccount();
      const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode, httpConfig: { timeout: 120_000 } });
      const walletClient = context.l2WalletClient({ account });

      // A private OpcodeTester and Yul contract, not the shared ones: opcodes.spec.ts sends executeAllOpcodes to the
      // shared tester at the same time, and two executeAllOpcodes on one Yul contract in one block collide on CREATE2.
      const opcodeTesterAddress = await deployIsolatedOpcodeTester(l2PublicClient, walletClient, account);
      logger.debug(`Isolated OpcodeTester deployed. address=${opcodeTesterAddress}`);

      const txHashes: Hash[] = [];

      for (const functionName of OPCODE_TESTER_FUNCTIONS) {
        const { hash, receipt } = await sendContractCall(
          l2PublicClient,
          walletClient,
          account,
          opcodeTesterAddress,
          encodeFunctionCall({ abi: OpcodeTesterAbi, functionName }),
          OpcodeTesterAbi,
        );
        expect(receipt.status).toBe("success");
        txHashes.push(hash);
      }

      const osakaFunctions = isRiscvStack ? [...ALL_STACKS_FUNCTIONS, ...RISCV_ONLY_FUNCTIONS] : ALL_STACKS_FUNCTIONS;
      for (const functionName of osakaFunctions) {
        const { hash, receipt } = await sendContractCall(
          l2PublicClient,
          walletClient,
          account,
          await getOsakaTesterAddress(),
          encodeFunctionCall({ abi: OpcodeOsakaTesterAbi, functionName }),
          OpcodeOsakaTesterAbi,
        );
        expect(receipt.status).toBe("success");
        txHashes.push(hash);
      }

      const { missingOpcodes, missingPrecompiles } = getMissingOsakaCoverage(
        await traceOpcodeCoverage(l2PublicClient, txHashes),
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
