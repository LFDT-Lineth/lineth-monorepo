import { expect } from "chai";
import { BaseContract, Transaction, keccak256, solidityPacked, toBeHex, ZeroHash } from "ethers";
import { ethers } from "hardhat";

import { getWalletForIndex } from "./";
import { deployPublicInputCapturingVerifier, getCapturedPublicInput } from "./deploy";
import { FailedFinalizeParams, SucceedFinalizeParams, SucceedFinalizeParamsCallForwardingProxy } from "./type";
import { TEST_PUBLIC_VERIFIER_HASH } from "../../common/constants";
import {
  expectEvent,
  expectEventDirectFromReceiptData,
  expectRevertWithCustomError,
  generateFinalizationData,
  packedFinalizedStateSlot,
  proofDataToFinalizationParams,
} from "../../common/helpers";
import { getAccountsFixture } from "../../common/helpers/before";
import { FinalizationData } from "../../common/types";

type RollingHashSeeder = {
  setRollingHash(messageNumber: bigint | number, rollingHash: string): Promise<unknown>;
  setForcedTransactionRollingHash(forcedTransactionNumber: bigint | number, rollingHash: string): Promise<unknown>;
};

/**
 * Seeds the on-chain mappings the contract now reads instead of taking hashes in calldata:
 * `rollingHashes[l1RollingHashMessageNumber]` and the forced transaction rolling hashes of the proof's
 * parent and final forced transaction numbers (a zero number has no mapping entry).
 */
async function seedRollingHashes(
  contract: RollingHashSeeder,
  proofData: {
    l1RollingHashMessageNumber: number;
    l1RollingHash: string;
    parentAggregationFtxNumber: number;
    parentAggregationFtxRollingHash: string;
    finalFtxNumber: number;
    finalFtxRollingHash: string;
  },
) {
  if (proofData.l1RollingHashMessageNumber !== 0) {
    await contract.setRollingHash(proofData.l1RollingHashMessageNumber, proofData.l1RollingHash);
  }
  if (proofData.parentAggregationFtxNumber !== 0) {
    await contract.setForcedTransactionRollingHash(
      proofData.parentAggregationFtxNumber,
      proofData.parentAggregationFtxRollingHash,
    );
  }
  if (proofData.finalFtxNumber !== 0) {
    await contract.setForcedTransactionRollingHash(proofData.finalFtxNumber, proofData.finalFtxRollingHash);
  }
}

type FinalizedStateReader = {
  currentFinalizedTimestamp(): Promise<bigint>;
  currentFinalizedL1RollingHashMessageNumber(): Promise<bigint>;
  currentFinalizedForcedTransactionNumber(): Promise<bigint>;
  getRawFinalizedStateSlot(): Promise<string>;
};

/** The three finalized state values expected after finalizing `finalizationData` (message number carries forward on 0). */
export function expectedFinalizedStateValues(finalizationData: FinalizationData): [bigint, bigint, bigint] {
  return [
    finalizationData.finalTimestamp,
    expectedStoredMessageNumber(finalizationData),
    finalizationData.finalForcedTransactionNumber,
  ];
}

/** Asserts the three public getters AND the raw shared storage word (pinning the bit layout). */
export async function expectFinalizedState(
  contract: FinalizedStateReader,
  timestamp: bigint | number,
  messageNumber: bigint | number,
  forcedTransactionNumber: bigint | number,
) {
  expect(await contract.currentFinalizedTimestamp()).to.equal(BigInt(timestamp));
  expect(await contract.currentFinalizedL1RollingHashMessageNumber()).to.equal(BigInt(messageNumber));
  expect(await contract.currentFinalizedForcedTransactionNumber()).to.equal(BigInt(forcedTransactionNumber));
  expect(await contract.getRawFinalizedStateSlot()).to.equal(
    packedFinalizedStateSlot(timestamp, messageNumber, forcedTransactionNumber),
  );
}

