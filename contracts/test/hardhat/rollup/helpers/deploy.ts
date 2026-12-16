import { loadFixture } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import { PRECOMPILES_ADDRESSES } from "contracts/common/constants";
import {
  LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES,
  LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
  VALIDIUM_PAUSE_TYPES_ROLES,
  VALIDIUM_UNPAUSE_TYPES_ROLES,
} from "contracts/common/constants/pauseTypes";
import {
  AddressFilter,
  CallForwardingProxy,
  ForcedTransactionGateway,
  TestLinethRollup,
  TestValidium,
} from "contracts/typechain-types";
import { toBeHex } from "ethers";
import { artifacts, ethers } from "hardhat";

import { getAccountsFixture, getRoleAddressesFixture, getValidiumRoleAddressesFixture } from "./before";
import firstCompressedDataContent from "../../_testData/compressedData/blocks-1-46.json";
import {
  ADDRESS_ZERO,
  BLOCK_NUMBER_DEADLINE_BUFFER,
  DEFAULT_LAST_FINALIZED_TIMESTAMP,
  FALLBACK_OPERATOR_ADDRESS,
  INITIAL_WITHDRAW_LIMIT,
  L2_BLOCK_DURATION_SECONDS,
  LINEA_MAINNET_CHAIN_ID,
  LINETH_ROLLUP_INITIALIZE_SIGNATURE,
  MAX_FORCED_TRANSACTION_GAS_LIMIT,
  MAX_INPUT_LENGTH_LIMIT,
  MIN_FORCED_TRANSACTION_GAS_LIMIT,
  ONE_DAY_IN_SECONDS,
  SNARK_SCALAR_FIELD,
  TEST_AGGREGATION_PROGRAM_KEY,
  TEST_PUBLIC_VERIFIER_HASH,
  THREE_DAYS_IN_SECONDS,
  VALIDIUM_INITIALIZE_SIGNATURE,
} from "../../common/constants";
import { deployUpgradableFromFactory } from "../../common/deployment";
import { LinethRollupInitializationData, PauseTypeRole } from "../../common/types";

export async function deployRevertingVerifier(
  scenario: bigint,
  verifierHash: string = TEST_PUBLIC_VERIFIER_HASH,
): Promise<string> {
  const revertingVerifierFactory = await ethers.getContractFactory("RevertingVerifier");
  const verifier = await revertingVerifierFactory.deploy(scenario, verifierHash);
  await verifier.waitForDeployment();
  return await verifier.getAddress();
}

/**
 * Deploys a verifier mock that always accepts the proof and records the public inputs the rollup computed. Used
 * instead of the real PLONK verifier because the pre-generated proof fixtures were produced for an older public input
 * layout and can no longer be verified; the recorded public inputs are asserted against `computeExpectedPublicInput`.
 * @param verifierHash The hash the mock reports, e.g. the default verifier's hash to replace it.
 */
export async function deployPublicInputCapturingVerifier(
  verifierHash: string = TEST_PUBLIC_VERIFIER_HASH,
): Promise<string> {
  const verifier = await (await ethers.getContractFactory("PublicInputCapturingVerifier")).deploy(verifierHash);
  await verifier.waitForDeployment();
  return await verifier.getAddress();
}

/**
 * Reads the finalization public input recorded by the capturing verifier during the last `Verify` call, after
 * asserting the second public input is the fixtures' aggregation program key reduced modulo the scalar field.
 */
export async function getCapturedPublicInput(
  verifier: string,
  aggregationProgramKey: string = TEST_AGGREGATION_PROGRAM_KEY,
): Promise<bigint> {
  const capturingVerifier = await ethers.getContractAt("PublicInputCapturingVerifier", verifier);
  const publicInputs = await capturingVerifier.getLastPublicInputs();
  expect(publicInputs).to.have.length(2);
  expect(publicInputs[1]).to.equal(BigInt(aggregationProgramKey) % SNARK_SCALAR_FIELD);
  return publicInputs[0];
}

export async function deployCallForwardingProxy(target: string): Promise<CallForwardingProxy> {
  const callForwardingProxyFactory = await ethers.getContractFactory("CallForwardingProxy");
  const callForwardingProxy = await callForwardingProxyFactory.deploy(target);
  await callForwardingProxy.waitForDeployment();
  return callForwardingProxy;
}
export async function deployValidiumFixture() {
  return deployValidiumContract<TestValidium>("TestValidium");
}

