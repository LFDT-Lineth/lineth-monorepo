import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { loadFixture } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import {
  LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES,
  LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
} from "contracts/common/constants/pauseTypes";
import { TestLinethRollup } from "contracts/typechain-types";
import { ethers } from "ethers";
import * as fs from "fs";
import { ethers as hardhatEthers } from "hardhat";
import path from "path";

import {
  ADDRESS_ZERO,
  FALLBACK_OPERATOR_ADDRESS,
  INITIAL_WITHDRAW_LIMIT,
  LINETH_ROLLUP_INITIALIZE_SIGNATURE,
  ONE_DAY_IN_SECONDS,
} from "../../common/constants";
import { deployUpgradableFromFactory } from "../../common/deployment";
import { LinethRollupInitializationData, PauseTypeRole } from "../../common/types";
import {
  deployAddressFilter,
  deployMockYieldManager,
  ensureKzgSetup,
  getAccountsFixture,
  getRoleAddressesFixture,
  submitBlobsAndGetReceipt,
} from "../helpers";

// Written by prover-ray/cmd/contract-fixtures/autoupdate.sh, which `pnpm test` and `coverage` run first (issue #4830):
// each folder is one scenario, a start state and numbered steps. The proofs are real dev-mode proofs from the
// rollup-aggregation guest, so a finalization is accepted only if this contract computes the public inputs the guest
// proved: a layout drift between the contract and the guest fails here.
const FIXTURES_DIR = path.resolve(__dirname, "../../_testData/riscv");

type Start = {
  blockNumber: number;
  blockTimestamp: number;
  blockHash: string;
  chainConfiguration: { value: string; name: string }[];
  chainConfigurationHash: string;
  programKeys: string[];
};

type PublicInputs = {
  endBlockNumber: number;
  endBlockTimestamp: number;
  endL1L2BridgeRollingHash: string;
  endL1L2BridgeRollingHashMessageNumber: number;
  endProcessedFtxNumber: number;
  parentDataRollingHash: string;
  endDataRollingHash: string;
  parentBlockHash: string;
  endBlockHash: string;
  parentSharedBlobCarryOverTailBytes: number;
  finalSharedBlobCarryOverTailBytes: number;
  l2L1TreeDepth: number;
  l2L1Roots: string[];
  filteredAddresses: string[];
  programVks: string[];
  l2MessagingBlocksOffsets: number[];
};

type Finalization = {
  parent: {
    blockTimestamp: number;
    l1RollingHashMessageNumber: number;
    forcedTransactionNumber: number;
  };
  response: { programVk: string; verifierHash: string; proof: string; publicInputs: PublicInputs };
  forcedTransactions: { number: number; rollingHash: string; blockNumberDeadline: number }[];
};

type BlobSubmission = {
  parentDataRollingHash: string;
  storedDataRollingHash: string;
  blobs: { blob: string }[];
};

type CalldataSubmission = {
  compressedData: string;
  parentDataRollingHash: string;
  storedDataRollingHash: string;
};

const readJson = <T>(file: string): T => JSON.parse(fs.readFileSync(file, "utf8")) as T;

ensureKzgSetup();

describe("Lineth Rollup contract: RISC-V contract fixtures", () => {
  const scenarios = fs.existsSync(FIXTURES_DIR) ? fs.readdirSync(FIXTURES_DIR).sort() : [];

  it("Has fixtures to replay", () => {
    // An empty list would pass every scenario below vacuously.
    expect(scenarios, `no scenarios in ${FIXTURES_DIR}: run pnpm run autoupdate`).to.not.be.empty;
  });

  for (const scenario of scenarios) {
    it(`Accepts every submission and finalization of ${scenario}`, async () => {
      const dir = path.join(FIXTURES_DIR, scenario);
      const steps = fs
        .readdirSync(dir)
        .filter((file) => /^\d+-.*\.json$/.test(file))
        .sort();
      const { linethRollup, operator } = await deployForScenario(
        readJson<Start>(path.join(dir, "start.json")),
        steps.map((step) => path.join(dir, step)),
      );

      for (const step of steps) {
        const file = path.join(dir, step);
        if (step.endsWith("-submission-blobs.json")) {
          await submitBlobs(linethRollup, readJson<BlobSubmission>(file));
        } else if (step.endsWith("-submission-calldata.json")) {
          await submitCalldata(linethRollup.connect(operator), readJson<CalldataSubmission>(file));
        } else if (step.endsWith("-finalization.json")) {
          await finalize(linethRollup, operator, readJson<Finalization>(file));
        } else {
          expect.fail(`unknown step ${step} in ${scenario}`);
        }
      }
    });
  }
});

