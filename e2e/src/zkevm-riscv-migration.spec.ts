import { describe, expect, it } from "@jest/globals";
import { readFileSync } from "fs";
import path from "path";
import { encodeFunctionData, getContract, keccak256, toHex, zeroHash, type Hex } from "viem";

import { DEPLOYER_ACCOUNT_INDEX } from "./common/constants";
import { deployContract } from "./common/deployments";
import { getL1SecurityCouncilAccount } from "./common/test-helpers/address-filter";
import { expectSuccessfulTransaction, waitForEvents } from "./common/utils";
import { createTestContext } from "./config/setup";
import { LinethRollupV9Abi, LinethRollupV9AbiBytecode } from "./generated";

const MINUTE_MS = 60_000;

// Written by make start-env-with-riscv-migration.
const LOCAL_STACK_DIR = path.resolve(__dirname, "../../tmp/local");
const CUTOVER_CONFIG_FILE = path.join(LOCAL_STACK_DIR, "coordinator-config-riscv-migration-cutover.toml");
const PROGRAM_KEYS_FILE = path.join(LOCAL_STACK_DIR, "lineth-rollup-program-keys.txt");

const context = createTestContext();
const l1PublicClient = context.l1PublicClient();
const l2PublicClient = context.l2PublicClient();
const rollupV8 = context.l1Contracts.linethRollup(l1PublicClient);
const rollup = getContract({
  abi: LinethRollupV9Abi,
  address: rollupV8.address,
  client: { public: l1PublicClient, wallet: context.l1WalletClient({ account: getL1SecurityCouncilAccount() }) },
});

describe("zkEVM to RISC-V migration test suite", () => {
  // The tests run in order: the last one starts from the block the first one waits for.
  let lastPreRiscvBlock: bigint;

  it(
    "Finalizes the last pre-RISC-V block on LinethRollup V8",
    async () => {
      expect(await rollupV8.read.CONTRACT_VERSION()).toEqual("8.0");
      const cutoverTimestamp = BigInt(/inclusive = (\d+)/.exec(readFileSync(CUTOVER_CONFIG_FILE, "utf8"))![1]);

      const [lastZkevmFinalization] = await waitForEvents(l1PublicClient, {
        abi: rollupV8.abi,
        address: rollupV8.address,
        eventName: "DataFinalizedV3",
        fromBlock: "earliest",
        toBlock: "latest",
        strict: true,
        pollingIntervalMs: 2_000,
        timeoutMs: 10 * MINUTE_MS,
        // The coordinator's own switch condition: the block after the last finalized one is at or past the cutover.
        // Upgrading earlier would break the zkEVM submissions still to come.
        criteria: async (events) => {
          const latest = events.at(-1);
          if (!latest) return [];
          const nextBlock = await l2PublicClient.getBlock({ blockNumber: latest.args.endBlockNumber + 1n });
          return nextBlock.timestamp >= cutoverTimestamp ? [latest] : [];
        },
      });
      lastPreRiscvBlock = lastZkevmFinalization.args.endBlockNumber;
      logger.debug(`Last pre-RISC-V block finalized on V8. lastPreRiscvBlock=${lastPreRiscvBlock}`);
    },
    11 * MINUTE_MS,
  );

  it("Upgrades LinethRollup to V9 and migrates the legacy shnarf", async () => {
    const legacyShnarf = await rollupV8.read.currentFinalizedShnarf();

    // The L1 deployer owns the LinethRollup ProxyAdmin.
    const deployer = context.l1WalletClient({
      account: context.getL1AccountManager().whaleAccount(DEPLOYER_ACCOUNT_INDEX),
    });
    const implementation = await deployContract(deployer, {
      account: deployer.account!,
      chain: deployer.chain,
      abi: LinethRollupV9Abi,
      bytecode: LinethRollupV9AbiBytecode,
    });
    await expectSuccessfulTransaction(
      l1PublicClient,
      context.l1Contracts
        .linethRollupProxyAdmin(deployer)
        .write.upgradeAndCall([
          rollupV8.address,
          implementation,
          encodeFunctionData({ abi: LinethRollupV9Abi, functionName: "reinitializeLineaRollupV10" }),
        ]),
    );

    expect(await rollup.read.CONTRACT_VERSION()).toEqual("9.0");
    expect(await rollup.read.currentDataRollingHash()).toEqual(legacyShnarf);
  });

  // The upgrade leaves the verifier registry and the program keys to the security council.
  it("Sets the RISC-V verifier and the program keys as the security council", async () => {
    const verifier = await rollup.read.verifiers([0n]);
    const programKeys = readFileSync(PROGRAM_KEYS_FILE, "utf8").trim().split(",") as Hex[];

    await expectSuccessfulTransaction(l1PublicClient, rollup.write.unsetVerifierAddress([zeroHash]));
    await expectSuccessfulTransaction(
      l1PublicClient,
      rollup.write.setVerifierAddress([verifier, keccak256(toHex("IntegrationTestTrueVerifier"))]),
    );
    await expectSuccessfulTransaction(l1PublicClient, rollup.write.setProgramKeys([programKeys]));
  });

  it(
    "Finalizes the first RISC-V blocks from the migrated state",
    async () => {
      const [finalization] = await waitForEvents(l1PublicClient, {
        abi: rollup.abi,
        address: rollup.address,
        eventName: "DataFinalizedV4",
        fromBlock: "earliest",
        toBlock: "latest",
        strict: true,
        pollingIntervalMs: 2_000,
        timeoutMs: 6 * MINUTE_MS,
        criteria: async (events) => events.filter((event) => event.args.endBlockNumber > lastPreRiscvBlock),
      });
      const { startBlockNumber, endBlockNumber, finalBlockHash } = finalization.args;

      expect(startBlockNumber).toEqual(lastPreRiscvBlock + 1n);
      expect(finalBlockHash).toEqual((await l2PublicClient.getBlock({ blockNumber: endBlockNumber })).hash);
    },
    7 * MINUTE_MS,
  );
});