async function deployValidiumContract<T>(contractName: string) {
  const { securityCouncil, nonAuthorizedAccount } = await loadFixture(getAccountsFixture);
  const roleAddresses = await loadFixture(getValidiumRoleAddressesFixture);

  const { addressFilter } = await deployAddressFilter(securityCouncil.address, [nonAuthorizedAccount.address]);

  const verifier = await deployPlonkVerifierForDataAggregationRiscV();
  const { parentStateRootHash } = firstCompressedDataContent;

  const initializationData = {
    initialBlockHash: parentStateRootHash,
    initialL2BlockNumber: 0,
    genesisTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
    defaultVerifier: verifier,
    defaultVerifierHash: TEST_PUBLIC_VERIFIER_HASH,
    rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
    rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
    roleAddresses,
    pauseTypeRoles: VALIDIUM_PAUSE_TYPES_ROLES,
    unpauseTypeRoles: VALIDIUM_UNPAUSE_TYPES_ROLES,
    programKeys: [TEST_AGGREGATION_PROGRAM_KEY],
    defaultAdmin: securityCouncil.address,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter: await addressFilter.getAddress(),
  };

  const validium = (await deployUpgradableFromFactory(contractName, [initializationData], {
    initializer: VALIDIUM_INITIALIZE_SIGNATURE,
    unsafeAllow: ["constructor", "incorrect-initializer-order"],
  })) as unknown as T;

  return { verifier, validium, addressFilter };
}

export async function deployMockYieldManager(): Promise<string> {
  const mockYieldManagerFactory = await ethers.getContractFactory("MockYieldManager");
  const mockYieldManager = await mockYieldManagerFactory.deploy();
  await mockYieldManager.waitForDeployment();
  return await mockYieldManager.getAddress();
}

export async function deployLinethRollupFixture() {
  return deployLinethRollupContract<TestLinethRollup>("TestLinethRollup");
}

async function deployLinethRollupContract<T>(contractName: string) {
  const { securityCouncil, nonAuthorizedAccount } = await loadFixture(getAccountsFixture);
  const roleAddresses = await loadFixture(getRoleAddressesFixture);

  const { addressFilter } = await deployAddressFilter(securityCouncil.address, [nonAuthorizedAccount.address]);

  const verifier = await deployPlonkVerifierForDataAggregationRiscV();
  const { parentStateRootHash } = firstCompressedDataContent;

  const yieldManager = await deployMockYieldManager();

  const initializationData: LinethRollupInitializationData = {
    initialBlockHash: parentStateRootHash,
    initialL2BlockNumber: 0n,
    genesisTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
    defaultVerifier: verifier,
    defaultVerifierHash: TEST_PUBLIC_VERIFIER_HASH,
    rateLimitPeriodInSeconds: BigInt(ONE_DAY_IN_SECONDS),
    rateLimitAmountInWei: BigInt(INITIAL_WITHDRAW_LIMIT),
    roleAddresses,
    pauseTypeRoles: LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    unpauseTypeRoles: LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    programKeys: [TEST_AGGREGATION_PROGRAM_KEY],
    defaultAdmin: securityCouncil.address,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter: await addressFilter.getAddress(),
  };

  const linethRollup = (await deployUpgradableFromFactory(
    contractName,
    [initializationData, FALLBACK_OPERATOR_ADDRESS, yieldManager],
    {
      initializer: LINETH_ROLLUP_INITIALIZE_SIGNATURE,
      unsafeAllow: ["constructor", "incorrect-initializer-order"],
    },
  )) as unknown as T;

  return { verifier, linethRollup, addressFilter, yieldManager, linethRollupInitializationData: initializationData };
}

export async function deployAddressFilter(securityCouncil: string, nonAuthorizedAccount: string[]) {
  const AddressFilterFactory = await ethers.getContractFactory("AddressFilter");

  const addressFilter = (await AddressFilterFactory.deploy(securityCouncil, [
    ...PRECOMPILES_ADDRESSES,
    ...nonAuthorizedAccount,
  ])) as unknown as AddressFilter;

  await addressFilter.waitForDeployment();

  return { addressFilter };
}

