import { loadFixture } from "@nomicfoundation/hardhat-network-helpers";
import { DeployProxyOptions } from "@openzeppelin/hardhat-upgrades/src/utils";
import { PRECOMPILES_ADDRESSES } from "contracts/common/constants";
import {
  LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES,
  LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
  VALIDIUM_PAUSE_TYPES_ROLES,
  VALIDIUM_UNPAUSE_TYPES_ROLES,
} from "contracts/common/constants/pauseTypes";
import { deployContractFromArtifacts } from "contracts/common/helpers/deployments";
import {
  AddressFilter,
  CallForwardingProxy,
  ForcedTransactionGateway,
  LinethRollupV9Stub,
  TestLinethRollup,
  TestValidium,
  ValidiumV3Stub,
} from "contracts/typechain-types";
import { toBeHex } from "ethers";
import { artifacts, ethers } from "hardhat";

import { getAccountsFixture, getRoleAddressesFixture, getValidiumRoleAddressesFixture } from "./before";
import {
  abi as MimcAbi,
  bytecode as MimcBytecode,
} from "../../../../local-deployments-artifacts/static-artifacts/Mimc.json";
import {
  abi as PlonkVerifierForDataAggregationAbi,
  bytecode as PlonkVerifierForDataAggregationBytecode,
} from "../../../../local-deployments-artifacts/static-artifacts/PlonkVerifierForDataAggregation.json";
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
  THREE_DAYS_IN_SECONDS,
  VALIDIUM_INITIALIZE_SIGNATURE,
} from "../../common/constants";
import { deployUpgradableFromFactory } from "../../common/deployment";
import { LinethRollupInitializationData, PauseTypeRole } from "../../common/types";

type UnsafeAllow = NonNullable<DeployProxyOptions["unsafeAllow"]>[number];

export async function deployRevertingVerifier(scenario: bigint): Promise<string> {
  const revertingVerifierFactory = await ethers.getContractFactory("RevertingVerifier");
  const verifier = await revertingVerifierFactory.deploy(scenario);
  await verifier.waitForDeployment();
  return await verifier.getAddress();
}

/**
 * Runtime bytecode of a minimal verifier mock that records the (single) public input it was asked to verify.
 *
 * - `getChainConfiguration()` (calldata is just the 4 byte selector) returns 32 zero bytes.
 * - `Verify(bytes,uint256[])` stores `public_inputs[0]` in storage slot 0 and returns `true`.
 */
const PUBLIC_INPUT_CAPTURING_VERIFIER_RUNTIME_CODE = [
  "6004", // PUSH1 4
  "36", // CALLDATASIZE
  "11", // GT                    (calldatasize > 4)
  "600e", // PUSH1 0x0e
  "57", // JUMPI                 -> Verify path
  "6020", // PUSH1 0x20
  "6000", // PUSH1 0
  "f3", // RETURN                (getChainConfiguration: 32 zero bytes)
  "fefe", // padding
  "5b", // JUMPDEST (0x0e)
  "6024", // PUSH1 0x24
  "35", // CALLDATALOAD          (offset of the public inputs array)
  "6024", // PUSH1 0x24
  "01", // ADD                   (4 + offset + 0x20: first array element)
  "35", // CALLDATALOAD
  "6000", // PUSH1 0
  "55", // SSTORE                (slot 0 = public_inputs[0])
  "6001", // PUSH1 1
  "6000", // PUSH1 0
  "52", // MSTORE
  "6020", // PUSH1 0x20
  "6000", // PUSH1 0
  "f3", // RETURN                (true)
].reduce((code, op) => code + op, "0x");

/**
 * Deploys (via `hardhat_setCode`) a verifier mock that always accepts the proof and records the public input
 * the rollup computed. Used instead of the real PLONK verifier because the pre-generated proof fixtures were
 * produced for an older public input layout and can no longer be verified; the recorded public input is asserted
 * against `computeExpectedPublicInput` instead.
 */
export async function deployPublicInputCapturingVerifier(): Promise<string> {
  const address = ethers.Wallet.createRandom().address;
  await ethers.provider.send("hardhat_setCode", [address, PUBLIC_INPUT_CAPTURING_VERIFIER_RUNTIME_CODE]);
  return address;
}