/** Asserts the finalized state equals what finalizing `finalizationData` must have stored. */
export async function expectFinalizedStateAfter(contract: FinalizedStateReader, finalizationData: FinalizationData) {
  await expectFinalizedState(contract, ...expectedFinalizedStateValues(finalizationData));
}

/**
 * Reads the three getters. On a legacy hash state these are raw fragments of the hash, so tests use them to
 * build the "fragment attack" inputs.
 */
export async function readFinalizedStateFragments(contract: FinalizedStateReader): Promise<[bigint, bigint, bigint]> {
  return [
    await contract.currentFinalizedTimestamp(),
    await contract.currentFinalizedL1RollingHashMessageNumber(),
    await contract.currentFinalizedForcedTransactionNumber(),
  ];
}

/** The message number stored/emitted on finalization (carries forward the last finalized one when the new one is 0). */
export function expectedStoredMessageNumber(finalizationData: FinalizationData): bigint {
  return finalizationData.l1RollingHashMessageNumber === 0n
    ? finalizationData.lastFinalizedL1RollingHashMessageNumber
    : finalizationData.l1RollingHashMessageNumber;
}

const MODULO_R = 21888242871839275222246405745257275088548364400416034343698204186575808495617n;

/**
 * Off-chain mirror of `LinethRollupBase._computePublicInput` (20 words, keccak mod R).
 * `chainConfiguration` is the verifier's `getChainConfiguration()` (zero for the capturing/true/reverting mocks).
 */
export function computeExpectedPublicInput(
  finalizationData: FinalizationData,
  l1RollingHash: string,
  lastFinalizedForcedTransactionRollingHash: string,
  finalForcedTransactionRollingHash: string,
  chainConfiguration: string = ZeroHash,
): bigint {
  const word = (value: bigint | number) => toBeHex(value, 32);
  const words = [
    finalizationData.parentBlockHash,
    finalizationData.finalBlockHash,
    word(finalizationData.finalTimestamp),
    word(finalizationData.endBlockNumber),
    l1RollingHash,
    word(finalizationData.l1RollingHashMessageNumber),
    lastFinalizedForcedTransactionRollingHash,
    finalForcedTransactionRollingHash,
    word(finalizationData.lastFinalizedForcedTransactionNumber),
    word(finalizationData.finalForcedTransactionNumber),
    word(finalizationData.l2MerkleTreesDepth),
    finalizationData.parentDataRollingHash,
    finalizationData.endDataRollingHash,
    word(finalizationData.parentDataTailTakeBytes),
    word(finalizationData.finalDataTailDiscardBytes),
    keccak256(solidityPacked(["bytes32[]"], [finalizationData.l2MerkleRoots])),
    chainConfiguration,
    keccak256(solidityPacked(["address[]"], [finalizationData.filteredAddresses])),
    keccak256(solidityPacked(["bytes32[]"], [finalizationData.programKeys])),
    keccak256(finalizationData.l2MessagingBlocksOffsets),
  ];
  return (
    BigInt(
      keccak256(
        solidityPacked(
          words.map(() => "bytes32"),
          words,
        ),
      ),
    ) % MODULO_R
  );
}

type VerifierSetter = {
  connect(runner: unknown): { setVerifierAddress(verifier: string, verifierHash: string): Promise<unknown> };
};

/**
 * The real PLONK verifier takes one public input, so it cannot accept any finalization. Swap in, under the default
 * verifier hash, a verifier mock that accepts any proof and records the public inputs, so the rollup-computed public
 * input can be asserted against `computeExpectedPublicInput`.
 */
export async function installCapturingVerifier(contract: VerifierSetter): Promise<string> {
  // Not `loadFixture(getAccountsFixture)`: that would revert the chain to the fixture snapshot mid-test.
  const { securityCouncil } = await getAccountsFixture();
  const verifier = await deployPublicInputCapturingVerifier();
  await contract.connect(securityCouncil).setVerifierAddress(verifier, TEST_PUBLIC_VERIFIER_HASH);
  return verifier;
}

