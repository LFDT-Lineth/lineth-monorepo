import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { loadFixture, time as networkTime } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import { AddressFilter, LinethRollup__factory, TestLinethRollup } from "contracts/typechain-types";
import { ethers } from "hardhat";

import {
  expectSuccessfulFinalize,
  expectFailedCustomErrorFinalize,
  ensureKzgSetup,
  getAccountsFixture,
  deployForcedTransactionGatewayForRollup,
  deployLinethRollupFixture,
  sendBlobTransaction,
  deployRevertingVerifier,
  computeExpectedPublicInput,
  computeExpectedPublicInputFromProofData,
  deployPublicInputCapturingVerifier,
  getCapturedPublicInput,
  installCapturingVerifier,
  expectFinalizedState,
  getStateVariableSlot,
  readFinalizedStateFragments,
} from "./../helpers";
import calldataAggregatedProof1To155 from "../../_testData/compressedData/aggregatedProof-1-155.json";
import aggregatedProof1To81 from "../../_testData/compressedData/multipleProofs/aggregatedProof-1-81.json";
import aggregatedProof82To153 from "../../_testData/compressedData/multipleProofs/aggregatedProof-82-153.json";
import blobAggregatedProof1To155 from "../../_testData/compressedDataEip4844/aggregatedProof-1-155.json";
import blobMultipleAggregatedProof1To81 from "../../_testData/compressedDataEip4844/multipleProofs/aggregatedProof-1-81.json";
import blobMultipleAggregatedProof82To153 from "../../_testData/compressedDataEip4844/multipleProofs/aggregatedProof-82-139.json";
ensureKzgSetup();
import l2SendMessageTransaction from "../../_testData/eip1559RlpEncoderTransactions/l2SendMessage.json";
import {
  GENERAL_PAUSE_TYPE,
  HASH_ZERO,
  OPERATOR_ROLE,
  TEST_AGGREGATION_PROGRAM_KEY,
  TEST_PUBLIC_VERIFIER_HASH,
  EMPTY_CALLDATA,
  FINALIZATION_PAUSE_TYPE,
  DEFAULT_LAST_FINALIZED_TIMESTAMP,
  HARDHAT_CHAIN_ID,
  MAX_GAS_LIMIT,
  FORCED_TRANSACTION_FEE,
  MAX_UINT64,
  FORCED_TRANSACTION_SENDER_ROLE,
  SIX_MONTHS_IN_SECONDS,
} from "../../common/constants";
import {
  generateFinalizationData,
  buildForcedTransaction,
  packedFinalizedStateSlot,
  generateRandomBytes,
  buildAccessErrorMessage,
  expectRevertWithCustomError,
  expectRevertWithReason,
  generateParentDataRollingHash,
  generateBlobParentDataRollingHash,
  calculateLastFinalizedState,
  submitCalldataBeforeFinalization,
  proofDataToFinalizationParams,
  getFinalizationStreamPosition,
  expectRevertWhenPaused,
  expectEvent,
} from "../../common/helpers";
import { AggregatedProofData, FinalizationData } from "../../common/types";

const TRUE_VERIFIER_HASH = ethers.id("IntegrationTestTrueVerifier");

