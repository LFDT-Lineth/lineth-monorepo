/**
 * End-to-end in-place upgrade tests from the previously deployed bytecode.
 *
 * Unlike the unit reinitialisation tests (which simulate a legacy proxy by overwriting the initialized-version slot),
 * these deploy the actual legacy implementations (Validium "2.0" and LinethRollup "8.0", from
 * `local-deployments-artifacts/dynamic-artifacts`) behind a real TransparentUpgradeableProxy + ProxyAdmin, initialize
 * them exactly as a partner/production network would have, and then upgrade via `ProxyAdmin.upgradeAndCall` with the
 * new reinitializer. This exercises:
 *   - storage layout compatibility (pre-upgrade state is read back through the new implementation),
 *   - the real initialized version a legacy proxy is at (and that the new `initialize` rejects it),
 *   - the legacy-shnarf -> dataRollingHash migration,
 *   - a full post-upgrade submission + finalization chaining from the migrated value, using the
 *     "no transition" defaults for the final L1 rolling hash fields,
 *   - forced transactions across the upgrade: one submitted pre-upgrade through the legacy (Mimc-linked, 11-field
 *     struct) gateway, the cutover to the V9 gateway (10-field struct), and a finalization covering both.
 */
import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { loadFixture } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import { ForcedTransactionGateway, TestLinethRollup } from "contracts/typechain-types";
import { InterfaceAbi, Wallet } from "ethers";
import { ethers } from "hardhat";

import {
  ArtifactContract,
  GENESIS_FINALIZED_STATE,
  LEGACY_GENESIS_FINALIZED_STATE,
  LEGACY_GATEWAY_MIN_GAS_LIMIT,
  decodeForcedTransactionAdded,
  deployAddressFilterArtifact,
  deployArtifactProxy,
  deployLegacyForcedTransactionGateway,
  getAccountsFixture,
  LOCAL_STACK_GATEWAY_CONFIG,
  legacyInitData,
  signForcedTransactionData,
  getStateVariableSlot,
} from "./helpers";
import LinethRollupV8Artifact from "../../../local-deployments-artifacts/dynamic-artifacts/LinethRollupV8.json";
import ValidiumV2Artifact from "../../../local-deployments-artifacts/dynamic-artifacts/ValidiumV2.json";
import {
  ADDRESS_ZERO,
  FORCED_TRANSACTION_SENDER_ROLE,
  GENESIS_L2_TIMESTAMP,
  HASH_ZERO,
  INITIALIZED_ALREADY_MESSAGE,
  SET_PROGRAM_KEY_ROLE,
  TEST_AGGREGATION_PROGRAM_KEY,
  INITIAL_WITHDRAW_LIMIT,
  ONE_DAY_IN_SECONDS,
  OPERATOR_ROLE,
} from "../common/constants";
import {
  buildEip1559Transaction,
  buildForcedTransaction,
  computeDataRollingHash,
  expectEvent,
  expectEvents,
  expectRevertWithCustomError,
  expectRevertWithReason,
  generateRandomBytes,
  packedFinalizedStateSlot,
} from "../common/helpers";

const toBytes8 = (version: string) => ethers.zeroPadBytes(ethers.toUtf8Bytes(version), 8);

async function initializedVersion(proxyAddress: string): Promise<bigint> {
  // OpenZeppelin 4.9 Initializable: `uint8 _initialized` in the low byte of slot 0.
  return BigInt(await ethers.provider.getStorage(proxyAddress, 0)) & 0xffn;
}

/** Finalization data for the first post-upgrade finalization, with "no transition" L1 rolling hash defaults. */
function postUpgradeFinalizationData(
  parentDataRollingHash: string,
  endDataRollingHash: string,
  finalTimestamp: bigint,
  finalForcedTransactionNumber = 0n,
) {
  return {
    parentBlockHash: HASH_ZERO, // migration path: no block hash was ever stored by the legacy version
    endBlockNumber: 10n,
    lastFinalizedTimestamp: BigInt(GENESIS_L2_TIMESTAMP),
    finalTimestamp,
    lastFinalizedL1RollingHashMessageNumber: 0n,
    l1RollingHashMessageNumber: 0n, // default
    l2MerkleTreesDepth: 0n,
    lastFinalizedForcedTransactionNumber: 0n,
    finalForcedTransactionNumber, // actual value: 0 unless forced transactions were submitted
    finalBlockHash: generateRandomBytes(32),
    parentDataRollingHash,
    endDataRollingHash,
    parentDataTailTakeBytes: 0n,
    finalDataTailDiscardBytes: 0n,
    aggregationProgramKey: TEST_AGGREGATION_PROGRAM_KEY,
    l2MerkleRoots: [],
    filteredAddresses: [],
    programKeys: [],
    l2MessagingBlocksOffsets: "0x",
  };
}

