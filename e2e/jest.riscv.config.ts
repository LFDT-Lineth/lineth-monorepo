/** @jest-config-loader ts-node */
import config from "./jest.config";

export default {
  ...config,
  testPathIgnorePatterns: [
    "/node_modules/",
    // zkEVM only: Shomei, and the tracer line-count limits that the RISC-V stack turns off.
    "shomei-get-proof\\.spec\\.ts$",
    "transaction-exclusion\\.spec\\.ts$",
    // zkEVM only: LinethRollup V8 events and state root hashes. The RISC-V stack finalizes on V9.
    "restart\\.spec\\.ts$",
    "submission-finalization\\.spec\\.ts$",
    // It restarts the sequencer, so it runs on its own after the rest, as in the zkEVM suite.
    "liveness\\.spec\\.ts$",
  ],
};