/** Expected public input for a proof fixture finalized with `finalizationData` (hashes come from the fixture). */
export function computeExpectedPublicInputFromProofData(
  finalizationData: FinalizationData,
  proofData: {
    l1RollingHash: string;
    parentAggregationFtxRollingHash: string;
    finalFtxRollingHash: string;
  },
): bigint {
  return computeExpectedPublicInput(
    finalizationData,
    finalizationData.l1RollingHashMessageNumber === 0n ? ZeroHash : proofData.l1RollingHash,
    finalizationData.lastFinalizedForcedTransactionNumber === 0n ? ZeroHash : proofData.parentAggregationFtxRollingHash,
    finalizationData.finalForcedTransactionNumber === 0n ? ZeroHash : proofData.finalFtxRollingHash,
  );
}

export async function expectSuccessfulFinalize(params: SucceedFinalizeParams) {
  const { context, proofConfig, overrides = {} } = params;
  const { linethRollup, operator } = context;
  const { proofData } = proofConfig;

  const finalizationData = await generateFinalizationData({
    ...proofDataToFinalizationParams(proofConfig),
    ...overrides,
  });

  await seedRollingHashes(linethRollup, proofData);
  const capturingVerifier = await installCapturingVerifier(linethRollup);

  const finalizeCompressedCall = linethRollup
    .connect(operator)
    .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

  await expectEvent(linethRollup, finalizeCompressedCall, "FinalizedStateUpdated", [
    finalizationData.endBlockNumber,
    finalizationData.finalTimestamp,
    expectedStoredMessageNumber(finalizationData),
    finalizationData.finalForcedTransactionNumber,
  ]);

  await expectEvent(linethRollup, finalizeCompressedCall, "DataFinalizedV4", [
    BigInt(proofData.lastFinalizedBlockNumber) + 1n,
    finalizationData.endBlockNumber,
    finalizationData.endDataRollingHash,
    finalizationData.finalDataTailDiscardBytes,
    finalizationData.parentBlockHash,
    finalizationData.finalBlockHash,
  ]);

  const [expectedFinalBlockHash, lastFinalizedBlockNumber] = await Promise.all([
    linethRollup.blockHashes(finalizationData.endBlockNumber),
    linethRollup.currentL2BlockNumber(),
  ]);

  expect(expectedFinalBlockHash).to.equal(finalizationData.finalBlockHash);
  expect(lastFinalizedBlockNumber).to.equal(finalizationData.endBlockNumber);
  await expectFinalizedStateAfter(linethRollup, finalizationData);
  expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
    computeExpectedPublicInputFromProofData(finalizationData, proofData),
  );
}

export async function expectFailedCustomErrorFinalize(params: FailedFinalizeParams) {
  const { context, proofConfig, expectedError, overrides = {} } = params;
  const { linethRollup, operator } = context;
  const { proofData } = proofConfig;

  const finalizationData = await generateFinalizationData({
    ...proofDataToFinalizationParams(proofConfig),
    ...overrides,
  });

  await seedRollingHashes(linethRollup, proofData);

  const finalizeCompressedCall = linethRollup
    .connect(operator)
    .finalizeBlocks(proofData.aggregatedProof, TEST_PUBLIC_VERIFIER_HASH, finalizationData);

  await expectRevertWithCustomError(linethRollup, finalizeCompressedCall, expectedError.name, expectedError.args ?? []);
}

