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
  deployLinethRollupFixture,
  sendBlobTransaction,
  deployRevertingVerifier,
} from "./../helpers";
import calldataAggregatedProof1To155 from "../../_testData/compressedData/aggregatedProof-1-155.json";
import aggregatedProof1To81 from "../../_testData/compressedData/multipleProofs/aggregatedProof-1-81.json";
import aggregatedProof82To153 from "../../_testData/compressedData/multipleProofs/aggregatedProof-82-153.json";
import blobAggregatedProof1To155 from "../../_testData/compressedDataEip4844/aggregatedProof-1-155.json";
import blobMultipleAggregatedProof1To81 from "../../_testData/compressedDataEip4844/multipleProofs/aggregatedProof-1-81.json";
import blobMultipleAggregatedProof82To153 from "../../_testData/compressedDataEip4844/multipleProofs/aggregatedProof-82-139.json";
ensureKzgSetup();
import {
  GENERAL_PAUSE_TYPE,
  HASH_ZERO,
  OPERATOR_ROLE,
  TEST_PUBLIC_VERIFIER_INDEX,
  EMPTY_CALLDATA,
  FINALIZATION_PAUSE_TYPE,
  DEFAULT_LAST_FINALIZED_TIMESTAMP,
  HARDHAT_CHAIN_ID,
  MAX_GAS_LIMIT,
  FORCED_TRANSACTION_FEE,
} from "../../common/constants";
import {
  calculateRollingHash,
  generateFinalizationData,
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
} from "../../common/helpers";
import { AggregatedProofData } from "../../common/types";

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
      it("Should revert if l1 message number == 0 and l1 rolling hash is not empty", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 0n,
          l1RollingHash: generateRandomBytes(32),
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "MissingMessageNumberForRollingHash", [
          finalizationData.l1RollingHash,
        ]);
      });

      it("Should revert if l1 message number != 0 and l1 rolling hash is empty", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 1n,
          l1RollingHash: HASH_ZERO,
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "MissingRollingHashForMessageNumber", [
          finalizationData.l1RollingHashMessageNumber,
        ]);
      });

      it("Should revert if l1RollingHash does not exist on L1", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 1n,
          l1RollingHash: generateRandomBytes(32),
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "L1RollingHashDoesNotExistOnL1", [
          finalizationData.l1RollingHashMessageNumber,
          finalizationData.l1RollingHash,
        ]);
      });

      it("Should revert if l1 message number is lower than the last finalized message number", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 10n,
          l1RollingHash: calculateRollingHash(HASH_ZERO, messageHash),
          lastFinalizedL1RollingHashMessageNumber: 11n,
        });

        const lastFinalizedBlockNumber = await linethRollup.currentL2BlockNumber();
        const parentBlockHash = await linethRollup.blockHashes(lastFinalizedBlockNumber);
        finalizationData.parentBlockHash = parentBlockHash;

        const proof = calldataAggregatedProof1To155.aggregatedProof;

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCall, "L1RollingHashMessageNumberDecreasing", [
          finalizationData.l1RollingHashMessageNumber,
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
        ]);
      });

      it("Should revert if the final forced transaction number is lower than the last finalized one", async () => {
        const finalizationData = await generateFinalizationData({
          l1RollingHashMessageNumber: 0n,
          l1RollingHash: HASH_ZERO,
          lastFinalizedForcedTransactionNumber: 2n,
          finalForcedTransactionNumber: 0n,
        });

        const finalizeCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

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
          l1RollingHash: calculateRollingHash(HASH_ZERO, messageHash),
          l1RollingHashMessageNumber: 10n,
          lastFinalizedTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
        });

        await linethRollup.setRollingHash(
          calldataAggregatedProof1To155.l1RollingHashMessageNumber,
          calldataAggregatedProof1To155.l1RollingHash,
        );

        const expectedHashValue = calculateLastFinalizedState(
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          finalizationData.lastFinalizedL1RollingHash,
          BigInt(calldataAggregatedProof1To155.parentAggregationFtxNumber),
          calldataAggregatedProof1To155.parentAggregationFtxRollingHash,
          finalizationData.lastFinalizedTimestamp,
        );

        finalizationData.lastFinalizedTimestamp = finalizationData.finalTimestamp + 1n;

        const actualHashValue = calculateLastFinalizedState(
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          finalizationData.lastFinalizedL1RollingHash,
          BigInt(calldataAggregatedProof1To155.parentAggregationFtxNumber),
          calldataAggregatedProof1To155.parentAggregationFtxRollingHash,
          finalizationData.lastFinalizedTimestamp,
        );

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

        await expectRevertWithCustomError(linethRollup, finalizeCompressedCall, "FinalizationStateIncorrect", [
          expectedHashValue,
          actualHashValue,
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
          l1RollingHash: calculateRollingHash(HASH_ZERO, messageHash),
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
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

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
          l1RollingHash: calculateRollingHash(HASH_ZERO, messageHash),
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
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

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
          l1RollingHash: calculateRollingHash(HASH_ZERO, messageHash),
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
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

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
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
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
          .finalizeBlocks(EMPTY_CALLDATA, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
        await expectRevertWhenPaused(linethRollup, finalizeCall, pauseType);
      });
    });

    it("Should revert if the proof is empty", async () => {
      const finalizationData = await generateFinalizationData();

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(EMPTY_CALLDATA, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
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
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData, {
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

    it("Should revert when proofType is invalid", async () => {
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
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, 99, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofType");
    });

    it("Should revert when using a proofType index that was removed", async () => {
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

      // removing the verifier index
      await linethRollup.connect(securityCouncil).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_INDEX);

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofType");
    });

    it("Should fail when proof does not match", async () => {
      // Until prover integration, use a reverting verifier to assert proof-failure handling.
      const revertingVerifier = await deployRevertingVerifier(0n);
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, 0);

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
        .finalizeBlocks(aggregatedProof1To81.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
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
        .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);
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
      const TRUE_VERIFIER_INDEX = 1;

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
          .setVerifierAddress(await trueVerifier.getAddress(), TRUE_VERIFIER_INDEX);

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

        await linethRollup.setRollingHash(finalizationData.l1RollingHashMessageNumber, finalizationData.l1RollingHash);

        await linethRollup.setLastFinalizedState(
          finalizationData.lastFinalizedL1RollingHashMessageNumber,
          finalizationData.lastFinalizedL1RollingHash,
          finalizationData.lastFinalizedForcedTransactionNumber,
          finalizationData.lastFinalizedForcedTransactionRollingHash,
          finalizationData.lastFinalizedTimestamp,
        );

        return finalizationData;
      }

      function finalize(finalizationData: Awaited<ReturnType<typeof setUpTailBytesFixture>>) {
        return linethRollup
          .connect(operator)
          .finalizeBlocks(calldataAggregatedProof1To155.aggregatedProof, TRUE_VERIFIER_INDEX, finalizationData);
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
        TEST_PUBLIC_VERIFIER_INDEX,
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
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, 0);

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
        lastFinalizedL1RollingHash: HASH_ZERO,
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(
        aggregatedProof1To81.l1RollingHashMessageNumber,
        aggregatedProof1To81.l1RollingHash,
      );

      const finalizeCall = linethRollup
        .connect(operator)
        .finalizeBlocks(aggregatedProof1To81.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData);

      await expectRevertWithCustomError(linethRollup, finalizeCall, "InvalidProofOrProofVerificationRanOutOfGas", [
        "Unknown",
      ]);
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
        lastFinalizedL1RollingHash: HASH_ZERO,
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      const finalizeCompressedCall = linethRollup
        .connect(operator)
        .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData, {
          gasLimit: 80_000,
        });

      // there is no reason
      await expect(finalizeCompressedCall).to.be.reverted;
    });

    it("Should fail to finalize with not enough gas to verify", async () => {
      revertingVerifier = await deployRevertingVerifier(1n); // GAS_GUZZLE
      await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, 0);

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
        lastFinalizedL1RollingHash: HASH_ZERO,
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      const finalizeCompressedCall = linethRollup
        .connect(operator)
        .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData, {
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
        await linethRollup.connect(securityCouncil).setVerifierAddress(revertingVerifier, 0);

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
          lastFinalizedL1RollingHash: HASH_ZERO,
          lastFinalizedL1RollingHashMessageNumber: 0n,
        });

        await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

        const finalizeCompressedCall = linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData, {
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
        lastFinalizedL1RollingHash: HASH_ZERO,
        lastFinalizedL1RollingHashMessageNumber: 0n,
        finalForcedTransactionNumber: 1n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      await linethRollup.setLastFinalizedBlock(10_000_000);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData),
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
        lastFinalizedL1RollingHash: HASH_ZERO,
        lastFinalizedL1RollingHashMessageNumber: 0n,
      });

      await linethRollup.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);

      await linethRollup.setLastFinalizedBlock(10_000_000);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup
          .connect(operator)
          .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_INDEX, finalizationData),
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

    it("Should successfully submit 2 blobs twice then finalize in two separate finalizations using 3 and then 6 finalizationState fields", async () => {
      // Seed full finalized-state hash (message + forced-tx fields) matching current FinalizedStateHashing.
      await linethRollup.setLastFinalizedState(0, HASH_ZERO, 0, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP);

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
          lastFinalizedL1RollingHash: HASH_ZERO,
          lastFinalizedL1RollingHashMessageNumber: 0n,
          lastFinalizedForcedTransactionNumber: 0n,
          lastFinalizedForcedTransactionRollingHash: HASH_ZERO,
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
