import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { loadFixture, time as networkTime } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import { LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES, LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES } from "contracts/common/constants";
import { AddressFilter, CallForwardingProxy, LinethRollup__factory, TestLinethRollup } from "contracts/typechain-types";
import { ethers, upgrades } from "hardhat";

import { ensureKzgSetup } from "./helpers";
import {
  deployCallForwardingProxy,
  deployForcedTransactionGatewayFixture,
  deployLinethRollupFixture,
  deployPublicInputCapturingVerifier,
  deployTrueVerifier,
  expectFinalizedState,
  getStateVariableSlot,
  expectSuccessfulFinalizeViaCallForwarder,
  readFinalizedStateFragments,
  getAccountsFixture,
  getRoleAddressesFixture,
  sendBlobTransactionViaCallForwarder,
} from "./helpers";
import firstCompressedDataContent from "../_testData/compressedData/blocks-1-46.json";
import blobAggregatedProof1To155 from "../_testData/compressedDataEip4844/aggregatedProof-1-155.json";
import {
  ADDRESS_ZERO,
  FALLBACK_OPERATOR_ADDRESS,
  HASH_ZERO,
  MAX_UINT64,
  INITIAL_MIGRATION_BLOCK,
  INITIAL_WITHDRAW_LIMIT,
  ONE_DAY_IN_SECONDS,
  OPERATOR_ROLE,
  VERIFIER_SETTER_ROLE,
  VERIFIER_UNSETTER_ROLE,
  SET_PROGRAM_KEY_ROLE,
  UNSET_PROGRAM_KEY_ROLE,
  GENESIS_L2_TIMESTAMP,
  EMPTY_CALLDATA,
  DEFAULT_ADMIN_ROLE,
  DEFAULT_LAST_FINALIZED_TIMESTAMP,
  SIX_MONTHS_IN_SECONDS,
  LINETH_ROLLUP_INITIALIZE_SIGNATURE,
  SET_ADDRESS_FILTER_ROLE,
  INITIALIZED_ALREADY_MESSAGE,
  TEST_PUBLIC_VERIFIER_HASH,
} from "../common/constants";
import { deployUpgradableFromFactory, reinitializeUpgradeableProxy } from "../common/deployment";
import {
  calculateRollingHash,
  generateRandomBytes,
  expectEvent,
  buildAccessErrorMessage,
  expectRevertWithCustomError,
  expectRevertWithReason,
  generateBlobParentDataRollingHash,
  expectNoEvent,
  expectEventDirectFromReceiptData,
} from "../common/helpers";
import { LinethRollupInitializationData, PauseTypeRole } from "../common/types";

ensureKzgSetup();