export async function expectSuccessfulFinalizeViaCallForwarder(params: SucceedFinalizeParamsCallForwardingProxy) {
  const { context, proofConfig, overrides = {} } = params;
  const { upgradedContract, callforwarderAddress } = context;
  const { proofData } = proofConfig;

  const finalizationData = await generateFinalizationData({
    ...proofDataToFinalizationParams(proofConfig),
    ...overrides,
  });

  await seedRollingHashes(upgradedContract, proofData);
  const capturingVerifier = await installCapturingVerifier(upgradedContract as unknown as VerifierSetter);

  const dataRollingHashExists = await upgradedContract.dataRollingHashExists(finalizationData.endDataRollingHash);
  expect(dataRollingHashExists).to.equal(1n);

  const txData = [
    proofData.aggregatedProof,
    TEST_PUBLIC_VERIFIER_HASH,
    [
      finalizationData.parentBlockHash,
      BigInt(finalizationData.endBlockNumber),
      finalizationData.lastFinalizedTimestamp,
      finalizationData.finalTimestamp,
      finalizationData.lastFinalizedL1RollingHashMessageNumber,
      finalizationData.l1RollingHashMessageNumber,
      finalizationData.l2MerkleTreesDepth,
      finalizationData.lastFinalizedForcedTransactionNumber,
      finalizationData.finalForcedTransactionNumber,
      finalizationData.finalBlockHash,
      finalizationData.parentDataRollingHash,
      finalizationData.endDataRollingHash,
      finalizationData.parentDataTailTakeBytes,
      finalizationData.finalDataTailDiscardBytes,
      finalizationData.aggregationProgramKey,
      finalizationData.l2MerkleRoots,
      finalizationData.filteredAddresses,
      finalizationData.programKeys,
      finalizationData.l2MessagingBlocksOffsets,
    ],
  ];

  // Encode via the contract interface so the selector always matches the current FinalizationDataV5
  // struct (the V4->V5 struct change altered the function selector).
  const encodedCall = upgradedContract.interface.encodeFunctionData("finalizeBlocks", [
    txData[0],
    txData[1],
    txData[2],
  ]);

  const { maxFeePerGas, maxPriorityFeePerGas } = await ethers.provider.getFeeData();
  const operatorHDSigner = getWalletForIndex(2);
  const nonce = await operatorHDSigner.getNonce();

  const transaction = Transaction.from({
    data: encodedCall,
    maxPriorityFeePerGas: maxPriorityFeePerGas!,
    maxFeePerGas: maxFeePerGas!,
    to: callforwarderAddress,
    chainId: (await ethers.provider.getNetwork()).chainId,
    type: 2,
    nonce,
    value: 0,
    gasLimit: 10_000_000,
  });

  const signedTx = await operatorHDSigner.signTransaction(transaction);

  const txResponse = await ethers.provider.broadcastTransaction(signedTx);
  const receipt = await ethers.provider.getTransactionReceipt(txResponse.hash);
  expect(receipt).is.not.null;

  const finalizedStateUpdatedLogIndex = 8;
  const dataFinalizedLogIndex = 9;

  expectEventDirectFromReceiptData(
    upgradedContract as BaseContract,
    receipt!,
    "FinalizedStateUpdated",
    [
      finalizationData.endBlockNumber,
      finalizationData.finalTimestamp,
      expectedStoredMessageNumber(finalizationData),
      finalizationData.finalForcedTransactionNumber,
    ],
    finalizedStateUpdatedLogIndex,
  );

  expectEventDirectFromReceiptData(
    upgradedContract as BaseContract,
    receipt!,
    "DataFinalizedV4",
    [
      BigInt(proofData.lastFinalizedBlockNumber) + 1n,
      finalizationData.endBlockNumber,
      finalizationData.endDataRollingHash,
      finalizationData.finalDataTailDiscardBytes,
      finalizationData.parentBlockHash,
      finalizationData.finalBlockHash,
    ],
    dataFinalizedLogIndex,
  );

  const [expectedFinalBlockHash, lastFinalizedBlockNumber] = await Promise.all([
    upgradedContract.blockHashes(finalizationData.endBlockNumber),
    upgradedContract.currentL2BlockNumber(),
  ]);

  expect(expectedFinalBlockHash).to.equal(finalizationData.finalBlockHash);
  expect(lastFinalizedBlockNumber).to.equal(finalizationData.endBlockNumber);
  await expectFinalizedStateAfter(upgradedContract, finalizationData);
  expect(await getCapturedPublicInput(capturingVerifier)).to.equal(
    computeExpectedPublicInputFromProofData(finalizationData, proofData),
  );
}