/** Allows the fixtures' aggregation program key on an upgraded proxy, which starts with no program keys. */
async function allowAggregationProgramKey(
  rollup: Pick<TestLinethRollup, "connect">,
  securityCouncil: SignerWithAddress,
): Promise<void> {
  await rollup.connect(securityCouncil).grantRole(SET_PROGRAM_KEY_ROLE, securityCouncil.address);
  await rollup.connect(securityCouncil).setProgramKeys([TEST_AGGREGATION_PROGRAM_KEY]);
}

/** Post-upgrade `getRequiredForcedTransactionFields` call against the (still legacy-hash) genesis finalized state. */
const genesisRequiredFields = (rollup: {
  getRequiredForcedTransactionFields(
    timestamp: bigint,
    messageNumber: bigint,
    forcedTransactionNumber: bigint,
  ): Promise<ReturnType<TestLinethRollup["getRequiredForcedTransactionFields"]> extends Promise<infer R> ? R : never>;
}) =>
  rollup.getRequiredForcedTransactionFields(
    GENESIS_FINALIZED_STATE.timestamp,
    GENESIS_FINALIZED_STATE.messageNumber,
    GENESIS_FINALIZED_STATE.forcedTransactionNumber,
  );

const VALIDIUM_FQN = "src/rollup/Validium.sol:Validium";
const LINETH_ROLLUP_FQN = "src/_testing/unit/rollup/TestLinethRollup.sol:TestLinethRollup";

/** Raw word of the slot shared by the three `currentFinalized*` variables (read straight from storage). */
async function rawFinalizedSlot(proxyAddress: string, fullyQualifiedName: string): Promise<string> {
  const slot = await getStateVariableSlot(fullyQualifiedName, "currentFinalizedTimestamp");
  return ethers.zeroPadValue(await ethers.provider.getStorage(proxyAddress, slot), 32);
}