describe("Lineth Rollup contract", () => {
  let linethRollup: TestLinethRollup;
  let verifier: string;
  let callForwardingProxy: CallForwardingProxy;
  let yieldManager: string;

  let admin: SignerWithAddress;
  let securityCouncil: SignerWithAddress;
  let operator: SignerWithAddress;
  let nonAuthorizedAccount: SignerWithAddress;
  let alternateDataRollingHashProviderAddress: SignerWithAddress;
  let roleAddresses: { addressWithRole: string; role: string }[];
  let addressFilterAddress: string;
  let addressFilter: AddressFilter;

  const { parentStateRootHash } = firstCompressedDataContent;

  before(async () => {
    ({ admin, securityCouncil, operator, nonAuthorizedAccount, alternateDataRollingHashProviderAddress } =
      await loadFixture(getAccountsFixture));
    roleAddresses = await loadFixture(getRoleAddressesFixture);
  });

  beforeEach(async () => {
    ({ addressFilter, verifier, linethRollup, yieldManager } = await loadFixture(
      deployForcedTransactionGatewayFixture,
    ));
    addressFilterAddress = await addressFilter.getAddress();
  });

  describe("Fallback/Receive tests", () => {
    const sendEthToContract = async (data: string) => {
      return admin.sendTransaction({ to: await linethRollup.getAddress(), value: INITIAL_WITHDRAW_LIMIT, data });
    };

    it("Should fail to send eth to the linethRollup contract through the fallback", async () => {
      await expect(sendEthToContract(EMPTY_CALLDATA)).to.be.reverted;
    });

    it("Should fail to send eth to the linethRollup contract through the receive function", async () => {
      await expect(sendEthToContract("0x1234")).to.be.reverted;
    });
  });

  describe("Initialisation", () => {
    // Helper to create default initialization data (type inferred to match contract expectations)
    const createDefaultInitData = () => ({
      initialBlockHash: parentStateRootHash,
      initialL2BlockNumber: INITIAL_MIGRATION_BLOCK,
      genesisTimestamp: GENESIS_L2_TIMESTAMP,
      defaultVerifier: verifier,
      defaultVerifierHash: TEST_PUBLIC_VERIFIER_HASH,
      rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
      rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
      roleAddresses: [...roleAddresses.slice(1)],
      pauseTypeRoles: LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES,
      unpauseTypeRoles: LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES,
      programKeys: [] as string[],
      defaultAdmin: securityCouncil.address,
      dataRollingHashProvider: ADDRESS_ZERO,
      addressFilter: addressFilterAddress,
    });

    type InitData = ReturnType<typeof createDefaultInitData>;

    // Helper to deploy with custom init data and args
    const deployLinethRollupWithConfig = (
      initData: InitData,
      fallbackOperator: string = FALLBACK_OPERATOR_ADDRESS,
      contractName: string = "TestLinethRollup",
    ) =>
      deployUpgradableFromFactory(contractName, [initData, fallbackOperator, yieldManager], {
        initializer: LINETH_ROLLUP_INITIALIZE_SIGNATURE,
        unsafeAllow: ["constructor", "incorrect-initializer-order"],
      });

    // Parameterized zero address validation tests
    const zeroAddressValidationCases: Array<{
      description: string;
      getInitData: () => InitData;
      fallbackOperator?: string;
      contractName?: string;
    }> = [
      {
        description: "verifier address is zero address",
        getInitData: () => ({ ...createDefaultInitData(), defaultVerifier: ADDRESS_ZERO, roleAddresses }),
        contractName: "src/rollup/LinethRollup.sol:LinethRollup",
      },
      {
        description: "the liveness recovery operator address is zero address",
        getInitData: createDefaultInitData,
        fallbackOperator: ADDRESS_ZERO,
      },
      {
        description: "the default admin address is zero address",
        getInitData: () => ({ ...createDefaultInitData(), defaultAdmin: ADDRESS_ZERO }),
      },
      {
        description: "an operator address is zero address",
        getInitData: () => ({
          ...createDefaultInitData(),
          roleAddresses: [{ addressWithRole: ADDRESS_ZERO, role: DEFAULT_ADMIN_ROLE }, ...roleAddresses.slice(1)],
        }),
      },
      {
        description: "the address filter address is zero address",
        getInitData: () => ({ ...createDefaultInitData(), addressFilter: ADDRESS_ZERO }),
      },
    ];

    zeroAddressValidationCases.forEach(({ description, getInitData, fallbackOperator, contractName }) => {
      it(`Should revert if ${description}`, async () => {
        const deployCall = deployLinethRollupWithConfig(getInitData(), fallbackOperator, contractName);
        await expectRevertWithCustomError(linethRollup, deployCall, "ZeroAddressNotAllowed");
      });
    });

    it("Should store verifier address in storage", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.verifiers(TEST_PUBLIC_VERIFIER_HASH)).to.be.equal(verifier);
      expect(await linethRollup.verifiers(0)).to.be.equal(ADDRESS_ZERO);
    });

    it("Should assign the OPERATOR_ROLE to operator addresses", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.hasRole(OPERATOR_ROLE, operator.address)).to.be.true;
    });

    it("Should assign the VERIFIER_SETTER_ROLE to securityCouncil addresses", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.hasRole(VERIFIER_SETTER_ROLE, securityCouncil.address)).to.be.true;
    });

    it("Should assign the VERIFIER_UNSETTER_ROLE to securityCouncil addresses", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.hasRole(VERIFIER_UNSETTER_ROLE, securityCouncil.address)).to.be.true;
    });

    it("Should assign SET_PROGRAM_KEY_ROLE and UNSET_PROGRAM_KEY_ROLE to securityCouncil", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.hasRole(SET_PROGRAM_KEY_ROLE, securityCouncil.address)).to.be.true;
      expect(await linethRollup.hasRole(UNSET_PROGRAM_KEY_ROLE, securityCouncil.address)).to.be.true;
    });

    it("Should store the starting block hash in storage for the first block number", async () => {
      // This test needs explicit BigInt types for event verification
      const initializationData: LinethRollupInitializationData = {
        initialBlockHash: parentStateRootHash,
        initialL2BlockNumber: BigInt(INITIAL_MIGRATION_BLOCK),
        genesisTimestamp: BigInt(GENESIS_L2_TIMESTAMP),
        defaultVerifier: verifier,
        defaultVerifierHash: TEST_PUBLIC_VERIFIER_HASH,
        rateLimitPeriodInSeconds: BigInt(ONE_DAY_IN_SECONDS),
        rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
        roleAddresses,
        pauseTypeRoles: LINETH_ROLLUP_V8_PAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
        unpauseTypeRoles: LINETH_ROLLUP_V8_UNPAUSE_TYPES_ROLES as unknown as PauseTypeRole[],
        programKeys: [],
        defaultAdmin: securityCouncil.address,
        dataRollingHashProvider: ADDRESS_ZERO,
        addressFilter: addressFilterAddress,
      };

      const expectedAsTuple = [
        initializationData.initialBlockHash,
        initializationData.initialL2BlockNumber,
        initializationData.genesisTimestamp,
        initializationData.defaultVerifier,
        initializationData.defaultVerifierHash,
        initializationData.rateLimitPeriodInSeconds,
        initializationData.rateLimitAmountInWei,
        initializationData.roleAddresses.map((r) => [r.addressWithRole, r.role]),
        initializationData.pauseTypeRoles.map((p) => [BigInt(p.pauseType), p.role]),
        initializationData.unpauseTypeRoles.map((p) => [BigInt(p.pauseType), p.role]),
        initializationData.programKeys,
        initializationData.defaultAdmin,
        initializationData.dataRollingHashProvider,
        initializationData.addressFilter,
      ];

      const linethRollup = await deployUpgradableFromFactory(
        "src/rollup/LinethRollup.sol:LinethRollup",
        [initializationData, FALLBACK_OPERATOR_ADDRESS, yieldManager],
        {
          initializer: LINETH_ROLLUP_INITIALIZE_SIGNATURE,
          unsafeAllow: ["constructor", "incorrect-initializer-order"],
        },
      );

      const receipt = await linethRollup.deploymentTransaction()?.wait();

      // Locate the init event by topic rather than a fixed log index; the number of preceding
      // RoleGranted/initialization logs changes as init logic evolves.
      const initTopic = linethRollup.interface.getEvent("LineaRollupBaseInitialized")!.topicHash;
      const initLogIndex = receipt!.logs.findIndex((log) => log.topics[0] === initTopic);
      expect(initLogIndex, "LineaRollupBaseInitialized log present").to.be.greaterThanOrEqual(0);

      await expectEventDirectFromReceiptData(
        linethRollup,
        receipt!,
        "LineaRollupBaseInitialized",
        [ethers.zeroPadBytes(ethers.toUtf8Bytes("9.0"), 8), expectedAsTuple],
        initLogIndex,
      );

      expect(await linethRollup.blockHashes(INITIAL_MIGRATION_BLOCK)).to.be.equal(parentStateRootHash);

      const expectedGenesisDataRollingHash = HASH_ZERO;
      expect(await linethRollup.currentDataRollingHash()).to.equal(expectedGenesisDataRollingHash);
      expect(await linethRollup.dataRollingHashExists(expectedGenesisDataRollingHash)).to.equal(1n);
    });

    it("Should store the genesis finalized state: timestamp in bits 0-63 and zero numbers", async () => {
      const genesisTimestamp = BigInt(GENESIS_L2_TIMESTAMP);
      const linethRollup = await deployLinethRollupWithConfig(createDefaultInitData());

      await expectFinalizedState(linethRollup, genesisTimestamp, 0n, 0n);

      // Pin the exact layout: timestamp in bits 0-63, message number 64-127, forced tx number 128-191, top 64 bits zero.
      expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(
        "0x" + "0".repeat(16) + "0".repeat(16) + "0".repeat(16) + genesisTimestamp.toString(16).padStart(16, "0"),
      );
    });

    it("Should seed the initial program keys and emit ProgramKeysSet", async () => {
      const programKeys = [generateRandomBytes(32), generateRandomBytes(32)];
      const linethRollup = await deployLinethRollupWithConfig({ ...createDefaultInitData(), programKeys });

      const receipt = await linethRollup.deploymentTransaction()?.wait();
      const programKeysSetTopic = linethRollup.interface.getEvent("ProgramKeysSet")!.topicHash;
      const programKeysSetLogIndex = receipt!.logs.findIndex((log) => log.topics[0] === programKeysSetTopic);
      expect(programKeysSetLogIndex, "ProgramKeysSet log present").to.be.greaterThanOrEqual(0);

      expectEventDirectFromReceiptData(linethRollup, receipt!, "ProgramKeysSet", [programKeys], programKeysSetLogIndex);

      for (const programKey of programKeys) {
        expect(await linethRollup.programKeys(programKey)).to.be.true;
      }
    });

    it("Should revert if an initial program key is the zero hash", async () => {
      const deployCall = deployLinethRollupWithConfig({
        ...createDefaultInitData(),
        programKeys: [generateRandomBytes(32), HASH_ZERO],
      });

      await expectRevertWithCustomError(linethRollup, deployCall, "ZeroHashNotAllowed");
    });

    it("Should revert if the genesis timestamp does not fit in a uint64", async () => {
      const deployCall = deployLinethRollupWithConfig({
        ...createDefaultInitData(),
        genesisTimestamp: MAX_UINT64 + 1n,
      });

      await expectRevertWithReason(deployCall, "SafeCast: value doesn't fit in 64 bits");
    });

    it("Should assign the VERIFIER_SETTER_ROLE to both SecurityCouncil and Operator", async () => {
      const initData = {
        ...createDefaultInitData(),
        roleAddresses: [...roleAddresses, { addressWithRole: operator.address, role: VERIFIER_SETTER_ROLE }],
      };

      const linethRollup = await deployLinethRollupWithConfig(
        initData,
        FALLBACK_OPERATOR_ADDRESS,
        "src/rollup/LinethRollup.sol:LinethRollup",
      );

      expect(await linethRollup.hasRole(VERIFIER_SETTER_ROLE, securityCouncil.address)).to.be.true;
      expect(await linethRollup.hasRole(VERIFIER_SETTER_ROLE, operator.address)).to.be.true;
    });

    it("Should assign the passed in dataRollingHashProvider address", async () => {
      const initData = {
        ...createDefaultInitData(),
        roleAddresses: [...roleAddresses, { addressWithRole: operator.address, role: VERIFIER_SETTER_ROLE }],
        dataRollingHashProvider: alternateDataRollingHashProviderAddress.address,
      };

      const linethRollup = await deployLinethRollupWithConfig(
        initData,
        FALLBACK_OPERATOR_ADDRESS,
        "src/rollup/LinethRollup.sol:LinethRollup",
      );

      expect(await linethRollup.dataRollingHashProvider()).to.equal(alternateDataRollingHashProviderAddress.address);
    });

    it("Should assign the passed in addressFilter address", async () => {
      const initData = {
        ...createDefaultInitData(),
        roleAddresses: [...roleAddresses, { addressWithRole: operator.address, role: VERIFIER_SETTER_ROLE }],
      };

      const linethRollup = await deployLinethRollupWithConfig(
        initData,
        FALLBACK_OPERATOR_ADDRESS,
        "src/rollup/LinethRollup.sol:LinethRollup",
      );

      expect(await linethRollup.addressFilter()).to.equal(addressFilterAddress);
    });

    it("Should have the linethRollup address as the dataRollingHashProvider", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      const linethRollupAddress = await linethRollup.getAddress();

      expect(await linethRollup.dataRollingHashProvider()).to.equal(linethRollupAddress);
    });

    it("Should have the correct contract version", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      expect(await linethRollup.CONTRACT_VERSION()).to.equal("9.0");
    });

    it("Should revert if the initialize function is called a second time", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      const initData = { ...createDefaultInitData(), roleAddresses };
      const initializeCall = linethRollup.initialize(initData, FALLBACK_OPERATOR_ADDRESS, yieldManager);

      await expectRevertWithCustomError(linethRollup, initializeCall, "InitializedVersionWrong", [0, 10]);
    });
  });

  describe("Upgrading / reinitialisation V10", () => {
    beforeEach(async () => {
      // Simulate a pre-upgrade state: lower the initialized version so reinitializer(10) can run.
      // Migration happens inside reinitializeLineaRollupV10 itself (once), from a non-empty legacy shnarf.
      await linethRollup.setSlotValue(0, 9);
      await linethRollup.setLegacyFinalizedShnarf(generateRandomBytes(32));
    });

    it("Should revert if there is no legacy shnarf to migrate", async () => {
      await linethRollup.setLegacyFinalizedShnarf(HASH_ZERO);

      const upgradeCall = reinitializeUpgradeableProxy(
        linethRollup,
        LinethRollup__factory.abi,
        "reinitializeLineaRollupV10",
        [],
      );

      await expectRevertWithCustomError(linethRollup, upgradeCall, "ZeroHashNotAllowed");
    });

    it("Should emit LineaRollupVersionChanged 8.0 to 9.0", async () => {
      const upgradeCall = reinitializeUpgradeableProxy(
        linethRollup,
        LinethRollup__factory.abi,
        "reinitializeLineaRollupV10",
        [],
      );

      const previousVersion = ethers.zeroPadBytes(ethers.toUtf8Bytes("8.0"), 8);
      const newVersion = ethers.zeroPadBytes(ethers.toUtf8Bytes("9.0"), 8);

      await expectEvent(linethRollup, upgradeCall, "LineaRollupVersionChanged", [previousVersion, newVersion]);
      expect(await linethRollup.CONTRACT_VERSION()).to.equal("9.0");
    });

    it("Migrates currentFinalizedShnarf_DEPRECATED into currentDataRollingHash and anchors it", async () => {
      const legacyFinalizedShnarf = generateRandomBytes(32);
      await linethRollup.setLegacyFinalizedShnarf(legacyFinalizedShnarf);

      const upgradeCall = reinitializeUpgradeableProxy(
        linethRollup,
        LinethRollup__factory.abi,
        "reinitializeLineaRollupV10",
        [],
      );

      await expectEvent(linethRollup, upgradeCall, "LegacyShnarfMigrated", [legacyFinalizedShnarf]);

      expect(await linethRollup.currentFinalizedShnarf_DEPRECATED()).to.equal(HASH_ZERO);
      expect(await linethRollup.currentDataRollingHash()).to.equal(legacyFinalizedShnarf);
      expect(await linethRollup.currentDataTailBytes()).to.equal(0n);
      expect(await linethRollup.dataRollingHashExists(legacyFinalizedShnarf)).to.equal(1n);
    });

    it("Fails to reinitialize twice", async () => {
      await reinitializeUpgradeableProxy(linethRollup, LinethRollup__factory.abi, "reinitializeLineaRollupV10", []);

      const secondUpgradeCall = reinitializeUpgradeableProxy(
        linethRollup,
        LinethRollup__factory.abi,
        "reinitializeLineaRollupV10",
        [],
      );

      await expectRevertWithReason(secondUpgradeCall, INITIALIZED_ALREADY_MESSAGE);
    });
  });

  describe("Program keys admin", () => {
    const programKey = generateRandomBytes(32);

    it("Should revert setProgramKeys without SET_PROGRAM_KEY_ROLE", async () => {
      await expectRevertWithReason(
        linethRollup.connect(nonAuthorizedAccount).setProgramKeys([programKey]),
        buildAccessErrorMessage(nonAuthorizedAccount, SET_PROGRAM_KEY_ROLE),
      );
    });

    it("Should set and unset program keys", async () => {
      await expectEvent(
        linethRollup,
        linethRollup.connect(securityCouncil).setProgramKeys([programKey]),
        "ProgramKeysSet",
        [[programKey]],
      );
      expect(await linethRollup.programKeys(programKey)).to.equal(true);

      await expectEvent(
        linethRollup,
        linethRollup.connect(securityCouncil).unsetProgramKeys([programKey]),
        "ProgramKeysUnset",
        [[programKey]],
      );
      expect(await linethRollup.programKeys(programKey)).to.equal(false);
    });

    it("Should revert when setting an already-set program key", async () => {
      await linethRollup.connect(securityCouncil).setProgramKeys([programKey]);
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).setProgramKeys([programKey]),
        "ProgramKeyAlreadySet",
        [programKey],
      );
    });

    it("Should revert when setting an empty list of program keys", async () => {
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).setProgramKeys([]),
        "ProgramKeysEmpty",
      );
    });

    it("Should revert unsetProgramKeys without UNSET_PROGRAM_KEY_ROLE", async () => {
      await linethRollup.connect(securityCouncil).setProgramKeys([programKey]);

      await expectRevertWithReason(
        linethRollup.connect(nonAuthorizedAccount).unsetProgramKeys([programKey]),
        buildAccessErrorMessage(nonAuthorizedAccount, UNSET_PROGRAM_KEY_ROLE),
      );
    });

    it("Should revert when unsetting an empty list of program keys", async () => {
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).unsetProgramKeys([]),
        "ProgramKeysEmpty",
      );
    });

    it("Should revert when unsetting a program key that is not set", async () => {
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).unsetProgramKeys([programKey]),
        "ProgramKeyNotFound",
        [programKey],
      );
    });
  });

  describe("Change verifier address", () => {
    it("Should revert if the caller has not the VERIFIER_SETTER_ROLE", async () => {
      const setVerifierCall = linethRollup
        .connect(nonAuthorizedAccount)
        .setVerifierAddress(verifier, TEST_PUBLIC_VERIFIER_HASH);

      await expectRevertWithReason(
        setVerifierCall,
        buildAccessErrorMessage(nonAuthorizedAccount, VERIFIER_SETTER_ROLE),
      );
    });

    it("Should revert if the address being set is the zero address", async () => {
      await linethRollup.connect(securityCouncil).grantRole(VERIFIER_SETTER_ROLE, securityCouncil.address);

      const setVerifierCall = linethRollup
        .connect(securityCouncil)
        .setVerifierAddress(ADDRESS_ZERO, TEST_PUBLIC_VERIFIER_HASH);
      await expectRevertWithCustomError(linethRollup, setVerifierCall, "ZeroAddressNotAllowed");
    });

    it("Should revert if the verifier hash being set is the zero hash", async () => {
      await linethRollup.connect(securityCouncil).grantRole(VERIFIER_SETTER_ROLE, securityCouncil.address);
      // The verifier reports the zero hash itself, so only the zero hash check can reject it.
      const zeroHashVerifier = await deployPublicInputCapturingVerifier(HASH_ZERO);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).setVerifierAddress(zeroHashVerifier, HASH_ZERO),
        "ZeroHashNotAllowed",
      );
    });

    it("Should set the new verifier address", async () => {
      await linethRollup.connect(securityCouncil).grantRole(VERIFIER_SETTER_ROLE, securityCouncil.address);

      const newVerifier = await deployTrueVerifier();
      const newVerifierHash = ethers.id("IntegrationTestTrueVerifier");

      await linethRollup.connect(securityCouncil).setVerifierAddress(newVerifier, newVerifierHash);
      expect(await linethRollup.verifiers(newVerifierHash)).to.be.equal(newVerifier);
    });

    it("Should revert if the verifier hash does not match the verifier's VERIFIER_HASH", async () => {
      await linethRollup.connect(securityCouncil).grantRole(VERIFIER_SETTER_ROLE, securityCouncil.address);
      const wrongVerifierHash = generateRandomBytes(32);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.connect(securityCouncil).setVerifierAddress(verifier, wrongVerifierHash),
        "VerifierHashMismatch",
        [wrongVerifierHash, TEST_PUBLIC_VERIFIER_HASH],
      );
    });

    it("Should remove verifier address in storage ", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));
      await linethRollup.connect(securityCouncil).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_HASH);

      expect(await linethRollup.verifiers(TEST_PUBLIC_VERIFIER_HASH)).to.be.equal(ADDRESS_ZERO);
    });

    it("Should revert when removing verifier address if the caller has not the VERIFIER_UNSETTER_ROLE ", async () => {
      ({ verifier, linethRollup } = await loadFixture(deployLinethRollupFixture));

      await expectRevertWithReason(
        linethRollup.connect(nonAuthorizedAccount).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_HASH),
        buildAccessErrorMessage(nonAuthorizedAccount, VERIFIER_UNSETTER_ROLE),
      );
    });

    it("Should emit the correct event", async () => {
      await linethRollup.connect(securityCouncil).grantRole(VERIFIER_SETTER_ROLE, securityCouncil.address);

      const oldVerifierAddress = await linethRollup.verifiers(TEST_PUBLIC_VERIFIER_HASH);

      const setVerifierCall = linethRollup
        .connect(securityCouncil)
        .setVerifierAddress(verifier, TEST_PUBLIC_VERIFIER_HASH);
      let expectedArgs = [verifier, TEST_PUBLIC_VERIFIER_HASH, securityCouncil.address, oldVerifierAddress];

      await expectEvent(linethRollup, setVerifierCall, "VerifierAddressChangedV2", expectedArgs);

      await linethRollup.connect(securityCouncil).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_HASH);

      const unsetVerifierCall = linethRollup.connect(securityCouncil).unsetVerifierAddress(TEST_PUBLIC_VERIFIER_HASH);
      expectedArgs = [ADDRESS_ZERO, TEST_PUBLIC_VERIFIER_HASH, securityCouncil.address, ADDRESS_ZERO];

      await expectEvent(linethRollup, unsetVerifierCall, "VerifierAddressChangedV2", expectedArgs);
    });
  });

  describe("Change address filter", () => {
    beforeEach(async () => {
      await linethRollup.connect(securityCouncil).grantRole(SET_ADDRESS_FILTER_ROLE, securityCouncil.address);
    });

    it("Should revert if the address filter is the zero address", async () => {
      const setAddressFilterCall = linethRollup.connect(securityCouncil).setAddressFilter(ADDRESS_ZERO);
      await expectRevertWithCustomError(linethRollup, setAddressFilterCall, "ZeroAddressNotAllowed");
    });

    it("Should revert if the caller has not the SET_ADDRESS_FILTER_ROLE", async () => {
      const setAddressFilterCall = linethRollup.connect(nonAuthorizedAccount).setAddressFilter(addressFilterAddress);
      await expectRevertWithReason(
        setAddressFilterCall,
        buildAccessErrorMessage(nonAuthorizedAccount, SET_ADDRESS_FILTER_ROLE),
      );
    });

    it("Should set the new address filter", async () => {
      const newAddressFilter = ethers.getAddress(generateRandomBytes(20));
      await linethRollup.connect(securityCouncil).setAddressFilter(newAddressFilter);
      expect(await linethRollup.addressFilter()).to.be.equal(newAddressFilter);
    });

    it("Should emit the AddressFilterChanged event when the address filter is set", async () => {
      const newAddressFilter = ethers.getAddress(generateRandomBytes(20));
      await expectEvent(
        linethRollup,
        linethRollup.connect(securityCouncil).setAddressFilter(newAddressFilter),
        "AddressFilterChanged",
        [addressFilterAddress, newAddressFilter],
      );
    });

    it("Should not emit the event if the address filter is the same", async () => {
      const newAddressFilter = ethers.getAddress(generateRandomBytes(20));

      await expectEvent(
        linethRollup,
        linethRollup.connect(securityCouncil).setAddressFilter(newAddressFilter),
        "AddressFilterChanged",
        [addressFilterAddress, newAddressFilter],
      );

      await expectNoEvent(
        linethRollup,
        linethRollup.connect(securityCouncil).setAddressFilter(newAddressFilter),
        "AddressFilterChanged",
      );
    });
  });

  describe("Validate and get L1 rolling hash", () => {
    it("Should revert if l1 message number != 0 and has no stored rolling hash", async () => {
      const l1MessageNumber = 1n;

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateAndGetL1RollingHash(l1MessageNumber, 0n),
        "MissingRollingHashForMessageNumber",
        [l1MessageNumber],
      );
    });

    it("Should return the zero hash without a lookup if l1 message number == 0", async () => {
      // Even when something is (unexpectedly) stored for message number 0 it must not be read.
      await linethRollup.setRollingHash(0n, generateRandomBytes(32));

      expect(await linethRollup.validateAndGetL1RollingHash(0n, 0n)).to.equal(HASH_ZERO);
    });

    it("Should not apply the monotonicity check if l1 message number == 0", async () => {
      expect(await linethRollup.validateAndGetL1RollingHash(0n, 5n)).to.equal(HASH_ZERO);
    });

    it("Should return the stored rolling hash if l1 message number != 0", async () => {
      const l1MessageNumber = 1n;
      const messageHash = generateRandomBytes(32);

      await linethRollup.addRollingHash(l1MessageNumber, messageHash);

      expect(await linethRollup.validateAndGetL1RollingHash(l1MessageNumber, 0n)).to.equal(
        calculateRollingHash(HASH_ZERO, messageHash),
      );
    });

    it("Should revert if l1 message number is lower than the last finalized message number", async () => {
      const l1MessageNumber = 5n;
      const messageHash = generateRandomBytes(32);

      await linethRollup.addRollingHash(l1MessageNumber, messageHash);

      const lastFinalizedMessageNumber = l1MessageNumber + 1n;
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateAndGetL1RollingHash(l1MessageNumber, lastFinalizedMessageNumber),
        "L1RollingHashMessageNumberDecreasing",
        [l1MessageNumber, lastFinalizedMessageNumber],
      );
    });

    it("Should check monotonicity before the rolling hash lookup", async () => {
      // Nothing is stored for message number 5: the decreasing error must win over the missing rolling hash error.
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateAndGetL1RollingHash(5n, 6n),
        "L1RollingHashMessageNumberDecreasing",
        [5n, 6n],
      );
    });

    it("Should succeed if l1 message number is equal to or greater than the last finalized message number", async () => {
      const l1MessageNumber = 5n;
      const messageHash = generateRandomBytes(32);

      await linethRollup.addRollingHash(l1MessageNumber, messageHash);

      const l1RollingHash = calculateRollingHash(HASH_ZERO, messageHash);

      expect(await linethRollup.validateAndGetL1RollingHash(l1MessageNumber, l1MessageNumber)).to.equal(l1RollingHash);
      expect(await linethRollup.validateAndGetL1RollingHash(l1MessageNumber, l1MessageNumber - 1n)).to.equal(
        l1RollingHash,
      );
    });
  });

  describe("Validate last finalized state", () => {
    const messageNumber = 5n;
    const messageRollingHash = generateRandomBytes(32);
    const forcedTransactionNumber = 3n;
    const forcedTransactionRollingHash = generateRandomBytes(32);

    it("Should accept the packed genesis state", async () => {
      await expect(linethRollup.validateLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n)).to.not.be
        .reverted;
    });

    it("Should accept a packed state", async () => {
      await linethRollup.setLastFinalizedState(123456789n, messageNumber, forcedTransactionNumber);

      await expect(linethRollup.validateLastFinalizedState(123456789n, messageNumber, forcedTransactionNumber)).to.not
        .be.reverted;
    });

    it("Should accept the maximum uint64 values in a packed state", async () => {
      await linethRollup.setLastFinalizedState(MAX_UINT64, MAX_UINT64, MAX_UINT64);

      await expectFinalizedState(linethRollup, MAX_UINT64, MAX_UINT64, MAX_UINT64);
      expect(await linethRollup.getRawFinalizedStateSlot()).to.equal(ethers.toBeHex((1n << 192n) - 1n, 32));
      await expect(linethRollup.validateLastFinalizedState(MAX_UINT64, MAX_UINT64, MAX_UINT64)).to.not.be.reverted;
    });

    it("Should revert with the exact stored and packed values if a packed state field does not match", async () => {
      await linethRollup.setLastFinalizedState(123456789n, messageNumber, forcedTransactionNumber);

      for (const [timestamp, message, forced] of [
        [123456790n, messageNumber, forcedTransactionNumber],
        [123456789n, messageNumber + 1n, forcedTransactionNumber],
        [123456789n, messageNumber, forcedTransactionNumber + 1n],
      ]) {
        await expectRevertWithCustomError(
          linethRollup,
          linethRollup.validateLastFinalizedState(timestamp, message, forced),
          "FinalizationStateIncorrect",
          [timestamp, message, forced],
        );
      }
    });

    it("Should accept a legacy hash state through the migration fallback using the stored rolling hashes", async () => {
      await linethRollup.setRollingHash(messageNumber, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
      await linethRollup.setLegacyLastFinalizedState(
        messageNumber,
        messageRollingHash,
        forcedTransactionNumber,
        forcedTransactionRollingHash,
        123456789n,
      );

      await expect(linethRollup.validateLastFinalizedState(123456789n, messageNumber, forcedTransactionNumber)).to.not
        .be.reverted;
    });

    it("Should accept a legacy hash state with zero numbers (no stored rolling hashes)", async () => {
      await linethRollup.setLegacyLastFinalizedState(0n, HASH_ZERO, 0n, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP);

      await expect(linethRollup.validateLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n)).to.not.be
        .reverted;
    });

    it("Should revert if the legacy state was built with rolling hashes that differ from the stored ones", async () => {
      await linethRollup.setRollingHash(messageNumber, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
      await linethRollup.setLegacyLastFinalizedState(
        messageNumber,
        generateRandomBytes(32),
        forcedTransactionNumber,
        forcedTransactionRollingHash,
        123456789n,
      );

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateLastFinalizedState(123456789n, messageNumber, forcedTransactionNumber),
        "FinalizationStateIncorrect",
        [123456789n, messageNumber, forcedTransactionNumber],
      );
    });

    it("Should revert on a legacy hash state if the timestamp does not match", async () => {
      await linethRollup.setRollingHash(messageNumber, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(forcedTransactionNumber, forcedTransactionRollingHash);
      await linethRollup.setLegacyLastFinalizedState(
        messageNumber,
        messageRollingHash,
        forcedTransactionNumber,
        forcedTransactionRollingHash,
        123456789n,
      );

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateLastFinalizedState(123456788n, messageNumber, forcedTransactionNumber),
        "FinalizationStateIncorrect",
        [123456788n, messageNumber, forcedTransactionNumber],
      );
    });
  });

  describe("Legacy hash state safeguards", () => {
    const legacyMessageNumber = 7n;
    const legacyForcedTransactionNumber = 4n;
    const legacyTimestamp = DEFAULT_LAST_FINALIZED_TIMESTAMP;

    async function setupLegacyState() {
      const messageRollingHash = generateRandomBytes(32);
      const forcedTransactionRollingHash = generateRandomBytes(32);
      await linethRollup.setRollingHash(legacyMessageNumber, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(legacyForcedTransactionNumber, forcedTransactionRollingHash);
      await linethRollup.setLegacyLastFinalizedState(
        legacyMessageNumber,
        messageRollingHash,
        legacyForcedTransactionNumber,
        forcedTransactionRollingHash,
        legacyTimestamp,
      );
      const rawSlot = await linethRollup.getRawFinalizedStateSlot();
      // The raw slot holds the 256-bit legacy hash: the upper 64 bits are set, so the packed branch is not taken.
      expect(BigInt(rawSlot) >> 192n).to.not.equal(0n);
      return rawSlot;
    }

    it("Should expose the legacy hash fragments through the three getters", async () => {
      const rawSlot = BigInt(await setupLegacyState());
      const [timestamp, messageNumber, forcedTransactionNumber] = await readFinalizedStateFragments(linethRollup);

      expect(timestamp).to.equal(rawSlot & MAX_UINT64);
      expect(messageNumber).to.equal((rawSlot >> 64n) & MAX_UINT64);
      expect(forcedTransactionNumber).to.equal((rawSlot >> 128n) & MAX_UINT64);
    });

    it("Should reject the three getter fragments of a legacy hash state in validateLastFinalizedState", async () => {
      await setupLegacyState();
      const [timestamp, messageNumber, forcedTransactionNumber] = await readFinalizedStateFragments(linethRollup);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.validateLastFinalizedState(timestamp, messageNumber, forcedTransactionNumber),
        "FinalizationStateIncorrect",
        [timestamp, messageNumber, forcedTransactionNumber],
      );
      // The real values still pass through the fallback.
      await expect(
        linethRollup.validateLastFinalizedState(legacyTimestamp, legacyMessageNumber, legacyForcedTransactionNumber),
      ).to.not.be.reverted;
    });

    it("Should reject the three getter fragments of a real legacy hash state in setLivenessRecoveryOperator", async () => {
      await setupLegacyState();
      const [timestamp, messageNumber, forcedTransactionNumber] = await readFinalizedStateFragments(linethRollup);
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      // The timestamp fragment of a real hash is a random uint64, in practice far in the future, so the time check
      // rejects first. The state authentication is exercised with a time-compatible fragment in the next test.
      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(timestamp, messageNumber, forcedTransactionNumber),
        "LastFinalizationTimeNotLapsed",
      );
      expect(await linethRollup.hasRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS)).to.be.false;
    });

    it("Should reject legacy-slot fragments in setLivenessRecoveryOperator once the time check is satisfied", async () => {
      // A hash word whose timestamp fragment is a past timestamp cannot be ground out, so craft the raw word directly:
      // non-zero upper 64 bits (legacy hash marker), arbitrary message/forced transaction fragments, a valid timestamp.
      const slot = await getStateVariableSlot(
        "src/_testing/unit/rollup/TestLinethRollup.sol:TestLinethRollup",
        "currentFinalizedTimestamp",
      );
      const craftedWord = (0xdeadbeefn << 192n) | (4n << 128n) | (7n << 64n) | DEFAULT_LAST_FINALIZED_TIMESTAMP;
      await linethRollup.setSlotValue(slot, craftedWord);
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      const [timestamp, messageNumber, forcedTransactionNumber] = await readFinalizedStateFragments(linethRollup);
      expect([timestamp, messageNumber, forcedTransactionNumber]).to.deep.equal([
        DEFAULT_LAST_FINALIZED_TIMESTAMP,
        7n,
        4n,
      ]);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(timestamp, messageNumber, forcedTransactionNumber),
        "FinalizationStateIncorrect",
        [timestamp, messageNumber, forcedTransactionNumber],
      );
      expect(await linethRollup.hasRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS)).to.be.false;
    });

    it("Should not fall back to the legacy hash once the state is packed", async () => {
      // Mappings consistent with a legacy state at (7, 4, ts) exist, but the slot holds a packed state.
      const messageRollingHash = generateRandomBytes(32);
      const forcedTransactionRollingHash = generateRandomBytes(32);
      await linethRollup.setRollingHash(legacyMessageNumber, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(legacyForcedTransactionNumber, forcedTransactionRollingHash);
      await linethRollup.setLastFinalizedState(legacyTimestamp + 1n, 8n, 5n);
      await expectFinalizedState(linethRollup, legacyTimestamp + 1n, 8n, 5n);

      for (const [timestamp, messageNumber, forcedTransactionNumber] of [
        [legacyTimestamp, legacyMessageNumber, legacyForcedTransactionNumber],
        [legacyTimestamp + 1n, 8n, 4n],
        [legacyTimestamp + 1n, 7n, 5n],
        [legacyTimestamp, 8n, 5n],
        [0n, 0n, 0n],
      ]) {
        await expectRevertWithCustomError(
          linethRollup,
          linethRollup.validateLastFinalizedState(timestamp, messageNumber, forcedTransactionNumber),
          "FinalizationStateIncorrect",
          [timestamp, messageNumber, forcedTransactionNumber],
        );
      }

      // Raw slot is untouched by the failed validations.
      await expectFinalizedState(linethRollup, legacyTimestamp + 1n, 8n, 5n);
    });
  });

  // calculateY was removed with the blockhash-centric shnarf cutover (no L1 Horner evaluation).

  describe("liveness recovery operator Role", () => {
    it("Should revert if trying to set liveness recovery operator role before six months have passed", async () => {
      const initialBlock = await ethers.provider.getBlock("latest");

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(BigInt(initialBlock!.timestamp), 0n, 0n),
        "LastFinalizationTimeNotLapsed",
      );
    });

    it("Should revert if the time has passed and the last finalized timestamp does not match", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(123456789n, 0n, 0n),
        "FinalizationStateIncorrect",
        [123456789n, 0n, 0n],
      );
    });

    it("Should revert if the time has passed and the last finalized L1 message number does not match", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 1n, 0n),
        "FinalizationStateIncorrect",
        [DEFAULT_LAST_FINALIZED_TIMESTAMP, 1n, 0n],
      );
    });

    it("Should revert if the time has passed and the last finalized forced transaction number does not match", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 1n),
        "FinalizationStateIncorrect",
        [DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 1n],
      );
    });

    it("Should set the liveness recovery operator role on a non-genesis packed state", async () => {
      await linethRollup.setLastFinalizedState(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 4n);
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 4n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );
    });

    it("Should set the liveness recovery operator role on a legacy hash state (migration fallback)", async () => {
      const messageRollingHash = generateRandomBytes(32);
      const forcedTransactionRollingHash = generateRandomBytes(32);
      await linethRollup.setRollingHash(7n, messageRollingHash);
      await linethRollup.setForcedTransactionRollingHash(4n, forcedTransactionRollingHash);
      await linethRollup.setLegacyLastFinalizedState(
        7n,
        messageRollingHash,
        4n,
        forcedTransactionRollingHash,
        DEFAULT_LAST_FINALIZED_TIMESTAMP,
      );
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 4n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );
    });

    it("Should set the liveness recovery operator role on a legacy hash state with zero numbers", async () => {
      await linethRollup.setLegacyLastFinalizedState(0n, HASH_ZERO, 0n, HASH_ZERO, DEFAULT_LAST_FINALIZED_TIMESTAMP);
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );
    });

    it("Should revert on a legacy hash state whose stored hashes do not match the mappings", async () => {
      await linethRollup.setRollingHash(7n, generateRandomBytes(32));
      await linethRollup.setForcedTransactionRollingHash(4n, generateRandomBytes(32));
      await linethRollup.setLegacyLastFinalizedState(
        7n,
        generateRandomBytes(32),
        4n,
        generateRandomBytes(32),
        DEFAULT_LAST_FINALIZED_TIMESTAMP,
      );
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectRevertWithCustomError(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 4n),
        "FinalizationStateIncorrect",
        [DEFAULT_LAST_FINALIZED_TIMESTAMP, 7n, 4n],
      );
    });

    it("Should reject any argument larger than uint64 max in raw calldata", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);
      const encoded = linethRollup.interface.encodeFunctionData("setLivenessRecoveryOperator", [
        DEFAULT_LAST_FINALIZED_TIMESTAMP,
        0n,
        0n,
      ]);

      // Control: the unmodified calldata is accepted (simulated).
      await admin.call({ to: await linethRollup.getAddress(), data: encoded });

      for (let argument = 0; argument < 3; argument++) {
        const data = ethers.getBytes(encoded);
        data.set(ethers.getBytes(ethers.toBeHex(MAX_UINT64 + 1n, 32)), 4 + argument * 32);

        await expect(
          admin.sendTransaction({ to: await linethRollup.getAddress(), data: ethers.hexlify(data) }),
        ).to.be.revertedWithoutReason();
      }
    });

    it("Should set the liveness recovery operator role after six months have passed", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );

      expect(await linethRollup.hasRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS)).to.be.true;
    });

    it("Should not expect a second event with liveness operator setting", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );

      expect(await linethRollup.hasRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS)).to.be.true;

      await expectNoEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
      );
    });

    it("Should revert if trying to renounce role as liveness recovery operator", async () => {
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        linethRollup,
        linethRollup.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, FALLBACK_OPERATOR_ADDRESS],
      );

      expect(await linethRollup.hasRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS)).to.be.true;

      const renounceCall = linethRollup.renounceRole(OPERATOR_ROLE, FALLBACK_OPERATOR_ADDRESS);

      await expectRevertWithCustomError(linethRollup, renounceCall, "OnlyNonLivenessRecoveryOperator");
    });

    it("Should renounce role if not liveness recovery operator", async () => {
      expect(await linethRollup.hasRole(OPERATOR_ROLE, operator.address)).to.be.true;

      const renounceCall = linethRollup.connect(operator).renounceRole(OPERATOR_ROLE, operator.address);
      const args = [OPERATOR_ROLE, operator.address, operator.address];
      await expectEvent(linethRollup, renounceCall, "RoleRevoked", args);
    });

    it("Should fail to accept ETH on the CallForwardingProxy receive function", async () => {
      callForwardingProxy = await deployCallForwardingProxy(await linethRollup.getAddress());
      const forwardingProxyAddress = await callForwardingProxy.getAddress();

      const tx = {
        to: forwardingProxyAddress,
        value: ethers.parseEther("0.1"),
      };

      await expectRevertWithReason(admin.sendTransaction(tx), "ETH not accepted");
    });

    it("Should be able to submit blobs and finalize via callforwarding proxy", async () => {
      callForwardingProxy = await deployCallForwardingProxy(await linethRollup.getAddress());
      const forwardingProxyAddress = await callForwardingProxy.getAddress();

      expect(await linethRollup.currentL2BlockNumber()).to.equal(0);

      // Deploy new LinethRollup implementation
      const newLinethRollupFactory = await ethers.getContractFactory(
        "src/_testing/unit/rollup/TestLinethRollup.sol:TestLinethRollup",
      );
      const newLinethRollup = await upgrades.upgradeProxy(linethRollup, newLinethRollupFactory, {
        unsafeAllowRenames: true,
        unsafeAllow: ["incorrect-initializer-order"],
      });

      const upgradedContract = await newLinethRollup.waitForDeployment();

      await upgradedContract.setLivenessRecoveryOperatorAddress(forwardingProxyAddress);

      // Grants deployed callforwarding proxy as operator
      await networkTime.increase(SIX_MONTHS_IN_SECONDS);

      await expectEvent(
        upgradedContract,
        upgradedContract.setLivenessRecoveryOperator(DEFAULT_LAST_FINALIZED_TIMESTAMP, 0n, 0n),
        "LivenessRecoveryOperatorRoleGranted",
        [admin.address, forwardingProxyAddress],
      );

      // Submit 2 blobs
      await sendBlobTransactionViaCallForwarder(upgradedContract, 0, 2, forwardingProxyAddress);
      // Submit another 2 blobs
      await sendBlobTransactionViaCallForwarder(upgradedContract, 2, 4, forwardingProxyAddress);

      // Finalize 4 blobs
      await expectSuccessfulFinalizeViaCallForwarder({
        context: {
          callforwarderAddress: forwardingProxyAddress,
          upgradedContract,
        },
        proofConfig: {
          proofData: blobAggregatedProof1To155,
          blobParentShnarfIndex: 4,
          shnarfDataGenerator: generateBlobParentDataRollingHash,
          isMultiple: false,
        },
      });
    });
  });
});
