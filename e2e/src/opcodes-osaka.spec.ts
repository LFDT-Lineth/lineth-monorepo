import { describe, it } from "@jest/globals";

import {
  expectOpcodeOsakaTesterFunctionToSucceed,
  type OpcodeOsakaTesterFunction,
} from "./common/test-helpers/opcode-osaka-tester";
import { createTestContext } from "./config/setup";

const context = createTestContext();

/**
 * The cases of OpcodeOsakaTester that the zkEVM stack can include in a block: INVALID, and the precompiles 0x01, 0x02,
 * 0x04, 0x05, 0x06, 0x07 and 0x08. RIPEMD-160 (0x03) and BLAKE2f (0x09) are in opcodes-osaka-riscv.spec.ts: their
 * zkEVM tracer limits are 0.
 *
 * The contract reverts on any result it did not expect, so each test only has to check that the transaction succeeded
 * and ran to the end.
 */
describe("Osaka opcodes and legacy precompiles test suite", () => {
  const testCases: { title: string; functionName: OpcodeOsakaTesterFunction }[] = [
    { title: "INVALID opcode", functionName: "executeInvalidOpcode" },
    { title: "ECRECOVER, SHA-256 and IDENTITY precompiles", functionName: "executeBasicPrecompiles" },
    { title: "MODEXP precompile (EIP-7823 limit, EIP-7883 gas)", functionName: "executeModexpPrecompile" },
    { title: "BN254 ECADD, ECMUL and ECPAIRING precompiles", functionName: "executeBn254Precompiles" },
  ];

  it.concurrent.each(testCases)("Should be able to execute the $title", async ({ functionName }) => {
    if (!context.isLocal()) {
      logger.warn(`Skipped the ${functionName} test: the opcode testers are only deployed on the local stack`);
      return;
    }

    await expectOpcodeOsakaTesterFunctionToSucceed(context, functionName);
  });
});