/** Deploys a ForcedTransactionGateway pointing at an already deployed rollup (no role is granted). */
export async function deployForcedTransactionGatewayForRollup(
  linethRollup: TestLinethRollup,
  addressFilter: AddressFilter,
  securityCouncilAddress: string,
): Promise<ForcedTransactionGateway> {
  const forcedTransactionGatewayFactory = await ethers.getContractFactory("ForcedTransactionGateway");

  const forcedTransactionGateway = (await forcedTransactionGatewayFactory.deploy(
    await linethRollup.getAddress(),
    LINEA_MAINNET_CHAIN_ID,
    THREE_DAYS_IN_SECONDS,
    MIN_FORCED_TRANSACTION_GAS_LIMIT,
    MAX_FORCED_TRANSACTION_GAS_LIMIT,
    MAX_INPUT_LENGTH_LIMIT,
    securityCouncilAddress,
    await addressFilter.getAddress(),
    L2_BLOCK_DURATION_SECONDS,
    BLOCK_NUMBER_DEADLINE_BUFFER,
  )) as unknown as ForcedTransactionGateway;

  await forcedTransactionGateway.waitForDeployment();
  return forcedTransactionGateway;
}

export async function deployForcedTransactionGatewayFixture() {
  const { securityCouncil } = await loadFixture(getAccountsFixture);
  const { linethRollup, addressFilter, verifier, yieldManager, linethRollupInitializationData } =
    await loadFixture(deployLinethRollupFixture);

  const forcedTransactionGateway = await deployForcedTransactionGatewayForRollup(
    linethRollup,
    addressFilter,
    securityCouncil.address,
  );

  return {
    linethRollup,
    forcedTransactionGateway,
    addressFilter,
    verifier,
    yieldManager,
    linethRollupInitializationData,
  };
}

export async function deployAddressFilterFixture() {
  const { securityCouncil, nonAuthorizedAccount } = await loadFixture(getAccountsFixture);
  const { addressFilter } = await deployAddressFilter(securityCouncil.address, [nonAuthorizedAccount.address]);
  return { addressFilter };
}

export async function deployTrueVerifier(): Promise<string> {
  const verifierFactory = await ethers.getContractFactory("IntegrationTestTrueVerifier");
  const verifier = await verifierFactory.deploy();
  await verifier.waitForDeployment();
  return await verifier.getAddress();
}

// The real verifier accepts one public input, so it can no longer verify any rollup finalization (two public
// inputs); it is the default verifier so revert paths still reach a real PLONK verifier. Chain configuration order
// follows the RISC-V guest program: chainId, coinbase, l2MessageService, baseFee.
async function deployPlonkVerifierForDataAggregationRiscV(): Promise<string> {
  const verifier = await (
    await ethers.getContractFactory("PlonkVerifierForDataAggregationRiscV")
  ).deploy([
    { value: toBeHex(59144, 32), name: "chainId" },
    { value: toBeHex("0x8f81e2e3f8b46467523463835f965ffe476e1c9e", 32), name: "coinbase" },
    { value: toBeHex("0x508Ca82Df566dCD1B0DE8296e70a96332cD644ec", 32), name: "l2MessageServiceAddress" },
    { value: toBeHex(7n, 32), name: "baseFee" },
  ]);
  await verifier.waitForDeployment();
  return await verifier.getAddress();
}

/**
 * Reads the storage slot of a state variable from the compiler storage layout (the OpenZeppelin upgrades plugin
 * forces `storageLayout` into the build output), so tests do not hard-code slot numbers.
 */
export async function getStateVariableSlot(fullyQualifiedName: string, label: string): Promise<bigint> {
  const buildInfo = await artifacts.getBuildInfo(fullyQualifiedName);
  const [sourceName, contractName] = fullyQualifiedName.split(":");
  const layout = (
    buildInfo?.output.contracts[sourceName]?.[contractName] as
      { storageLayout?: { storage: { label: string; slot: string }[] } } | undefined
  )?.storageLayout;
  const entry = layout?.storage.find((item) => item.label === label);
  if (!entry) {
    throw new Error(`Storage slot for ${label} not found in ${fullyQualifiedName}`);
  }
  return BigInt(entry.slot);
}
