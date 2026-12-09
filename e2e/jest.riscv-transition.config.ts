/** @jest-config-loader ts-node */
import config from "./jest.config";

export default {
  ...config,
  // A distinct suffix keeps these tests out of the zkEVM, RISC-V and testnet suites.
  testRegex: "riscv-transition\\.e2e\\.ts$",
  // The transition stack has no bridge/liveness prerequisites or background traffic, and its tests run in order.
  globalSetup: undefined,
  globalTeardown: undefined,
};
