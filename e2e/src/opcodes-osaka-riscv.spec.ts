import { describe, it } from "@jest/globals";

import {
  expectOpcodeOsakaTesterFunctionToSucceed,
  type OpcodeOsakaTesterFunction,
} from "./common/test-helpers/opcode-osaka-tester";
import { createTestContext } from "./config/setup";

const context = createTestContext();

/**
 * The RIPEMD-160 (0x03) and BLAKE2f (0x09) cases of OpcodeOsakaTester.
 *
 * RISC-V stack only: the zkEVM tracer limits PRECOMPILE_RIPEMD_BLOCKS, PRECOMPILE_BLAKE_EFFECTIVE_CALLS and
 * PRECOMPILE_BLAKE_ROUNDS are 0 (docker/config/common/traces-limits-v5.toml), so the sequencer would never include
 * a transaction that calls them. `test:local` and `test:local-core` ignore this file.
 *
 * The contract reverts on any result it did not expect, so each test only has to check that the transaction succeeded
 * and ran to the end.
 */
describe("Osaka RIPEMD-160 and BLAKE2f precompiles test suite (RISC-V stack only)", () => {
  const testCases: { title: string; functionName: OpcodeOsakaTesterFunction }[] = [
    { title: "RIPEMD-160 precompile", functionName: "executeRipemd160Precompile" },
    { title: "BLAKE2f precompile", functionName: "executeBlake2fPrecompile" },
  ];

  it.concurrent.each(testCases)("Should be able to execute the $title", async ({ functionName }) => {
    if (!context.isLocal()) {
      logger.warn(`Skipped the ${functionName} test: the opcode testers are only deployed on the local stack`);
      return;
    }

    await expectOpcodeOsakaTesterFunctionToSucceed(context, functionName);
  });
});