describe("Lineth Rollup contract: Finalization", () => {
  let linethRollup: TestLinethRollup;
  let addressFilter: AddressFilter;

  let securityCouncil: SignerWithAddress;
  let operator: SignerWithAddress;
  let nonAuthorizedAccount: SignerWithAddress;

  before(async () => {
    ({ securityCouncil, operator, nonAuthorizedAccount } = await loadFixture(getAccountsFixture));
  });

  beforeEach(async () => {
    ({ linethRollup, addressFilter } = await loadFixture(deployLinethRollupFixture));
  });

  describe("Blocks finalization with proof", () => {
    const messageHash = generateRandomBytes(32);

    beforeEach(async () => {
      await linethRollup.addRollingHash(10, messageHash);
      await linethRollup.setLastFinalizedBlock(0);
    });

    describe("With and without submission data", () => {
      it("Should revert if l1 message number != 0 and has no stored rolling hash (message number 1)", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 1n,
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "MissingRollingHashForMessageNumber", [
          finalizationData.l1RollingHashMessageNumber,
        ]);
      });

      it("Should revert if l1 message number != 0 and has no stored rolling hash (message number above the stored one)", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 11n,
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "MissingRollingHashForMessageNumber", [
          finalizationData.l1RollingHashMessageNumber,
        ]);
      });

      it("Should revert if l1 message number is lower than the last finalized message number", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 10n,
          lastFinalizedL1RollingHashMessageNumber: 11n,
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "L1RollingHashMessageNumberDecreasing", [
          finalizationData.l1RollingHashMessageNumber,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
        ]);
      });

      it("Should revert if the final forced transaction number is lower than the last finalized one", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 0n,
          lastFinalizedForcedTransactionNumber: 2n,
          finalForcedTransactionNumber: 0n,
        });

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "ForcedTransactionNumberDecreasing", [
          finalizationData.finalForcedTransactionNumber,
          finalizationData.lastFinalizedForcedTransactionNumber,
        ]);
      });

      it("Should revert if timestamps are not in sequence", async () => {
        const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
          startIndex: 0,
          finalIndex: 4,
          maxGasLimit: MAX_GAS_LIMIT,
        });

        const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
        const finalizationData = await generateFinalizationData({
          ...proofDataToFinalizationParams({
            proofData,
            shnarfDataGenerator: generateParentDataRollingHash,
            blobParentShnarfIndex: finalIndex,
            isMultiple: false,
          }),
          l1RollingHashMessageNumber: 10n,
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        });

        await linethRollup.setRollingHash(
          calldataAggregatedProof1To155.l1RollingHashMessageNumber,
          calldataAggregatedProof1To155.l1RollingHash,
        );

        await expectFinalizedState(
          linethRollup,
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          BigInt(calldataAggregatedProof1To155.parentAggregationFtxNumber),
        );

        finalizationData.lastFinalizedTimestamp = finalizationData.finalTimestamp + 1n;

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCompressedCall, "FinalizationStateIncorrect", [
          finalizationData.lastFinalizedTimestamp,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          BigInt(calldataAggregatedProof1To155.parentAggregationFtxNumber),
        ]);
      });

      it("Should revert if the final shnarf does not exist", async () => {
        const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
          startIndex: 0,
          finalIndex: 4,
          maxGasLimit: MAX_GAS_LIMIT,
        });

        const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
        const finalizationData = await generateFinalizationData({
          ...proofDataToFinalizationParams({
            proofData,
            shnarfDataGenerator: generateParentDataRollingHash,
            blobParentShnarfIndex: finalIndex,
            isMultiple: false,
          }),
          l1RollingHashMessageNumber: 10n,
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        });

        await linethRollup.setRollingHash(
          calldataAggregatedProof1To155.l1RollingHashMessageNumber,
          calldataAggregatedProof1To155.l1RollingHash,
        );

        // Point the end stream position at a dataRollingHash that was never anchored by a submission.
        finalizationData.endDataRollingHash = generateRandomBytes(32);

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCompressedCall, "FinalDataRollingHashNotAnchored", [
          finalizationData.endDataRollingHash,
        ]);
      });

      it("Should revert if finalizationData.finalTimestamp is greater than the block.timestamp", async () => {
        const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
          startIndex: 0,
          finalIndex: 4,
          maxGasLimit: MAX_GAS_LIMIT,
        });

        const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
        const finalizationData = await generateFinalizationData({
          ...proofDataToFinalizationParams({
            proofData,
            shnarfDataGenerator: generateParentDataRollingHash,
            blobParentShnarfIndex: finalIndex,
            isMultiple: false,
          }),
          l1RollingHashMessageNumber: 10n,
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
          finalTimestamp: BigInt(new Date(new Date().setHours(new Date().getHours() + 2)).getTime()), // Set to 2 hours in the future
        });

        await linethRollup.setRollingHash(
          calldataAggregatedProof1To155.l1RollingHashMessageNumber,
          calldataAggregatedProof1To155.l1RollingHash,
        );

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCompressedCall, "FinalizationInTheFuture", [
          finalizationData.finalTimestamp,
          (await networkTime.latest()) + 1,
        ]);
      });
    });

    describe("Without submission data", () => {
      it("Should revert if the final block hash equals the zero hash", async () => {
        const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
          startIndex: 0,
          finalIndex: 4,
          maxGasLimit: MAX_GAS_LIMIT,
        });

        const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
        const finalizationData = await generateFinalizationData({
          ...proofDataToFinalizationParams({
            proofData,
            shnarfDataGenerator: generateParentDataRollingHash,
            blobParentShnarfIndex: finalIndex,
            isMultiple: false,
          }),
          l1RollingHashMessageNumber: 10n,
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        });

        await linethRollup.setRollingHash(
          calldataAggregatedProof1To155.l1RollingHashMessageNumber,
          calldataAggregatedProof1To155.l1RollingHash,
        );

        finalizationData.finalBlockHash = HASH_ZERO;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "FinalizationBlockHashIsZeroHash");
      });
    });
  });

  describe("Compressed data finalization with proof", () => {
    beforeEach(async () => {
      await linethRollup.setLastFinalizedBlock(0);
    });

    it("Should revert if the caller does not have the OPERATOR_ROLE", async () => {
      const finalizationData = await generateFinalizationData();

      const finalizeCall = linethRollup
        .connect(nonAuthorizedAccount)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
      await expectRevertWithReason(finalizeCall, buildAccessErrorMessage(nonAuthorizedAccount, OPERATOR_ROLE));
    });

    // Parameterized pause type tests for finalization
    const finalizationPauseTypes = [
      { pauseType: GENERAL_PAUSE_TYPE, name: "GENERAL_PAUSE_TYPE" },
      { pauseType: FINALIZATION_PAUSE_TYPE, name: "FINALIZATION_PAUSE_TYPE" },
    ];

    finalizationPauseTypes.forEach(({ pauseType, name }) => {
      it(`Should revert if ${name} is enabled`, async () => {
        const finalizationData = await generateFinalizationData();

        await linethRollup.connect(securityCouncil).pauseByType(pauseType);

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(EMPTY_CALLDATA, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
        await expectRevertWhenPaused(linethRollup, finalizeCall, pauseType);
      });
    });

    it("Should revert if the proof is empty", async () => {
      const finalizationData = await generateFinalizationData();

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(EMPTY_CALLDATA, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "ProofIsEmpty");
    });

    it("Should revert when finalization parentBlockHash does not match the stored block hash", async () => {
      // Submit 4 sets of compressed data setting the correct shnarf in storage
      const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: finalIndex,
          isMultiple: false,
        }),
        lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        parentBlockHash: generateRandomBytes(32),
        aggregatedProof: calldataAggregatedProof1To155.aggregatedProof,
      });

      await linethRollup.setRollingHash(
        calldataAggregatedProof1To155.l1RollingHashMessageNumber,
        calldataAggregatedProof1To155.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData, {
          gasLimit: MAX_GAS_LIMIT,
        });
      await expectRevertWithCustomError(linethRollup, finalizeCall, "StartingBlockHashDoesNotMatch");
    });

    it("Should successfully finalize with only previously submitted data", async () => {
      // Submit 4 sets of compressed data setting the correct shnarf in storage
      const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: calldataAggregatedProof1To155,
          blobParentShnarfIndex: finalIndex,
          shnarfDataGenerator: generateParentDataRollingHash,
          isMultiple: false,
        },
      });
    });

    it("Should revert when no verifier is set for the verifier hash", async () => {
      const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: finalIndex,
          isMultiple: false,
        }),
      });

      await linethRollup.setRollingHash(
        calldataAggregatedProof1To155.l1RollingHashMessageNumber,
        calldataAggregatedProof1To155.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, generateRandomBytes(32), finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidVerifierHash");
    });

    it("Should revert when using a verifier hash that was removed", async () => {
      const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: finalIndex,
          isMultiple: false,
        }),
      });

      await linethRollup.setRollingHash(
        calldataAggregatedProof1To155.l1RollingHashMessageNumber,
        calldataAggregatedProof1To155.l1RollingHash,
      );

      // removing the verifier
      await linethRollup.connect(securityCouncil).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_HASH);

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidVerifierHash");
    });

    it("Should fail when proof does not match", async () => {
      // Until prover integration, use a reverting verifier to assert proof-failure handling.
      const revertingVerifier = await deployRevertingVerifier(0n);
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, TEST_PUBLIC_VERIFIER_HASH);

      const { finalIndex } = await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: finalIndex,
          isMultiple: false,
        }),
      });

      await linethRollup.setRollingHash(
        calldataAggregatedProof1To155.l1RollingHashMessageNumber,
        calldataAggregatedProof1To155.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(aggregatedProof1To81.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofOrProofVerificationRanOutOfGas", [
        "Unknown",
      ]);
    });

    it("Should fail if end dataRollingHash is not anchored when finalizing", async () => {
      await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const proofData = calldataAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: 4,
          isMultiple: false,
        }),
        // Unanchored end stream position.
        endDataRollingHash: generateRandomBytes(32),
      });

      await linethRollup.setRollingHash(
        calldataAggregatedProof1To155.l1RollingHashMessageNumber,
        calldataAggregatedProof1To155.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "FinalDataRollingHashNotAnchored", [
        finalizationData.endDataRollingHash,
      ]);
    });

    it("Should successfully finalize 1-81 and then 82-153 in two separate finalizations", async () => {
      await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        useMultipleProofs: true,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const firstStream = getFinalizationStreamPosition(2, { isMultiple: true });

      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: aggregatedProof1To81,
          blobParentShnarfIndex: 2,
          shnarfDataGenerator: generateParentDataRollingHash,
          isMultiple: true,
        },
      });

      for (const filteredAddress of aggregatedProof82To153.filteredAddresses) {
        await addressFilter.connect(securityCouncil).setFilteredStatus([filteredAddress], true);
      }

      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: aggregatedProof82To153,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateParentDataRollingHash,
          isMultiple: true,
          base: { dataRollingHash: firstStream!.endDataRollingHash, offset: 0n },
        },
      });
    });

    describe("Tail-byte boundary and same-dataRollingHash progression checks", () => {
      // Mirrors the on-chain `MAX_DATA_TAIL_BYTES` constant (130_046) in LinethRollupBase.sol.
      const MAX_DATA_TAIL_BYTES = 130_046n;

      // Directly wires up the live DA stream position (via the TestLinethRollup test-only setters)
      // rather than going through a real submission + finalization, so these checks are independent
      // of any particular proof/compressed-data fixture. `sameEndDataRollingHash` controls whether
      // this finalization lands in the same-dataRollingHash branch (triggers InvalidDataTailProgression)
      // or a normal continuity branch (only the range checks apply).
      // These checks only exercise storage-level guards (continuity/range/progression) independent of
      // the actual proof contents, so a verifier that always succeeds is used in place of the real
      // PLONK verifier (which only accepts a proof matching the exact public input it was generated
      // for) to avoid coupling these tests to any specific compressed-data/proof fixture.

      async function setUpTailBytesFixture(
        parentDataTailTakeBytes: bigint,
        options: { sameEndDataRollingHash?: boolean } = {},
      ) {
        const { sameEndDataRollingHash = false } = options;

        const trueVerifierFactory = await ethers.getContractFactory("IntegrationTestTrueVerifier");
        const trueVerifier = await trueVerifierFactory.deploy();
        await trueVerifier.waitForDeployment();
        await linethRollup
          .connect(securityCouncil)
          .setVerifierAddress(await trueVerifier.getAddress(), TRUE_VERIFIER_HASH);

        const parentDataRollingHash = generateRandomBytes(32);
        const endDataRollingHash = sameEndDataRollingHash ? parentDataRollingHash : generateRandomBytes(32);

        await linethRollup.setCurrentDataPosition(parentDataRollingHash, parentDataTailTakeBytes);
        await linethRollup.setupParentDataRollingHash(endDataRollingHash);

        const parentBlockHash = await linethRollup.blockHashes(await linethRollup.currentL2BlockNumber());

        const finalizationData = await generateFinalizationData({
          parentBlockHash,
          parentDataRollingHash,
          endDataRollingHash,
          parentDataTailTakeBytes,
        });

        await linethRollup.setRollingHash(finalizationData.l1RollingHashMessageNumber, generateRandomBytes(32));

        await linethRollup.setLastFinalizedState(
          finalizationData.lastFinalizedTimestamp,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          finalizationData.lastFinalizedForcedTransactionNumber,
        );

        return finalizationData;
      }

      function finalize(finalizationData: Awaited<ReturnType<typeof setUpTailBytesFixture>>) {
        return linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TRUE_VERIFIER_HASH, finalizationData);
      }

      it("Should accept parentDataTailTakeBytes at the MAX_DATA_TAIL_BYTES boundary", async () => {
        const finalizationData = await setUpTailBytesFixture(MAX_DATA_TAIL_BYTES);
        finalizationData.finalDataTailDiscardBytes = 0n;

        await expect(finalize(finalizationData)).to.not.be.reverted;
        expect(await linethRollup.currentDataTailBytes()).to.equal(0n);
      });

      it("Should revert with DataTailBytesOutOfRange when parentDataTailTakeBytes exceeds the MAX_DATA_TAIL_BYTES boundary", async () => {
        const finalizationData = await setUpTailBytesFixture(MAX_DATA_TAIL_BYTES + 1n);
        finalizationData.finalDataTailDiscardBytes = 0n;

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "DataTailBytesOutOfRange", [
          MAX_DATA_TAIL_BYTES + 1n,
        ]);
      });

      it("Should accept finalDataTailDiscardBytes at the MAX_DATA_TAIL_BYTES boundary", async () => {
        const finalizationData = await setUpTailBytesFixture(0n);
        finalizationData.finalDataTailDiscardBytes = MAX_DATA_TAIL_BYTES;

        await expect(finalize(finalizationData)).to.not.be.reverted;
        expect(await linethRollup.currentDataTailBytes()).to.equal(MAX_DATA_TAIL_BYTES);
      });

      it("Should revert with DataTailBytesOutOfRange when finalDataTailDiscardBytes exceeds the MAX_DATA_TAIL_BYTES boundary", async () => {
        const finalizationData = await setUpTailBytesFixture(0n);
        finalizationData.finalDataTailDiscardBytes = MAX_DATA_TAIL_BYTES + 1n;

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "DataTailBytesOutOfRange", [
          MAX_DATA_TAIL_BYTES + 1n,
        ]);
      });

      it("Should revert with InvalidDataTailProgression when parentDataTailTakeBytes does not exceed finalDataTailDiscardBytes on a same-dataRollingHash finalization", async () => {
        const finalizationData = await setUpTailBytesFixture(50n, { sameEndDataRollingHash: true });
        finalizationData.finalDataTailDiscardBytes = 50n;

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "InvalidDataTailProgression", [
          50n,
          50n,
        ]);
      });

      it("Should revert with InvalidDataTailProgression when parentDataTailTakeBytes is less than finalDataTailDiscardBytes on a same-dataRollingHash finalization", async () => {
        const finalizationData = await setUpTailBytesFixture(50n, { sameEndDataRollingHash: true });
        finalizationData.finalDataTailDiscardBytes = 60n;

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "InvalidDataTailProgression", [
          50n,
          60n,
        ]);
      });

      it("Should succeed and advance currentDataTailBytes when parentDataTailTakeBytes exceeds finalDataTailDiscardBytes on a same-dataRollingHash finalization", async () => {
        const finalizationData = await setUpTailBytesFixture(50n, { sameEndDataRollingHash: true });
        finalizationData.finalDataTailDiscardBytes = 10n;

        await expect(finalize(finalizationData)).to.not.be.reverted;
        expect(await linethRollup.currentDataTailBytes()).to.equal(10n);
      });
    });

    it("Should succeed when sending with pure calldata", async () => {
      await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        useMultipleProofs: true,
        maxGasLimit: MAX_GAS_LIMIT,
      });
      await linethRollup.setRollingHash(
        aggregatedProof1To81.l1RollingHashMessageNumber,
        aggregatedProof1To81.l1RollingHash,
      );

      // The real verifier cannot accept the pre-generated proof against the current public input layout.
      const capturingVerifier = await installCapturingVerifier(linethRollup);

      const linethRollupAddress = await linethRollup.getAddress();

      const { maxFeePerGas, maxPriorityFeePerGas } = await ethers.provider.getFeeData();

      const proofData = aggregatedProof1To81 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: 2,
          isMultiple: true,
        }),
      });

      const encodedCall = LinethRollup__factory.createInterface().encodeFunctionData("finalizeBlocks", [
        aggregatedProof1To81.aggregatedProof,
        TEST_PUBLIC_VERIFIER_HASH,
        finalizationData,
      ]);

      const transaction = {
        data: encodedCall,
        maxPriorityFeePerGas: maxPriorityFeePerGas!,
        maxFeePerGas: maxFeePerGas!,
        to: linethRollupAddress,
        chainId: 31337,
        value: 0,
        gasLimit: 5_000_000,
      };

      await expect(operator.sendTransaction(transaction)).to.not.be.reverted;

      expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
        computeExpectedPublicInputFromProofData(finalizationData, proofData),
      );
    });

    // TODO: decide on removing - not really applicable anymore
    it.skip("Should fail when sending with wrong merkle root location", async () => {
      await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        useMultipleProofs: true,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      await linethRollup.setRollingHash(
        aggregatedProof1To81.l1RollingHashMessageNumber,
        aggregatedProof1To81.l1RollingHash,
      );

      const linethRollupAddress = await linethRollup.getAddress();

      const { maxFeePerGas, maxPriorityFeePerGas } = await ethers.provider.getFeeData();

      // This contains the Merkle roots length for public input at a specific location and a contrived pointer to an alternate location.
      const encodedCall =
        "0x4abc041c0000000000000000000000000000000000000000000000000000000000000060000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000003e00000000000000000000000000000000000000000000000000000000000000360008e483358dc0ac1d3f6a27b43f6332e88c4196151b2a1ce6c8575013cec2cbe2f666e5649165dfc5a88ede985203341f5910ec2f4e3d4e9fa2a0a2621e4b0a70a91e0f995a8d754a3ddec1698800be83da8815650488540d2ffb699eaf3518d14bff479974f1f5f8bef7687f89c6301247cd92a4ccfa76a868bd24090a670f20eb06513431e74411648ab8c02a270353146bc759451d00cf2a59477d6106b9d11df3e18bca0d3a36951e31699b21a73e22a77fb7fe43a33b717a23dd06a889a102e4143d1e024e053e4318f903c3dbd0ec0f6e49672dd0ccb10749ac00adaf311149a24bf2c2ee4cfe7ed1db713526c6f7c0893f2ec153e5f55a4b390ce135a0d3ebe372c1beea8142afebdc96fe2764b8b5a33efc0457b9ad65f678c8b9ede196eb1fe34a82e0f370fe1d53e5cfc34bc77f38a64eddbb74f6530a82feb0e0a148de4d309b179697ff8a3c97a5516a1bbffc36d8cf153e9f5ee8fdc98002fd1136a2a12603aa1c7a985b34c5dc6774a5efd6270eac180406b4f03c7ef08eee428bb45d04a3c6635a0225aae76c0522049df5080045629cd6a686c2d50d8b7fe10e6facded652c8d75d4a67d5f8f4c3c6b491f44cc23c307064ec94f7c3a44eb1d1dcd369464960e54a88ad3f9edbdd818f2ac711d6c8f49efe224fb2616f2ac0005ca0c753c801d9e2df1133cdd4de5e54554197ac3e2f42d0b140261a12796050d64ec14bb22355173d157a7a2a9a5c0a20d47430819b4c106fda54923f9bf273cbc4145962e07b853279e64e198d3da5919814935c4cf12ffc03128d0e4fc24e8f35180d257253c0ce33725cb665a81141f16418fb20cf2abb96fa65a03bc0fa8e1e842123e2a2590f423e34c1db2c51c9e872ea41942d44d94d735cf8b4b0ccc265c6bdc41dd6f1167da133450a5ea0c07ea4704c9ca377cd201d8a63f932f7d4c9edb88269008bfe08d91d576cbf1a46c2da88b13d2a38e68f66f330552114f37a226c38ed3a9acd35b75f5852e6879eb3c8746ed2676f9e3957d32bbee1493ac055f03a56e964c4ea278d323abde55b36439b5460897771bf5ef3be1992448a5479f3515d5605d403a51391c6c6db94a90b3353aa956a5ba6f7b951fee2b7657ab431f90220c84820c2db8e4b57eaa5c3ea13e8d1f4ed31b9434c5df5c083dbb24fdf9dc5a64ba7416e6d154e6b17727a3acaa9f59820e926196efd232072ead6777750dc20232d1cee8dc9a395c2d350df4bbaa5096c6f59b214dcecd00000000000000000000000000000000000000000000000000000000000000519562fa89830a0ba0063a636ca96e52ce2f032b855336c95dd788321f4e1934190eacb8ed649249b3ec6efd9fbd6ffebe1b325b53380a91f7d689bfc1aff3b6dcf0f26782f7afb93f926cacb145f55530714f20b1356725e3971dc99e0ef8b59101216d3e1700c3a0d5115686fa51caa982cb4e002a5bb9f9488c9c44e4d9a3042d2f290de42ce8ea03cf8ac09288166932f174cb069ff8147c95ed6374e4e6cb00000000000000000000000000000000000000000000000000000000645580d1000000000000000000000000000000000000000000000000000000006455a7e10000000000000000000000000000000000000000000000000000000000000000dc8e70637c1048e1e0406c4ed6fab51a7489ccb52f37ddd2c135cb1aa18ec69700000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000001000000000000000000000000000000000000000000000000000000000000000500000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000002e000000000000000000000000000000000000000000000000000000000000002a000000000000000000000000000000000000000000000000000000000000000016de197db892fd7d3fe0a389452dae0c5d0520e23d18ad20327546e2189a7e3f1000000000000000000000000000000000000000000000000000000000000000e00000000000000000000000fffff000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000100000000000000000000000000000000000000000000000000000001cafecafe";
      const transaction = {
        data: encodedCall,
        maxPriorityFeePerGas: maxPriorityFeePerGas!,
        maxFeePerGas: maxFeePerGas!,
        to: linethRollupAddress,
        chainId: HARDHAT_CHAIN_ID,
        value: 0,
        gasLimit: 5_000_000,
      };

      await expectRevertWithCustomError(linethRollup, operator.sendTransaction(transaction), "InvalidProof");
    });

    it("Should fail to finalize with extra merkle roots", async () => {
      // Until prover integration, assert failure via a reverting verifier when public input diverges.
      const revertingVerifier = await deployRevertingVerifier(0n);
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, TEST_PUBLIC_VERIFIER_HASH);

      await submitCalldataBeforeFinalization(linethRollup.connect(operator), {
        startIndex: 0,
        finalIndex: 4,
        useMultipleProofs: true,
        maxGasLimit: MAX_GAS_LIMIT,
      });

      const merkleRoots = [...aggregatedProof1To81.l2MerkleRoots, generateRandomBytes(32)];

      const proofData = aggregatedProof1To81 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateParentDataRollingHash,
          blobParentShnarfIndex: 2,
          isMultiple: true,
        }),
        l2MerkleRoots: merkleRoots,
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(
        aggregatedProof1To81.l1RollingHashMessageNumber,
        aggregatedProof1To81.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(aggregatedProof1To81.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofOrProofVerificationRanOutOfGas", [
        "Unknown",
      ]);
    });
  });

  describe("Packed finalized state", () => {
    // Uses an always-true verifier or the public input capturing verifier (the proof is irrelevant here) so these
    // tests only exercise the finalized state handling and the public input computation.
    const CAPTURING_VERIFIER_HASH = ethers.id("PublicInputCapturingVerifier");
    const PROOF = calldataAggregatedProof1To155.aggregatedProof;

    let capturingVerifier: string;

    beforeEach(async () => {
      const trueVerifier = await (await ethers.getContractFactory("IntegrationTestTrueVerifier")).deploy();
      await trueVerifier.waitForDeployment();
      await linethRollup
        .connect(securityCouncil)
        .setVerifierAddress(await trueVerifier.getAddress(), TRUE_VERIFIER_HASH);

      capturingVerifier = await deployPublicInputCapturingVerifier(CAPTURING_VERIFIER_HASH);
      await linethRollup.connect(securityCouncil).setVerifierAddress(capturingVerifier, CAPTURING_VERIFIER_HASH);
    });

    /**
     * Builds finalization data that finalizes successfully on top of the current live state: continues the live
     * data rolling hash, anchors a fresh end data rolling hash and uses the stored block hash as the parent.
     */
    async function buildFinalizationData(overrides: Partial<FinalizationData> = {}): Promise<FinalizationData> {
      const parentDataRollingHash = await linethRollup.currentDataRollingHash();
      const endDataRollingHash = generateRandomBytes(32);
      await linethRollup.setupParentDataRollingHash(endDataRollingHash);

      return generateFinalizationData({
        parentBlockHash: await linethRollup.blockHashes(await linethRollup.currentL2BlockNumber()),
        parentDataRollingHash,
        endDataRollingHash,
        parentDataTailTakeBytes: await linethRollup.currentDataTailBytes(),
        lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        ...overrides,
      });
    }

    const finalize = (finalizationData: FinalizationData, verifierHash = TRUE_VERIFIER_HASH) =>
      linethRollup.connect(operator).finalizeBlocks(PROOF, verifierHash, finalizationData);

    it("Should store the packed state with each field in its position after finalization", async () => {
      const forcedTransactionRollingHash = generateRandomBytes(32);
      await linethRollup.setRollingHash(10n, generateRandomBytes(32));
      await linethRollup.setForcedTransactionRollingHash(2n, forcedTransactionRollingHash);

      const finalizationData = await buildFinalizationData({
        l1RollingHashMessageNumber: 10n,
        finalForcedTransactionNumber: 2n,
      });

      await expectEvent(linethRollup, finalize(finalizationData), "FinalizedStateUpdated", [
        finalizationData.endBlockNumber,
        finalizationData.finalTimestamp,
        10n,
        2n,
      ]);

      await expectFinalizedState(linethRollup, finalizationData.finalTimestamp, 10n, 2n);
    });

    it("Should carry forward the last finalized message number when l1RollingHashMessageNumber is 0", async () => {
      await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 1n);
      await linethRollup.setForcedTransactionRollingHash(1n, generateRandomBytes(32));

      const finalizationData = await buildFinalizationData({
        l1RollingHashMessageNumber: 0n,
        lastFinalizedL1RollingHashMessageNumber: 7n,
        lastFinalizedForcedTransactionNumber: 1n,
        finalForcedTransactionNumber: 1n,
      });

      await expectEvent(linethRollup, finalize(finalizationData), "FinalizedStateUpdated", [
        finalizationData.endBlockNumber,
        finalizationData.finalTimestamp,
        7n,
        1n,
      ]);

      await expectFinalizedState(linethRollup, finalizationData.finalTimestamp, 7n, 1n);
    });

    describe("Censorship check at the uint64 maximum", () => {
      const forcedTransactionL2BlockNumbersSlot = async () =>
        getStateVariableSlot(
          "src/_testing/unit/rollup/TestLinethRollup.sol:TestLinethRollup",
          "forcedTransactionL2BlockNumbers",
        );

      const mappingEntrySlot = (key: bigint, slot: bigint) =>
        BigInt(ethers.keccak256(ethers.AbiCoder.defaultAbiCoder().encode(["uint256", "uint256"], [key, slot])));

      it("Should not wrap finalForcedTransactionNumber + 1 to slot 0 when it is the uint64 maximum", async () => {
        const slot = await forcedTransactionL2BlockNumbersSlot();
        await linethRollup.setForcedTransactionRollingHash(MAX_UINT64, generateRandomBytes(32));

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          lastFinalizedForcedTransactionNumber: 0n,
          finalForcedTransactionNumber: MAX_UINT64,
        });

        // A wrapped check would read forcedTransactionL2BlockNumbers[0] (<= endBlockNumber, non-zero) and revert.
        await linethRollup.setSlotValue(mappingEntrySlot(0n, slot), 1n);
        expect(await linethRollup.forcedTransactionL2BlockNumbers(0n)).to.equal(1n);
        expect(finalizationData.endBlockNumber).to.be.greaterThan(1n);

        await expect(finalize(finalizationData)).to.not.be.reverted;
        await expectFinalizedState(linethRollup, finalizationData.finalTimestamp, 0n, MAX_UINT64);
      });

      it("Should check forcedTransactionL2BlockNumbers[2^64] (not [0]) when finalForcedTransactionNumber is the uint64 maximum", async () => {
        const slot = await forcedTransactionL2BlockNumbersSlot();
        await linethRollup.setForcedTransactionRollingHash(MAX_UINT64, generateRandomBytes(32));

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          lastFinalizedForcedTransactionNumber: 0n,
          finalForcedTransactionNumber: MAX_UINT64,
        });

        await linethRollup.setSlotValue(mappingEntrySlot(MAX_UINT64 + 1n, slot), 1n);

        await expectRevertWithCustomError(
          linethRollup,
          finalize(finalizationData),
          "FinalizationDataMissingForcedTransaction",
          [MAX_UINT64 + 1n],
        );
      });
    });

    describe("Legacy hash migration fallback", () => {
      const messageNumber = 7n;
      const forcedTransactionNumber = 1n;

      async function finalizeTwiceAndExpectPackedState(
        firstFinalizationData: FinalizationData,
        expectedMessageNumber: bigint,
        expectedForcedTransactionNumber: bigint,
      ) {
        // Before the first finalization the raw slot still holds the 256-bit legacy hash (upper 64 bits set).
        expect(BigInt(await linethRollup.getRawFinalizedStateSlot()) >> 192n).to.not.equal(0n);

        await finalize(firstFinalizationData);

        // The slot was rewritten in the packed format.
        await expectFinalizedState(
          linethRollup,
          firstFinalizationData.finalTimestamp,
          expectedMessageNumber,
          expectedForcedTransactionNumber,
        );

        // A second finalization authenticates through the packed path (no legacy hash remains).
        const secondFinalizationData = await buildFinalizationData({
          endBlockNumber: firstFinalizationData.endBlockNumber + 100n,
          lastFinalizedTimestamp: firstFinalizationData.finalTimestamp,
          finalTimestamp: BigInt(await networkTime.latest()),
          l1RollingHashMessageNumber: expectedMessageNumber,
          lastFinalizedL1RollingHashMessageNumber: expectedMessageNumber,
          lastFinalizedForcedTransactionNumber: expectedForcedTransactionNumber,
          finalForcedTransactionNumber: expectedForcedTransactionNumber,
        });

        await expect(finalize(secondFinalizationData)).to.not.be.reverted;
        await expectFinalizedState(
          linethRollup,
          secondFinalizationData.finalTimestamp,
          expectedMessageNumber,
          expectedForcedTransactionNumber,
        );
      }

      it("Should finalize from a legacy hash state with non-zero numbers and rewrite the slot as packed", async () => {
        const messageRollingHash = generateRandomBytes(32);
        const forcedTransactionRollingHash = generateRandomBytes(32);
        await linethRollup.setRollingHash(messageNumber, messageRollingHash);
        await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
        await linethRollup.setLegacyLastFinalizedState(
          messageNumber,
          messageRollingHash,
          forcedTransactionNumber,
          forcedTransactionRollingHash,
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
        );
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(
          calculateLastFinalizedState(
            messageNumber,
            messageRollingHash,
            forcedTransactionNumber,
            forcedTransactionRollingHash,
            DEFAULT_LAST_FINALIZED_TIMESTAMP,
          ),
        );

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: messageNumber,
          lastFinalizedL1RollingHashMessageNumber: messageNumber,
          lastFinalizedForcedTransactionNumber: forcedTransactionNumber,
          finalForcedTransactionNumber: forcedTransactionNumber,
        });

        await finalizeTwiceAndExpectPackedState(finalizationData, messageNumber, forcedTransactionNumber);
      });

      it("Should finalize from a legacy hash state with zero numbers and rewrite the slot as packed", async () => {
        await linethRollup.setLegacyLastFinalizedState(0n, HASH_ZERO, 0n, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP);
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(
          calculateLastFinalizedState(0n, HASH_ZERO, 0n, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP),
        );

        // l1RollingHashMessageNumber 0: carries forward message number 0.
        const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 0n });

        await finalizeTwiceAndExpectPackedState(finalizationData, 0n, 0n);
      });

      it("Should accept any calldata parentBlockHash on the migration finalization only", async () => {
        await linethRollup.setLegacyLastFinalizedState(0n, HASH_ZERO, 0n, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP);

        // No stored block hash for the legacy parent: the continuity check is skipped.
        const migrationFinalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          parentBlockHash: generateRandomBytes(32),
        });
        await expect(finalize(migrationFinalizationData)).to.not.be.reverted;

        // Packed state from now on: a mismatching parentBlockHash reverts again.
        const nextFinalizationData = await buildFinalizationData({
          endBlockNumber: migrationFinalizationData.endBlockNumber + 100n,
          lastFinalizedTimestamp: migrationFinalizationData.finalTimestamp,
          finalTimestamp: BigInt(await networkTime.latest()),
          l1RollingHashMessageNumber: 0n,
          parentBlockHash: generateRandomBytes(32),
        });
        await expectRevertWithCustomError(
          linethRollup,
          finalize(nextFinalizationData),
          "StartingBlockHashDoesNotMatch",
        );
      });

      it("Should keep working end to end after the migration finalization: exact packed slot, second finalization, liveness recovery and gateway submit", async () => {
        const messageRollingHash = generateRandomBytes(32);
        const forcedTransactionRollingHash = generateRandomBytes(32);
        await linethRollup.setRollingHash(messageNumber, messageRollingHash);
        await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
        await linethRollup.setLegacyLastFinalizedState(
          messageNumber,
          messageRollingHash,
          forcedTransactionNumber,
          forcedTransactionRollingHash,
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
        );
        // The legacy hash occupies all 256 bits, including the upper 64.
        expect(BigInt(await linethRollup.getRawFinalizedStateSlot()) >> 192n).to.not.equal(0n);

        const firstFinalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: messageNumber,
          lastFinalizedL1RollingHashMessageNumber: messageNumber,
          lastFinalizedForcedTransactionNumber: forcedTransactionNumber,
          finalForcedTransactionNumber: forcedTransactionNumber,
        });
        await finalize(firstFinalizationData);

        // Exactly the packed word: the stale legacy upper bits are gone.
        const packedWord = packedFinalizedStateSlot(
          firstFinalizationData.finalTimestamp,
          messageNumber,
          forcedTransactionNumber,
        );
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(packedWord);
        expect(BigInt(await linethRollup.getRawFinalizedStateSlot()) >> 192n).to.equal(0n);

        // A second finalization authenticates through the packed branch.
        const secondFinalizationData = await buildFinalizationData({
          endBlockNumber: firstFinalizationData.endBlockNumber + 100n,
          lastFinalizedTimestamp: firstFinalizationData.finalTimestamp,
          finalTimestamp: BigInt(await networkTime.latest()),
          l1RollingHashMessageNumber: messageNumber,
          lastFinalizedL1RollingHashMessageNumber: messageNumber,
          lastFinalizedForcedTransactionNumber: forcedTransactionNumber,
          finalForcedTransactionNumber: forcedTransactionNumber,
        });
        await expect(finalize(secondFinalizationData)).to.not.be.reverted;
        const state = await readFinalizedStateFragments(linethRollup);
        expect(state).to.deep.equal([secondFinalizationData.finalTimestamp, messageNumber, forcedTransactionNumber]);
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(
          packedFinalizedStateSlot(secondFinalizationData.finalTimestamp, messageNumber, forcedTransactionNumber),
        );

        // The forced transaction gateway accepts the getter values.
        const forcedTransactionGateway = await deployForcedTransactionGatewayForRollup(
          linethRollup,
          addressFilter,
          securityCouncil.address,
        );
        await linethRollup
          .connect(securityCouncil)
          .grantRole(FORCED_TRANSACTION_SENDER_ROLE, await forcedTransactionGateway.getAddress());
        await expect(
          forcedTransactionGateway.submitForcedTransaction(
            buildForcedTransaction(l2SendMessageTransaction.result),
            { timestamp: state[0], messageNumber: state[1], forcedTransactionNumber: state[2] },
            { value: await linethRollup.forcedTransactionFeeInWei() },
          ),
        ).to.not.be.reverted;

        // Liveness recovery accepts the getter values once six months have passed.
        await networkTime.increase(SIX_MONTHS_IN_SECONDS);
        await expectEvent(
          linethRollup,
          linethRollup.setLivenessRecoveryOperator(state[0], state[1], state[2]),
          "LivenessRecoveryOperatorRoleGranted",
        );
      });

      it("Should revert if the legacy state's rolling hashes differ from the stored mappings", async () => {
        await linethRollup.setRollingHash(messageNumber, generateRandomBytes(32));
        await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, generateRandomBytes(32));
        await linethRollup.setLegacyLastFinalizedState(
          messageNumber,
          generateRandomBytes(32),
          forcedTransactionNumber,
          generateRandomBytes(32),
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
        );
        const storedRawSlot = await linethRollup.getRawFinalizedStateSlot();

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: messageNumber,
          lastFinalizedL1RollingHashMessageNumber: messageNumber,
          lastFinalizedForcedTransactionNumber: forcedTransactionNumber,
          finalForcedTransactionNumber: forcedTransactionNumber,
        });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "FinalizationStateIncorrect", [
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
          messageNumber,
          forcedTransactionNumber,
        ]);
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(storedRawSlot);
      });

      it("Should reject the three getter fragments of the legacy hash in finalizeBlocks", async () => {
        const messageRollingHash = generateRandomBytes(32);
        const forcedTransactionRollingHash = generateRandomBytes(32);
        await linethRollup.setRollingHash(messageNumber, messageRollingHash);
        await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
        await linethRollup.setLegacyLastFinalizedState(
          messageNumber,
          messageRollingHash,
          forcedTransactionNumber,
          forcedTransactionRollingHash,
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
        );
        const storedRawSlot = await linethRollup.getRawFinalizedStateSlot();
        const [timestamp, fragmentMessageNumber, fragmentForcedTransactionNumber] =
          await readFinalizedStateFragments(linethRollup);

        // Make every other pre-check pass so only the state authentication can fail.
        await linethRollup.setRollingHash(fragmentMessageNumber, generateRandomBytes(32));
        await linethRollup.setForcedTransactionRollingHash(fragmentForcedTransactionNumber, generateRandomBytes(32));

        const finalizationData = await buildFinalizationData({
          lastFinalizedTimestamp: timestamp,
          lastFinalizedL1RollingHashMessageNumber: fragmentMessageNumber,
          l1RollingHashMessageNumber: fragmentMessageNumber,
          lastFinalizedForcedTransactionNumber: fragmentForcedTransactionNumber,
          finalForcedTransactionNumber: fragmentForcedTransactionNumber,
        });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "FinalizationStateIncorrect", [
          timestamp,
          fragmentMessageNumber,
          fragmentForcedTransactionNumber,
        ]);
        expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(storedRawSlot);
      });

      it("Should not fall back to the legacy hash once the state is packed", async () => {
        const messageRollingHash = generateRandomBytes(32);
        const forcedTransactionRollingHash = generateRandomBytes(32);
        await linethRollup.setRollingHash(messageNumber, messageRollingHash);
        await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
        await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP + 1n, 8n, 2n);
        await linethRollup.setRollingHash(8n, generateRandomBytes(32));
        await linethRollup.setForcedTransactionRollingHash(2n, generateRandomBytes(32));

        // Values that are consistent with mappings for a legacy interpretation, but not with the packed state.
        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: messageNumber,
          lastFinalizedL1RollingHashMessageNumber: messageNumber,
          lastFinalizedForcedTransactionNumber: forcedTransactionNumber,
          finalForcedTransactionNumber: forcedTransactionNumber,
        });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "FinalizationStateIncorrect", [
          DEFAULT_LAST_FINALIZED_TIMESTAMP,
          messageNumber,
          forcedTransactionNumber,
        ]);
        await expectFinalizedState(linethRollup, DEFAULT_LAST_FINALIZED_TIMESTAMP + 1n, 8n, 2n);
      });
    });

    it("Should revert with the exact supplied values if the 3 last finalized fields are wrong", async () => {
      await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 1n);
      await linethRollup.setForcedTransactionRollingHash(1n, generateRandomBytes(32));
      await linethRollup.setForcedTransactionRollingHash(2n, generateRandomBytes(32));

      const base = {
        l1RollingHashMessageNumber: 10n,
        lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        lastFinalizedL1RollingHashMessageNumber: 7n,
        lastFinalizedForcedTransactionNumber: 1n,
        finalForcedTransactionNumber: 2n,
      };
      await linethRollup.setRollingHash(10n, generateRandomBytes(32));
      await linethRollup.setRollingHash(8n, generateRandomBytes(32));

      for (const wrong of [
        { lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP + 1n },
        { lastFinalizedL1RollingHashMessageNumber: 8n },
        { lastFinalizedForcedTransactionNumber: 2n },
      ]) {
        const finalizationData = await buildFinalizationData({ ...base, ...wrong });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "FinalizationStateIncorrect", [
          finalizationData.lastFinalizedTimestamp,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          finalizationData.lastFinalizedForcedTransactionNumber,
        ]);
      }
    });

    describe("Public input hashes are looked up from storage", () => {
      it("Should use zero hashes when l1RollingHashMessageNumber and the forced transaction numbers are 0", async () => {
        await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 0n);
        // Message number 0 is the "no transition" marker: its entry must never be read.
        // Forced transaction number 0 is not a marker and has no special case: its never-written entry is read as-is.
        await linethRollup.setRollingHash(0n, generateRandomBytes(32));

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          lastFinalizedL1RollingHashMessageNumber: 7n,
          lastFinalizedForcedTransactionNumber: 0n,
          finalForcedTransactionNumber: 0n,
        });

        await finalize(finalizationData, CAPTURING_VERIFIER_HASH);

        expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
          computeExpectedPublicInput(finalizationData, HASH_ZERO, HASH_ZERO, HASH_ZERO),
        );
      });

      it("Should use the stored rolling hashes for the non-zero message and forced transaction numbers", async () => {
        const l1RollingHash = generateRandomBytes(32);
        const lastFinalizedForcedTransactionRollingHash = generateRandomBytes(32);
        const finalForcedTransactionRollingHash = generateRandomBytes(32);
        await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 1n);
        await linethRollup.setRollingHash(10n, l1RollingHash);
        await linethRollup.setForcedTransactionRollingHash(1n, lastFinalizedForcedTransactionRollingHash);
        await linethRollup.setForcedTransactionRollingHash(2n, finalForcedTransactionRollingHash);

        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 10n,
          lastFinalizedL1RollingHashMessageNumber: 7n,
          lastFinalizedForcedTransactionNumber: 1n,
          finalForcedTransactionNumber: 2n,
        });

        await finalize(finalizationData, CAPTURING_VERIFIER_HASH);

        expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
          computeExpectedPublicInput(
            finalizationData,
            l1RollingHash,
            lastFinalizedForcedTransactionRollingHash,
            finalForcedTransactionRollingHash,
          ),
        );
      });

      it("Should revert with MissingRollingHashForMessageNumber if the non-zero message number has no stored rolling hash", async () => {
        const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 10n });

        await expectRevertWithCustomError(
          linethRollup,
          finalize(finalizationData),
          "MissingRollingHashForMessageNumber",
          [10n],
        );
      });
    });

    describe("uint64 struct fields", () => {
      // FinalizationDataV5 static word indexes of the uint64 fields.
      const UINT64_FIELDS = [
        { name: "lastFinalizedTimestamp", index: 2 },
        { name: "finalTimestamp", index: 3 },
        { name: "lastFinalizedL1RollingHashMessageNumber", index: 4 },
        { name: "l1RollingHashMessageNumber", index: 5 },
        { name: "lastFinalizedForcedTransactionNumber", index: 7 },
        { name: "finalForcedTransactionNumber", index: 8 },
      ];

      for (const { name, index } of UINT64_FIELDS) {
        it(`Should reject a ${name} larger than uint64 max in raw calldata`, async () => {
          await linethRollup.setRollingHash(10n, generateRandomBytes(32));
          // One second in the past so the simulated control call (which runs at the latest block time) is valid too.
          const finalizationData = await buildFinalizationData({
            l1RollingHashMessageNumber: 10n,
            finalTimestamp: BigInt((await networkTime.latest()) - 1),
          });

          const encoded = linethRollup.interface.encodeFunctionData("finalizeBlocks", [
            PROOF,
            TRUE_VERIFIER_HASH,
            finalizationData,
          ]);

          // Control: the unmodified calldata is accepted (simulated, so the state is untouched for the real attempt).
          await operator.call({ to: await linethRollup.getAddress(), data: encoded });

          // Locate the struct (dynamic: its offset is the 3rd argument) and overwrite the field with 2^64.
          const data = ethers.getBytes(encoded);
          const structStart = 4 + Number(BigInt(ethers.hexlify(data.slice(4 + 64, 4 + 96))));
          const fieldStart = structStart + index * 32;
          data.set(ethers.getBytes(ethers.toBeHex(MAX_UINT64 + 1n, 32)), fieldStart);

          await expect(
            operator.sendTransaction({ to: await linethRollup.getAddress(), data: ethers.hexlify(data) }),
          ).to.be.revertedWithoutReason();
        });
      }
    });

    it("Should finalize when the next forced transaction deadline is after the finalized range", async () => {
      const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 0n });
      // Stored as forced transaction 1, the one right after finalForcedTransactionNumber (0).
      await linethRollup.setForcedTransactionBlockNumber(finalizationData.endBlockNumber + 1n);

      await expect(finalize(finalizationData)).to.not.be.reverted;
      await expectFinalizedState(linethRollup, finalizationData.finalTimestamp, 0n, 0n);
    });

    it("Should revert with ParentDataTailTakeBytesNotContinuous if parentDataTailTakeBytes differs from the stored tail bytes", async () => {
      const finalizationData = await buildFinalizationData({
        l1RollingHashMessageNumber: 0n,
        parentDataTailTakeBytes: 1n,
      });

      await expectRevertWithCustomError(
        linethRollup,
        finalize(finalizationData),
        "ParentDataTailTakeBytesNotContinuous",
        [0n, 1n],
      );
    });

    describe("Program keys used in the finalization", () => {
      const allowedProgramKey = generateRandomBytes(32);

      beforeEach(async () => {
        await linethRollup.connect(securityCouncil).setProgramKeys([allowedProgramKey]);
      });

      it("Should finalize and bind the program keys in the public input when every key is allowed", async () => {
        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          programKeys: [allowedProgramKey],
        });

        await finalize(finalizationData, CAPTURING_VERIFIER_HASH);

        expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
          computeExpectedPublicInput(finalizationData, HASH_ZERO, HASH_ZERO, HASH_ZERO),
        );
      });

      it("Should revert with ProgramKeyNotFound if a program key used is not allowed", async () => {
        const unknownProgramKey = generateRandomBytes(32);
        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          programKeys: [allowedProgramKey, unknownProgramKey],
        });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "ProgramKeyNotFound", [
          unknownProgramKey,
        ]);
      });

      it("Should pass the aggregation program key reduced modulo the scalar field as the second public input", async () => {
        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          aggregationProgramKey: allowedProgramKey,
        });

        await finalize(finalizationData, CAPTURING_VERIFIER_HASH);

        expect(await getCapturedPublicInput(capturingVerifier, allowedProgramKey)).to.equal(
          computeExpectedPublicInput(finalizationData, HASH_ZERO, HASH_ZERO, HASH_ZERO),
        );
      });

      it("Should revert with ProgramKeyNotFound if the aggregation program key is not allowed", async () => {
        const unknownProgramKey = generateRandomBytes(32);
        const finalizationData = await buildFinalizationData({
          l1RollingHashMessageNumber: 0n,
          aggregationProgramKey: unknownProgramKey,
        });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "ProgramKeyNotFound", [
          unknownProgramKey,
        ]);
      });

      it("Should revert with ProgramKeyNotFound once the aggregation program key is unset", async () => {
        await linethRollup.connect(securityCouncil).unsetProgramKeys([TEST_AGGREGATION_PROGRAM_KEY]);
        const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 0n });

        await expectRevertWithCustomError(linethRollup, finalize(finalizationData), "ProgramKeyNotFound", [
          TEST_AGGREGATION_PROGRAM_KEY,
        ]);
      });
    });

    // TODO: re-enable once the prover generates a two-public-input verifier and matching proof fixtures.
    describe.skip("Proof verification with the real PLONK verifier", () => {
      it("Should revert with InvalidProof when the proof does not verify against the public input", async () => {
        const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 0n });

        await expectRevertWithCustomError(
          linethRollup,
          finalize(finalizationData, TEST_PUBLIC_VERIFIER_HASH),
          "InvalidProof",
        );
      });

      it("Should revert with the verifier reason under InvalidProofOrProofVerificationRanOutOfGas when the verifier reverts with data", async () => {
        const finalizationData = await buildFinalizationData({ l1RollingHashMessageNumber: 0n });

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks("0x01", TEST_PUBLIC_VERIFIER_HASH, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofOrProofVerificationRanOutOfGas", [
          "wrong proof size",
        ]);
      });
    });
  });

  describe("Blob-based finalization tests", () => {
    let revertingVerifier: string;

    beforeEach(async () => {
      ({ linethRollup, addressFilter } = await loadFixture(deployLinethRollupFixture));
      await linethRollup.setLastFinalizedBlock(0);
    });

    it("Should submit 2 blobs, then submit another 2 blobs and finalize", async () => {
      // Address filter is already set during initialize; only the forced transaction fee needs explicit setup
      await linethRollup.connect(securityCouncil).setForcedTransactionFee(FORCED_TRANSACTION_FEE);

      // validating address filtering checking by marking the security council as filtered
      await addressFilter.connect(securityCouncil).setFilteredStatus([securityCouncil.getAddress()], true);

      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4);
      // Finalize 4 blobs
      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobAggregatedProof1To155,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: false,
        },
      });
    });

    it("Should revert if the address filter is set and the address is not marked as filtered", async () => {
      const filteredAddress = await securityCouncil.getAddress();

      // Address filter is already set during initialize; only the forced transaction fee needs explicit setup
      await linethRollup.connect(securityCouncil).setForcedTransactionFee(FORCED_TRANSACTION_FEE);

      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4);
      // Finalize 4 blobs
      await expectFailedCustomErrorFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobAggregatedProof1To155,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: false,
        },
        overrides: {
          filteredAddresses: [filteredAddress],
        },
        expectedError: {
          name: "AddressIsNotFiltered",
          args: [filteredAddress],
        },
      });
    });

    it("Should fail to finalize with not enough gas for the rollup (pre-verifier)", async () => {
      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4);

      const proofData = blobAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          blobParentShnarfIndex: 4,
          isMultiple: false,
        }),
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      const finalizeCompressedCall = linethRollup
        .connect(operator)
        .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData, {
          gasLimit: 80_000,
        });

      // there is no reason
      await expect(finalizeCompressedCall).to.be.reverted;
    });

    it("Should fail to finalize with not enough gas to verify", async () => {
      revertingVerifier = await deployRevertingVerifier(1n); // GAS_GUZZLE
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, TEST_PUBLIC_VERIFIER_HASH);

      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4);

      const proofData = blobAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          blobParentShnarfIndex: 4,
          isMultiple: false,
        }),
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      const finalizeCompressedCall = linethRollup
        .connect(operator)
        .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData, {
          gasLimit: 400000,
        });

      await expectRevertWithCustomError(
        linethRollup,
        finalizeCompressedCall,
        "InvalidProofOrProofVerificationRanOutOfGas",
        ["Unknown"],
      );
    });

    const testCases = [
      { revertScenario: 0n, title: "Should fail to finalize via EMPTY_REVERT scenario with 'Unknown'" },
      { revertScenario: 1n, title: "Should fail to finalize via GAS_GUZZLE scenario with 'Unknown'" },
    ];

    testCases.forEach(({ revertScenario, title }) => {
      it(title, async () => {
        revertingVerifier = await deployRevertingVerifier(revertScenario);
        await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, TEST_PUBLIC_VERIFIER_HASH);

        // Submit 2 blobs
        await sendBlobTransaction(linethRollup, 0, 2);
        // Submit another 2 blobs
        await sendBlobTransaction(linethRollup, 2, 4);

        const proofData = blobAggregatedProof1To155 as AggregatedProofData;
        const finalizationData = await generateFinalizationData({
          ...proofDataToFinalizationParams({
            proofData,
            shnarfDataGenerator: generateBlobParentDataRollingHash,
            blobParentShnarfIndex: 4,
            isMultiple: false,
          }),
          lastFinalizedL1RollingHashMessageNumber: 0n,
        });

        await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData, {
            gasLimit: 400000,
          });

        await expectRevertWithCustomError(
          linethRollup,
          finalizeCompressedCall,
          "InvalidProofOrProofVerificationRanOutOfGas",
          ["Unknown"],
        );
      });
    });

    it("Should fail to finalize if finalForcedTransactionNumber is non-zero but rolling hash is empty", async () => {
      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2, true);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4, true);

      const proofData = blobAggregatedProof1To155 as AggregatedProofData;
      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          blobParentShnarfIndex: 4,
          isMultiple: false,
        }),
        lastFinalizedL1RollingHashMessageNumber: 0n,
        finalForcedTransactionNumber: 1n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      await linethRollup.setLastFinalizedBlock(10_000_000);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData),
        "MissingRollingHashForForcedTransactionNumber",
        [1],
      );
    });

    it("Should fail to finalize if there are missing forced transactions", async () => {
      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2, true);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4, true);

      const proofData = blobAggregatedProof1To155 as AggregatedProofData;
      await linethRollup.setForcedTransactionBlockNumber(BigInt(proofData.finalBlockNumber));

      const expectedErrorTransactionNumber = 1; // first transaction

      const finalizationData = await generateFinalizationData({
        ...proofDataToFinalizationParams({
          proofData,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          blobParentShnarfIndex: 4,
          isMultiple: false,
        }),
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      await linethRollup.setLastFinalizedBlock(10_000_000);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData),
        "FinalizationDataMissingForcedTransaction",
        [expectedErrorTransactionNumber],
      );
    });

    it("Should successfully submit 2 blobs twice then finalize in two separate finalizations", async () => {
      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2, true);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4, true);

      await linethRollup.setForcedTransactionRollingHash(
        blobMultipleAggregatedProof1To81.finalFtxNumber,
        blobMultipleAggregatedProof1To81.finalFtxRollingHash,
      );
      await linethRollup.setForcedTransactionRollingHash(
        blobMultipleAggregatedProof82To153.finalFtxNumber,
        blobMultipleAggregatedProof82To153.finalFtxRollingHash,
      );

      for (const filteredAddress of blobMultipleAggregatedProof1To81.filteredAddresses) {
        await addressFilter.connect(securityCouncil).setFilteredStatus([filteredAddress], true);
      }

      const firstStream = getFinalizationStreamPosition(2, { isMultiple: true, isBlob: true });

      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobMultipleAggregatedProof1To81,
          blobParentShnarfIndex: 2,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: true,
        },
      });

      for (const filteredAddress of blobMultipleAggregatedProof82To153.filteredAddresses) {
        await addressFilter.connect(securityCouncil).setFilteredStatus([filteredAddress], true);
      }

      // Finalize second 2 blobs
      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobMultipleAggregatedProof82To153,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: true,
          base: { dataRollingHash: firstStream!.endDataRollingHash, offset: 0n },
        },
      });
    });

    it("Should successfully submit 2 blobs twice then finalize in two separate finalizations from an explicitly seeded packed finalized state", async () => {
      // Seed the packed finalized state (timestamp, message number, forced tx number) explicitly.
      await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0, 0);

      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2, true);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4, true);

      await linethRollup.setForcedTransactionRollingHash(
        blobMultipleAggregatedProof1To81.finalFtxNumber,
        blobMultipleAggregatedProof1To81.finalFtxRollingHash,
      );

      for (const filteredAddress of blobMultipleAggregatedProof1To81.filteredAddresses) {
        await addressFilter.connect(securityCouncil).setFilteredStatus([filteredAddress], true);
      }

      const firstStream = getFinalizationStreamPosition(2, { isMultiple: true, isBlob: true });

      // Finalize first 2 blobs
      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobMultipleAggregatedProof1To81,
          blobParentShnarfIndex: 2,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: true,
        },
        overrides: {
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
          lastFinalizedL1RollingHashMessageNumber: 0n,
          lastFinalizedForcedTransactionNumber: 0n,
        },
      });

      await linethRollup.setForcedTransactionRollingHash(
        blobMultipleAggregatedProof82To153.finalFtxNumber,
        blobMultipleAggregatedProof82To153.finalFtxRollingHash,
      );

      for (const filteredAddress of blobMultipleAggregatedProof82To153.filteredAddresses) {
        await addressFilter.connect(securityCouncil).setFilteredStatus([filteredAddress], true);
      }

      // Finalize second 2 blobs
      await expectSuccessfulFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobMultipleAggregatedProof82To153,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: true,
          base: { dataRollingHash: firstStream!.endDataRollingHash, offset: 0n },
        },
      });
    });

    it("Should fail to prove if last finalized is higher than proving range", async () => {
      // Submit 2 blobs
      await sendBlobTransaction(linethRollup, 0, 2, false);
      // Submit another 2 blobs
      await sendBlobTransaction(linethRollup, 2, 4, false);

      await linethRollup.setLastFinalizedBlock(10_000_000);

      await expectFailedCustomErrorFinalize({
        context: {
          linethRollup,
          operator,
        },
        proofConfig: {
          proofData: blobAggregatedProof1To155,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: false,
        },
        overrides: {
          // Non-zero parent against an unset block hash -> block-hash continuity soft-check fails.
          parentBlockHash: generateRandomBytes(32),
        },
        expectedError: {
          name: "StartingBlockHashDoesNotMatch",
        },
      });
    });
  });
});