// The rollup starts at the scenario's start state, with the generated dev verifier registered under its own
// VERIFIER_HASH, as the Security Council would register it; finalizations then name it by the response's
// verifierHash, as the Coordinator does, so a prover and verifier that disagree on it fail. The address filter
// holds every address a finalization of the scenario reports as filtered. loadFixture reverts the chain to its
// snapshot, so it runs only here, first.
async function deployForScenario(start: Start, stepFiles: string[]) {
  const { securityCouncil, operator } = await loadFixture(getAccountsFixture);
  const roleAddresses = await loadFixture(getRoleAddressesFixture);

  const filteredAddresses = stepFiles
    .filter((file) => file.endsWith("-finalization.json"))
    .flatMap((file) => readJson<Finalization>(file).response.publicInputs.filteredAddresses);
  const { addressFilter } = await deployAddressFilter(securityCouncil.address, filteredAddresses);

  const verifier = await (
    await hardhatEthers.getContractFactory("TestPlonkVerifierRiscVDev")
  ).deploy(start.chainConfiguration);
  await verifier.waitForDeployment();
  expect(await verifier.getFunction("getChainConfiguration")()).to.equal(start.chainConfigurationHash);
  const verifierHash: string = await verifier.getFunction("VERIFIER_HASH")();

  const initializationData: LinethRollupInitializationData = {
    initialBlockHash: start.blockHash,
    initialL2BlockNumber: BigInt(start.blockNumber),
    genesisTimestamp: BigInt(start.blockTimestamp),
    defaultVerifier: await verifier.getAddress(),
    defaultVerifierHash: verifierHash,
    rateLimitPeriodInSeconds: BigInt(ONE_DAY_IN_SECONDS),
    rateLimitAmountInWei: BigInt(INITIAL_WITHDRAW_LIMIT),
    roleAddresses,
    pauseTypeRoles: LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    unpauseTypeRoles: LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    programKeys: start.programKeys,
    defaultAdmin: securityCouncil.address,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter: await addressFilter.getAddress(),
  };

  const linethRollup = (await deployUpgradableFromFactory(
    "TestLinethRollup",
    [initializationData, FALLBACK_OPERATOR_ADDRESS, await deployMockYieldManager()],
    {
      initializer: LINETH_ROLLUP_INITIALIZE_SIGNATURE,
      unsafeAllow: ["constructor", "incorrect-initializer-order"],
    },
  )) as unknown as TestLinethRollup;

  return { linethRollup, operator };
}

async function submitBlobs(linethRollup: TestLinethRollup, submission: BlobSubmission) {
  await submitBlobsAndGetReceipt({
    linethRollup,
    blobSubmission: [],
    compressedBlobs: submission.blobs.map(({ blob }) => blob),
    parentDataRollingHash: submission.parentDataRollingHash,
    storedDataRollingHash: submission.storedDataRollingHash,
  });
  expect(await linethRollup.dataRollingHashExists(submission.storedDataRollingHash)).to.equal(1n);
}

async function submitCalldata(linethRollup: TestLinethRollup, submission: CalldataSubmission) {
  await linethRollup.submitDataAsCalldata(
    submission.compressedData,
    submission.parentDataRollingHash,
    submission.storedDataRollingHash,
  );
  expect(await linethRollup.dataRollingHashExists(submission.storedDataRollingHash)).to.equal(1n);
}

async function finalize(linethRollup: TestLinethRollup, operator: SignerWithAddress, finalization: Finalization) {
  const { parent, response, forcedTransactions } = finalization;
  const pi = response.publicInputs;

  // The L1 inputs a finalization reads, which the real flow stores from L1 transactions: the L1→L2 rolling hash it
  // ends on, and its forced transactions. The forced-transaction rolling hashes depend on signed transactions the
  // fixtures do not carry, so they are stored directly.
  if (pi.endL1L2BridgeRollingHashMessageNumber > 0) {
    await linethRollup.setRollingHash(pi.endL1L2BridgeRollingHashMessageNumber, pi.endL1L2BridgeRollingHash);
  }
  for (const forcedTransaction of forcedTransactions) {
    expect(await linethRollup.nextForcedTransactionNumber()).to.equal(BigInt(forcedTransaction.number));
    await linethRollup.setForcedTransactionBlockNumber(forcedTransaction.blockNumberDeadline);
    await linethRollup.setForcedTransactionRollingHash(forcedTransaction.number, forcedTransaction.rollingHash);
  }

  await linethRollup.connect(operator).finalizeBlocks(response.proof, response.verifierHash, {
    parentBlockHash: pi.parentBlockHash,
    endBlockNumber: pi.endBlockNumber,
    lastFinalizedTimestamp: parent.blockTimestamp,
    finalTimestamp: pi.endBlockTimestamp,
    lastFinalizedL1RollingHashMessageNumber: parent.l1RollingHashMessageNumber,
    l1RollingHashMessageNumber: pi.endL1L2BridgeRollingHashMessageNumber,
    l2MerkleTreesDepth: pi.l2L1TreeDepth,
    lastFinalizedForcedTransactionNumber: parent.forcedTransactionNumber,
    finalForcedTransactionNumber: pi.endProcessedFtxNumber,
    finalBlockHash: pi.endBlockHash,
    parentDataRollingHash: pi.parentDataRollingHash,
    endDataRollingHash: pi.endDataRollingHash,
    parentDataTailTakeBytes: pi.parentSharedBlobCarryOverTailBytes,
    finalDataTailDiscardBytes: pi.finalSharedBlobCarryOverTailBytes,
    aggregationProgramKey: response.programVk,
    l2MerkleRoots: pi.l2L1Roots,
    filteredAddresses: pi.filteredAddresses,
    programKeys: pi.programVks,
    l2MessagingBlocksOffsets: ethers.solidityPacked(
      pi.l2MessagingBlocksOffsets.map(() => "uint16"),
      pi.l2MessagingBlocksOffsets,
    ),
  });

  expect(await linethRollup.currentL2BlockNumber()).to.equal(BigInt(pi.endBlockNumber));
  expect(await linethRollup.blockHashes(pi.endBlockNumber)).to.equal(pi.endBlockHash);
  expect(await linethRollup.currentDataRollingHash()).to.equal(pi.endDataRollingHash);
  expect(await linethRollup.currentDataTailBytes()).to.equal(BigInt(pi.finalSharedBlobCarryOverTailBytes));
}