describe("Legacy in-place upgrades (real previous bytecode)", () => {
  let admin: SignerWithAddress;
  let securityCouncil: SignerWithAddress;
  let operator: SignerWithAddress;

  before(async () => {
    ({ admin, securityCouncil, operator } = await loadFixture(getAccountsFixture));
  });

  describe("Validium 2.0 -> 3.0 (reinitializeValidiumV3)", () => {
    async function deployValidiumV2Fixture() {
      const legacy = await deployArtifactProxy(
        ValidiumV2Artifact as { abi: InterfaceAbi; bytecode: string },
        (verifier) => [legacyInitData(verifier, operator.address, securityCouncil.address, securityCouncil.address)],
        admin,
      );
      const newImplementation = await (await ethers.getContractFactory("Validium")).deploy();
      const validium = await ethers.getContractAt("Validium", legacy.proxyAddress);
      return { ...legacy, newImplementation: await newImplementation.getAddress(), validium };
    }

    async function upgradeValidium(fixture: Awaited<ReturnType<typeof deployValidiumV2Fixture>>) {
      const reinitCalldata = fixture.validium.interface.encodeFunctionData("reinitializeValidiumV3", []);
      return fixture.proxyAdmin.upgradeAndCall(fixture.proxyAddress, fixture.newImplementation, reinitCalldata);
    }

    it("Starts from the real legacy state: Validium 2.0 at initialized version 1 with a non-empty shnarf", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      expect(await fixture.proxy.CONTRACT_VERSION()).to.equal("2.0");
      expect(await initializedVersion(fixture.proxyAddress)).to.equal(1n);
      expect(await fixture.proxy.currentFinalizedShnarf()).to.not.equal(HASH_ZERO);
    });

    it("Migrates the legacy shnarf, emits the events and lands on version 3", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      const legacyShnarf = await fixture.proxy.currentFinalizedShnarf();

      await expectEvents(fixture.validium, upgradeValidium(fixture), [
        { name: "LegacyShnarfMigrated", args: [legacyShnarf] },
        { name: "LineaRollupVersionChanged", args: [toBytes8("2.0"), toBytes8("3.0")] },
      ]);

      expect(await initializedVersion(fixture.proxyAddress)).to.equal(3n);
      expect(await fixture.validium.CONTRACT_VERSION()).to.equal("3.0");
      expect(await fixture.validium.currentDataRollingHash()).to.equal(legacyShnarf);
      expect(await fixture.validium.currentDataTailBytes()).to.equal(0n);
      expect(await fixture.validium.dataRollingHashExists(legacyShnarf)).to.equal(1n);
      expect(await fixture.validium.currentFinalizedShnarf_DEPRECATED()).to.equal(HASH_ZERO);
    });

    it("Preserves the pre-upgrade state through the new storage layout", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      const before = {
        currentL2BlockNumber: await fixture.proxy.currentL2BlockNumber(),
        currentFinalizedState: await fixture.proxy.currentFinalizedState(),
        verifier: await fixture.proxy.verifiers(0),
        nextForcedTransactionNumber: await fixture.proxy.nextForcedTransactionNumber(),
        shnarfProvider: await fixture.proxy.shnarfProvider(),
        addressFilter: await fixture.proxy.addressFilter(),
        limitInWei: await fixture.proxy.limitInWei(),
        periodInSeconds: await fixture.proxy.periodInSeconds(),
      };

      await upgradeValidium(fixture);
      const v = fixture.validium;

      expect(await v.currentL2BlockNumber()).to.equal(before.currentL2BlockNumber);
      // The slot (legacy hash before the first finalization) is preserved bit for bit.
      expect(await rawFinalizedSlot(fixture.proxyAddress, VALIDIUM_FQN)).to.equal(before.currentFinalizedState);
      expect(await v.verifiers(0)).to.equal(before.verifier);
      expect(await v.nextForcedTransactionNumber()).to.equal(before.nextForcedTransactionNumber);
      // The renamed provider slot keeps the legacy value (address(this) when deployed with the zero address).
      expect(await v.dataRollingHashProvider()).to.equal(before.shnarfProvider);
      expect(await v.dataRollingHashProvider()).to.equal(fixture.proxyAddress);
      expect(await v.addressFilter()).to.equal(before.addressFilter);
      expect(await v.limitInWei()).to.equal(before.limitInWei);
      expect(await v.periodInSeconds()).to.equal(before.periodInSeconds);
      expect(await v.hasRole(OPERATOR_ROLE, operator.address)).to.be.true;
      expect(await v.hasRole(await v.DEFAULT_ADMIN_ROLE(), securityCouncil.address)).to.be.true;
    });

    it("Rejects initialize and a second reinitialization after the upgrade", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      await upgradeValidium(fixture);

      const initData = {
        initialBlockHash: generateRandomBytes(32),
        initialL2BlockNumber: 0n,
        genesisTimestamp: 0n,
        defaultVerifier: fixture.verifier,
        defaultVerifierHash: HASH_ZERO,
        rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
        rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
        roleAddresses: [],
        pauseTypeRoles: [],
        unpauseTypeRoles: [],
        programKeys: [],
        defaultAdmin: securityCouncil.address,
        dataRollingHashProvider: ADDRESS_ZERO,
        addressFilter: securityCouncil.address,
      };
      await expectRevertWithCustomError(
        fixture.validium,
        fixture.validium.initialize(initData),
        "InitializedVersionWrong",
        [0, 3],
      );
      await expectRevertWithReason(upgradeValidium(fixture), INITIALIZED_ALREADY_MESSAGE);
      await expectRevertWithReason(fixture.validium.reinitializeValidiumV3(), INITIALIZED_ALREADY_MESSAGE);
    });

    it("Rejects initialize on the legacy proxy before the upgrade call (version 1)", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      // Upgrade without calling the reinitializer: the proxy is still at version 1.
      await fixture.proxyAdmin.upgrade(fixture.proxyAddress, fixture.newImplementation);
      expect(await initializedVersion(fixture.proxyAddress)).to.equal(1n);

      const initData = {
        initialBlockHash: generateRandomBytes(32),
        initialL2BlockNumber: 0n,
        genesisTimestamp: 0n,
        defaultVerifier: fixture.verifier,
        defaultVerifierHash: HASH_ZERO,
        rateLimitPeriodInSeconds: ONE_DAY_IN_SECONDS,
        rateLimitAmountInWei: INITIAL_WITHDRAW_LIMIT,
        roleAddresses: [],
        pauseTypeRoles: [],
        unpauseTypeRoles: [],
        programKeys: [],
        defaultAdmin: securityCouncil.address,
        dataRollingHashProvider: ADDRESS_ZERO,
        addressFilter: securityCouncil.address,
      };
      await expectRevertWithCustomError(
        fixture.validium,
        fixture.validium.initialize(initData),
        "InitializedVersionWrong",
        [0, 1],
      );
    });

    it("Submits and finalizes from the migrated dataRollingHash using the no-transition defaults", async () => {
      const fixture = await loadFixture(deployValidiumV2Fixture);
      const legacyShnarf = await fixture.proxy.currentFinalizedShnarf();
      const legacyFinalizedState = await fixture.proxy.currentFinalizedState();
      await upgradeValidium(fixture);
      const v = fixture.validium;

      const endDataRollingHash = generateRandomBytes(32);
      await v.connect(operator).acceptDataRollingHash(legacyShnarf, endDataRollingHash);

      const finalTimestamp = BigInt((await ethers.provider.getBlock("latest"))!.timestamp) - 1n;
      const finalizationData = postUpgradeFinalizationData(legacyShnarf, endDataRollingHash, finalTimestamp);

      // L1 defaults keep the previous (genesis) L1 rolling hash state; forced transaction state is still the genesis
      // (0, EMPTY_HASH) passed in, so only the timestamp moves.
      // The event carries the kept values, so it always matches the stored finalized state.
      await allowAggregationProgramKey(v as unknown as TestLinethRollup, securityCouncil);
      // The legacy proof type 0 verifier stays reachable under the zero verifier hash.
      await expectEvent(
        v,
        v.connect(operator).finalizeBlocks("0x01", HASH_ZERO, finalizationData),
        "FinalizedStateUpdated",
        [finalizationData.endBlockNumber, finalTimestamp, 0n, 0n],
      );

      expect(legacyFinalizedState).to.not.equal(await rawFinalizedSlot(fixture.proxyAddress, VALIDIUM_FQN));
      expect(await v.currentFinalizedTimestamp()).to.equal(finalizationData.finalTimestamp);
      expect(await v.currentFinalizedL1RollingHashMessageNumber()).to.equal(0n);
      expect(await v.currentFinalizedForcedTransactionNumber()).to.equal(0n);
      expect(await rawFinalizedSlot(fixture.proxyAddress, VALIDIUM_FQN)).to.equal(
        packedFinalizedStateSlot(finalizationData.finalTimestamp, 0n, 0n),
      );
      expect(await v.currentDataRollingHash()).to.equal(endDataRollingHash);
      expect(await v.currentL2BlockNumber()).to.equal(finalizationData.endBlockNumber);
      expect(await v.blockHashes(finalizationData.endBlockNumber)).to.equal(finalizationData.finalBlockHash);
    });
  });

  describe("LinethRollup 8.0 -> 9.0 (reinitializeLineaRollupV10)", () => {
    async function deployLinethRollupV8Fixture() {
      const yieldManager = ethers.Wallet.createRandom().address;
      const legacy = await deployArtifactProxy(
        LinethRollupV8Artifact as { abi: InterfaceAbi; bytecode: string },
        (verifier) => [
          legacyInitData(verifier, operator.address, securityCouncil.address, securityCouncil.address),
          operator.address,
          yieldManager,
        ],
        admin,
      );
      // TestLinethRollup is the production LinethRollup plus calldata DA, so the post-upgrade round-trip can run
      // without blob-carrying transactions. The reinitializer and storage layout are identical.
      const newImplementation = await (await ethers.getContractFactory("TestLinethRollup")).deploy();
      const linethRollup = await ethers.getContractAt("TestLinethRollup", legacy.proxyAddress);
      return { ...legacy, newImplementation: await newImplementation.getAddress(), linethRollup };
    }

    async function upgradeLinethRollup(fixture: Awaited<ReturnType<typeof deployLinethRollupV8Fixture>>) {
      const reinitCalldata = fixture.linethRollup.interface.encodeFunctionData("reinitializeLineaRollupV10", []);
      return fixture.proxyAdmin.upgradeAndCall(fixture.proxyAddress, fixture.newImplementation, reinitCalldata);
    }

    it("Starts from the real legacy state: LinethRollup 8.0 below initializer version 10 with a non-empty shnarf", async () => {
      const fixture = await loadFixture(deployLinethRollupV8Fixture);
      expect(await fixture.proxy.CONTRACT_VERSION()).to.equal("8.0");
      expect(await initializedVersion(fixture.proxyAddress)).to.be.lessThan(10n);
      expect(await fixture.proxy.currentFinalizedShnarf()).to.not.equal(HASH_ZERO);
    });

    it("Migrates the legacy shnarf, preserves state and lands on contract version 9.0 (initializer version 10)", async () => {
      const fixture = await loadFixture(deployLinethRollupV8Fixture);
      const legacyShnarf = await fixture.proxy.currentFinalizedShnarf();
      const before = {
        currentL2BlockNumber: await fixture.proxy.currentL2BlockNumber(),
        currentFinalizedState: await fixture.proxy.currentFinalizedState(),
        verifier: await fixture.proxy.verifiers(0),
        livenessRecoveryOperator: await fixture.proxy.livenessRecoveryOperator(),
        shnarfProvider: await fixture.proxy.shnarfProvider(),
      };

      await expectEvents(fixture.linethRollup, upgradeLinethRollup(fixture), [
        { name: "LegacyShnarfMigrated", args: [legacyShnarf] },
        { name: "LineaRollupVersionChanged", args: [toBytes8("8.0"), toBytes8("9.0")] },
      ]);

      const r = fixture.linethRollup;
      expect(await r.CONTRACT_VERSION()).to.equal("9.0");
      expect(await initializedVersion(fixture.proxyAddress)).to.equal(10n);
      expect(await r.currentDataRollingHash()).to.equal(legacyShnarf);
      expect(await r.dataRollingHashExists(legacyShnarf)).to.equal(1n);
      expect(await r.currentFinalizedShnarf_DEPRECATED()).to.equal(HASH_ZERO);

      expect(await r.currentL2BlockNumber()).to.equal(before.currentL2BlockNumber);
      // The slot (legacy hash before the first finalization) is preserved bit for bit.
      expect(await rawFinalizedSlot(fixture.proxyAddress, LINETH_ROLLUP_FQN)).to.equal(before.currentFinalizedState);
      expect(await r.verifiers(0)).to.equal(before.verifier);
      expect(await r.livenessRecoveryOperator()).to.equal(before.livenessRecoveryOperator);
      expect(await r.dataRollingHashProvider()).to.equal(before.shnarfProvider);
      expect(await r.hasRole(OPERATOR_ROLE, operator.address)).to.be.true;
    });

    it("Rejects a second reinitialization after the upgrade", async () => {
      const fixture = await loadFixture(deployLinethRollupV8Fixture);
      await upgradeLinethRollup(fixture);
      await expectRevertWithReason(fixture.linethRollup.reinitializeLineaRollupV10(), INITIALIZED_ALREADY_MESSAGE);
    });

    it("Submits and finalizes from the migrated dataRollingHash using the no-transition defaults", async () => {
      const fixture = await loadFixture(deployLinethRollupV8Fixture);
      const legacyShnarf = await fixture.proxy.currentFinalizedShnarf();
      await upgradeLinethRollup(fixture);
      const r = fixture.linethRollup;

      const compressedData = generateRandomBytes(64);
      const endDataRollingHash = computeDataRollingHash(legacyShnarf, ethers.keccak256(compressedData));
      await r.connect(operator).submitDataAsCalldata(compressedData, legacyShnarf, endDataRollingHash);

      const finalTimestamp = BigInt((await ethers.provider.getBlock("latest"))!.timestamp) - 1n;
      const finalizationData = postUpgradeFinalizationData(legacyShnarf, endDataRollingHash, finalTimestamp);

      await allowAggregationProgramKey(r, securityCouncil);
      // The legacy proof type 0 verifier stays reachable under the zero verifier hash.
      await expectEvent(
        r,
        r.connect(operator).finalizeBlocks("0x01", HASH_ZERO, finalizationData),
        "FinalizedStateUpdated",
        [finalizationData.endBlockNumber, finalTimestamp, 0n, 0n],
      );

      expect(await r.currentDataRollingHash()).to.equal(endDataRollingHash);
      expect(await r.currentL2BlockNumber()).to.equal(finalizationData.endBlockNumber);
      expect(await r.blockHashes(finalizationData.endBlockNumber)).to.equal(finalizationData.finalBlockHash);
    });

    describe("Forced transactions across the upgrade", () => {
      const l2Wallet = new Wallet(ethers.id("forced-transaction-l2-signer"));

      async function deployLinethRollupV8WithGatewayFixture() {
        const addressFilter = await deployAddressFilterArtifact(admin, securityCouncil.address);
        const legacy = await deployArtifactProxy(
          LinethRollupV8Artifact as { abi: InterfaceAbi; bytecode: string },
          (verifier) => [
            legacyInitData(verifier, operator.address, securityCouncil.address, addressFilter),
            operator.address,
            Wallet.createRandom().address,
          ],
          admin,
        );
        const legacyGateway = await deployLegacyForcedTransactionGateway(
          admin,
          legacy.proxyAddress,
          securityCouncil.address,
          addressFilter,
        );
        await (legacy.proxy.connect(securityCouncil) as ArtifactContract).grantRole(
          FORCED_TRANSACTION_SENDER_ROLE,
          await legacyGateway.getAddress(),
        );

        const newImplementation = await (await ethers.getContractFactory("TestLinethRollup")).deploy();
        const linethRollup = await ethers.getContractAt("TestLinethRollup", legacy.proxyAddress);
        return {
          ...legacy,
          newImplementation: await newImplementation.getAddress(),
          linethRollup,
          legacyGateway,
          addressFilter,
        };
      }

      /** Submits a forced transaction on LinethRollup 8.0 through the legacy gateway (11-field struct). */
      async function submitThroughLegacyGateway(
        fixture: Awaited<ReturnType<typeof deployLinethRollupV8WithGatewayFixture>>,
      ) {
        const data = await signForcedTransactionData(l2Wallet, { nonce: 0, gasLimit: LEGACY_GATEWAY_MIN_GAS_LIMIT });
        const fee = (await fixture.proxy.getRequiredForcedTransactionFields())[4];
        const tx = await fixture.legacyGateway.submitForcedTransaction(
          buildEip1559Transaction(data),
          LEGACY_GENESIS_FINALIZED_STATE,
          { value: fee },
        );
        const [added] = await decodeForcedTransactionAdded(tx, fixture.proxy);
        return { data, added };
      }

      /** Deploys the V9 gateway from current source and moves FORCED_TRANSACTION_SENDER_ROLE over to it. */
      async function cutOverToV9Gateway(fixture: Awaited<ReturnType<typeof deployLinethRollupV8WithGatewayFixture>>) {
        const gateway = (await (
          await ethers.getContractFactory("ForcedTransactionGateway")
        ).deploy(
          fixture.proxyAddress,
          LOCAL_STACK_GATEWAY_CONFIG.destinationChainId,
          LOCAL_STACK_GATEWAY_CONFIG.l2BlockBuffer,
          LOCAL_STACK_GATEWAY_CONFIG.minGasLimit,
          LOCAL_STACK_GATEWAY_CONFIG.maxGasLimit,
          LOCAL_STACK_GATEWAY_CONFIG.maxInputLength,
          securityCouncil.address,
          fixture.addressFilter,
          LOCAL_STACK_GATEWAY_CONFIG.l2BlockDurationSeconds,
          LOCAL_STACK_GATEWAY_CONFIG.blockNumberDeadlineBuffer,
        )) as unknown as ForcedTransactionGateway;

        const r = fixture.linethRollup.connect(securityCouncil);
        await r.grantRole(FORCED_TRANSACTION_SENDER_ROLE, await gateway.getAddress());
        await r.revokeRole(FORCED_TRANSACTION_SENDER_ROLE, await fixture.legacyGateway.getAddress());
        return gateway;
      }

      it("Preserves the forced transaction state submitted through the legacy gateway", async () => {
        const fixture = await loadFixture(deployLinethRollupV8WithGatewayFixture);
        const { data, added } = await submitThroughLegacyGateway(fixture);
        expect(added.args.forcedTransactionNumber).to.equal(1n);
        expect(added.args.from).to.equal(l2Wallet.address);
        expect(ethers.keccak256(added.args.rlpEncodedSignedTransaction)).to.equal(data.hash);

        const before = {
          nextForcedTransactionNumber: await fixture.proxy.nextForcedTransactionNumber(),
          rollingHash: await fixture.proxy.forcedTransactionRollingHashes(1n),
          blockNumberDeadline: await fixture.proxy.forcedTransactionL2BlockNumbers(1n),
          fee: await fixture.proxy.forcedTransactionFeeInWei(),
          addressFilter: await fixture.proxy.addressFilter(),
          requiredFields: await fixture.proxy.getRequiredForcedTransactionFields(),
        };
        expect(before.nextForcedTransactionNumber).to.equal(2n);
        expect(before.rollingHash).to.equal(added.args.forcedTransactionRollingHash);

        await upgradeLinethRollup(fixture);
        const r = fixture.linethRollup;

        expect(await r.nextForcedTransactionNumber()).to.equal(before.nextForcedTransactionNumber);
        expect(await r.forcedTransactionRollingHashes(1n)).to.equal(before.rollingHash);
        expect(await r.forcedTransactionL2BlockNumbers(1n)).to.equal(before.blockNumberDeadline);
        expect(await r.forcedTransactionFeeInWei()).to.equal(before.fee);
        expect(await r.addressFilter()).to.equal(before.addressFilter);
        // The legacy 5-value return led with the finalized state hash; the new 4-value return drops it.
        expect([...(await genesisRequiredFields(r))]).to.deep.equal([...before.requiredFields].slice(1));
        // The upgrade itself does not touch roles: the legacy gateway keeps its role until it is revoked.
        expect(await r.hasRole(FORCED_TRANSACTION_SENDER_ROLE, await fixture.legacyGateway.getAddress())).to.be.true;
      });

      it("Cuts over to the V9 gateway: the 10-field struct chains from the legacy rolling hash", async () => {
        const fixture = await loadFixture(deployLinethRollupV8WithGatewayFixture);
        const { added: legacyAdded } = await submitThroughLegacyGateway(fixture);
        await upgradeLinethRollup(fixture);
        const gateway = await cutOverToV9Gateway(fixture);
        const r = fixture.linethRollup;

        const data = await signForcedTransactionData(l2Wallet, { nonce: 1 });
        const fee = (await genesisRequiredFields(r)).forcedTransactionFeeAmount;
        const tx = await gateway.submitForcedTransaction(buildForcedTransaction(data), GENESIS_FINALIZED_STATE, {
          value: fee,
        });

        const [added] = await decodeForcedTransactionAdded(tx, r);
        expect(added.args.forcedTransactionNumber).to.equal(2n);
        expect(added.args.from).to.equal(l2Wallet.address);
        expect(ethers.keccak256(added.args.rlpEncodedSignedTransaction)).to.equal(data.hash);
        expect(added.args.blockNumberDeadline).to.be.greaterThan(legacyAdded.args.blockNumberDeadline);

        // Rolling hash formula per the rollup spec: keccak256(prev ‖ txHash ‖ deadline ‖ from), chained from the
        // value the legacy gateway stored before the upgrade.
        const expectedRollingHash = ethers.keccak256(
          ethers.solidityPacked(
            ["bytes32", "bytes32", "uint256", "address"],
            [
              legacyAdded.args.forcedTransactionRollingHash,
              data.hash,
              added.args.blockNumberDeadline,
              l2Wallet.address,
            ],
          ),
        );
        expect(added.args.forcedTransactionRollingHash).to.equal(expectedRollingHash);
        expect(await r.forcedTransactionRollingHashes(2n)).to.equal(expectedRollingHash);
        expect(await r.nextForcedTransactionNumber()).to.equal(3n);
      });

      it("Rejects the legacy gateway after its role is revoked and the legacy struct on the V9 gateway", async () => {
        const fixture = await loadFixture(deployLinethRollupV8WithGatewayFixture);
        await upgradeLinethRollup(fixture);
        const gateway = await cutOverToV9Gateway(fixture);
        const r = fixture.linethRollup;
        const fee = (await genesisRequiredFields(r)).forcedTransactionFeeAmount;
        const data = await signForcedTransactionData(l2Wallet, { gasLimit: LOCAL_STACK_GATEWAY_CONFIG.minGasLimit });

        // The legacy gateway calls the removed zero-argument `getRequiredForcedTransactionFields()` on the upgraded
        // rollup, which no longer exists, so it reverts before reaching the role check (a missing role would otherwise
        // produce the AccessControl error). Either way it can no longer submit.
        await expect(
          fixture.legacyGateway.submitForcedTransaction(buildEip1559Transaction(data), LEGACY_GENESIS_FINALIZED_STATE, {
            value: fee,
          }),
        ).to.be.revertedWithoutReason();
        expect(await r.nextForcedTransactionNumber()).to.equal(1n);

        // With the sender role revoked the legacy gateway is also not authorised.
        expect(await r.hasRole(FORCED_TRANSACTION_SENDER_ROLE, await fixture.legacyGateway.getAddress())).to.be.false;

        // The V9 gateway has a different submitForcedTransaction selector (no access list in the struct).
        await expect(
          admin.sendTransaction({
            to: await gateway.getAddress(),
            data: fixture.legacyGateway.interface.encodeFunctionData("submitForcedTransaction", [
              buildEip1559Transaction(data),
              LEGACY_GENESIS_FINALIZED_STATE,
            ]),
            value: fee,
          }),
        ).to.be.reverted;
        expect(await r.nextForcedTransactionNumber()).to.equal(1n);
      });

      it("Finalizes forced transactions from both gateways in the first post-upgrade finalization", async () => {
        const fixture = await loadFixture(deployLinethRollupV8WithGatewayFixture);
        const legacyShnarf = await fixture.proxy.currentFinalizedShnarf();
        await submitThroughLegacyGateway(fixture);
        await upgradeLinethRollup(fixture);
        const gateway = await cutOverToV9Gateway(fixture);
        const r = fixture.linethRollup;

        const data = await signForcedTransactionData(l2Wallet, { nonce: 1 });
        await gateway.submitForcedTransaction(buildForcedTransaction(data), GENESIS_FINALIZED_STATE, {
          value: (await genesisRequiredFields(r)).forcedTransactionFeeAmount,
        });

        const compressedData = generateRandomBytes(64);
        const endDataRollingHash = computeDataRollingHash(legacyShnarf, ethers.keccak256(compressedData));
        await r.connect(operator).submitDataAsCalldata(compressedData, legacyShnarf, endDataRollingHash);

        const finalTimestamp = BigInt((await ethers.provider.getBlock("latest"))!.timestamp) - 1n;
        const finalizationData = postUpgradeFinalizationData(legacyShnarf, endDataRollingHash, finalTimestamp, 2n);

        await allowAggregationProgramKey(r, securityCouncil);
        // The legacy proof type 0 verifier stays reachable under the zero verifier hash.
        await expectEvent(
          r,
          r.connect(operator).finalizeBlocks("0x01", HASH_ZERO, finalizationData),
          "FinalizedStateUpdated",
          [finalizationData.endBlockNumber, finalTimestamp, 0n, 2n],
        );
        expect(await r.currentL2BlockNumber()).to.equal(finalizationData.endBlockNumber);
      });
    });
  });
});
