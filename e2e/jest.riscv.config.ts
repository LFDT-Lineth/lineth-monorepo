/** @jest-config-loader ts-node */
import config from "./jest.config";

export default {
  ...config,
  testPathIgnorePatterns: [
    "/node_modules/",
    // zkEVM only: Shomei, and the tracer line-count limits that the RISC-V stack turns off.
    "shomei-get-proof\\.spec\\.ts$",
    "transaction-exclusion\\.spec\\.ts$",
    // It restarts the sequencer, so it runs on its own after the rest.
    "liveness\\.spec\\.ts$",
    // It upgrades the L1 contract, so only test:riscv-migration:local runs it, on the migration stack.
    "zkevm-riscv-migration\\.spec\\.ts$",
  ],
};
