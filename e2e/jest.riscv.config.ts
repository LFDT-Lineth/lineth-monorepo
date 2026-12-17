/** @jest-config-loader ts-node */
import config from "./jest.config";

export default {
  ...config,
  // The zkEVM suite and the RISC-V proving checks, whose distinct suffix keeps them out of the zkEVM and testnet suites.
  testRegex: "(\\.spec|riscv\\.e2e)\\.ts$",
  testPathIgnorePatterns: [
    "/node_modules/",
    // zkEVM only: Shomei, and the tracer line-count limits that the RISC-V stack turns off.
    "shomei-get-proof\\.spec\\.ts$",
    "transaction-exclusion\\.spec\\.ts$",
    // riscv.e2e.ts runs and proves the same opcode tester calls; both at once race on the tester's storage and gas.
    "opcodes\\.spec\\.ts$",
    // It restarts the sequencer, so it runs on its own after the rest, as in the zkEVM suite.
    "liveness\\.spec\\.ts$",
  ],
};