/** Reads the public input recorded by the capturing verifier during the last `Verify` call. */
export async function getCapturedPublicInput(verifier: string): Promise<bigint> {
  return BigInt(await ethers.provider.getStorage(verifier, 0));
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

export async function deployValidiumV3StubFixture() {
  // The stub inherits `initialize` from Validium rather than declaring its own.
  return deployValidiumContract<ValidiumV3Stub>("ValidiumV3Stub", ["missing-initializer"]);
}

async function deployValidiumContract<T>(contractName: string, extraUnsafeAllow: UnsafeAllow[] = []) {
  const { securityCouncil, nonAuthorizedAccount } = await loadFixture(getAccountsFixture);
  const roleAddresses = await loadFixture(getValidiumRoleAddressesFixture);

  const { addressFilter } = await deployAddressFilter(securityCouncil.address, [nonAuthorizedAccount.address]);

  const verifier = await deployTestPlonkVerifierForDataAggregation();
  const { parentStateRootHash } = firstCompressedDataContent;

  const initializationData = {
    initialBlockHash: parentStateRootHash,
    initialL2BlockNumber: 0,
    genesisTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
    defaultVerifier: verifier,
    rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
    rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
    roleAddresses,
    pauseTypeRoles: VALIDIUM_PAUSE_TYPES_ROLES,
    unpauseTypeRoles: VALIDIUM_UNPAUSE_TYPES_ROLES,
    programKeys: [] as string[],
    defaultAdmin: securityCouncil.address,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter: await addressFilter.getAddress(),
  };

  const validium = (await deployUpgradableFromFactory(contractName, [initializationData], {
    initializer: VALIDIUM_INITIALIZE_SIGNATURE,
    unsafeAllow: ["constructor", "incorrect-initializer-order", ...extraUnsafeAllow],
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

export async function deployLinethRollupV9StubFixture() {
  // The stub inherits `initialize` from LinethRollup rather than declaring its own.
  return deployLinethRollupContract<LinethRollupV9Stub>("LinethRollupV9Stub", ["missing-initializer"]);
}

async function deployLinethRollupContract<T>(contractName: string, extraUnsafeAllow: UnsafeAllow[] = []) {
  const { securityCouncil, nonAuthorizedAccount } = await loadFixture(getAccountsFixture);
  const roleAddresses = await loadFixture(getRoleAddressesFixture);

  const { addressFilter } = await deployAddressFilter(securityCouncil.address, [nonAuthorizedAccount.address]);

  const verifier = await deployTestPlonkVerifierForDataAggregation();
  const { parentStateRootHash } = firstCompressedDataContent;

  const yieldManager = await deployMockYieldManager();

  const initializationData: LinethRollupInitializationData = {
    initialBlockHash: parentStateRootHash,
    initialL2BlockNumber: 0n,
    genesisTimestamp: DEFAULT_LAST_FINALIZED_TIMESTAMP,
    defaultVerifier: verifier,
    rateLimitPeriodInSeconds: BigInt(ONE_DAY_IN_SECONDS),
    rateLimitAmountInWei: BigInt(INITIAL_WITHDRAW_LIMIT),
    roleAddresses,
    pauseTypeRoles: LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    unpauseTypeRoles: LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
    programKeys: [],
    defaultAdmin: securityCouncil.address,
    dataRollingHashProvider: ADDRESS_ZERO,
    addressFilter: await addressFilter.getAddress(),
  };

  const linethRollup = (await deployUpgradableFromFactory(
    contractName,
    [initializationData, FALLBACK_OPERATOR_ADDRESS, yieldManager],
    {
      initializer: LINETH_ROLLUP_INITIALIZE_SIGNATURE,
      unsafeAllow: ["constructor", "incorrect-initializer-order", ...extraUnsafeAllow],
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

// Deploys from the frozen, Mimc-linked static artifacts (rather than compiling live source) because
// the fixed proof fixtures used in these tests were generated against a chain configuration hash
// computed with Mimc.hash, not the current keccak256-based implementation.
async function deployTestPlonkVerifierForDataAggregation(): Promise<string> {
  const [deployer] = await ethers.getSigners();

  const mimc = await deployContractFromArtifacts("Mimc", MimcAbi, MimcBytecode, deployer);
  const mimcAddress = await mimc.getAddress();

  const verifier = await deployContractFromArtifacts(
    "PlonkVerifierForDataAggregation",
    PlonkVerifierForDataAggregationAbi,
    PlonkVerifierForDataAggregationBytecode,
    deployer,
    { libraries: { "src/libraries/Mimc.sol:Mimc": mimcAddress } },
    [
      {
        value: toBeHex(59144, 32),
        name: "chainId",
      },
      {
        value: toBeHex(7n, 32),
        name: "baseFee",
      },
      {
        value: toBeHex("0x8f81e2e3f8b46467523463835f965ffe476e1c9e", 32),
        name: "coinbase",
      },
      {
        value: toBeHex("0x508Ca82Df566dCD1B0DE8296e70a96332cD644ec", 32),
        name: "l2MessageServiceAddress",
      },
      {
        value: toBeHex(0n, 32),
        name: "isAllowedCircuitID",
      },
    ],
  );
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
