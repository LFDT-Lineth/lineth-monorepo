/**
 * Version conformance of the ForcedTransactionGateway against the artifacts the local stack deploys.
 *
 * The gateway's `submitForcedTransaction` ABI differs between versions:
 *   - V8 (`deploy-lineth-rollup-v8`): LinethRollupV8 + the legacy Mimc-linked gateway, whose transaction struct has
 *     11 fields (it carries an access list) and whose gas floor is fixed in the bytecode.
 *   - V9 (`deploy-lineth-rollup-v9-stub`): LinethRollupV9Stub + the current gateway, whose transaction struct has
 *     10 fields (no access list) and whose gas floor is set at deployment.
 *
 * These tests deploy each pairing from `local-deployments-artifacts`, as the deployment scripts do, and check that
 * each gateway accepts its own struct and rejects the other version's. The in-place 8.0 -> 9.0 upgrade is covered in
 * `LegacyUpgrade.ts`.
 */
import { SignerWithAddress } from "@nomicfoundation/hardhat-ethers/signers";
import { loadFixture } from "@nomicfoundation/hardhat-network-helpers";
import { expect } from "chai";
import { FORCED_TRANSACTION_SENDER_ROLE } from "contracts/common/constants";
import { Interface, InterfaceAbi, Wallet } from "ethers";
import { artifacts, ethers } from "hardhat";

import {
  ArtifactContract,
  GENESIS_FINALIZED_STATE,
  LEGACY_GENESIS_FINALIZED_STATE,
  LEGACY_GATEWAY_MIN_GAS_LIMIT,
  LOCAL_STACK_GATEWAY_CONFIG,
  decodeForcedTransactionAdded,
  deployAddressFilterArtifact,
  deployArtifactProxy,
  deployLegacyForcedTransactionGateway,
  deployV9ForcedTransactionGateway,
  getAccountsFixture,
  legacyInitData,
  signForcedTransactionData,
  v9InitData,
} from "./helpers";
import LinethRollupV8Artifact from "../../../local-deployments-artifacts/dynamic-artifacts/LinethRollupV8.json";
import LinethRollupV9StubArtifact from "../../../local-deployments-artifacts/dynamic-artifacts/LinethRollupV9Stub.json";
import ValidiumV3StubArtifact from "../../../local-deployments-artifacts/dynamic-artifacts/ValidiumV3Stub.json";
import AddressFilterArtifact from "../../../local-deployments-artifacts/static-artifacts/AddressFilter.json";
import ForcedTransactionGatewayArtifact from "../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGateway.json";
import LegacyForcedTransactionGatewayArtifact from "../../../local-deployments-artifacts/static-artifacts/ForcedTransactionGatewayMimc.json";
import { buildEip1559Transaction, buildForcedTransaction, expectRevertWithCustomError } from "../common/helpers";

const legacyGatewayInterface = new Interface(LegacyForcedTransactionGatewayArtifact.abi);
const v9GatewayInterface = new Interface(ForcedTransactionGatewayArtifact.abi);

describe("ForcedTransactionGateway version conformance (deployed artifacts)", () => {
  let admin: SignerWithAddress;
  let securityCouncil: SignerWithAddress;
  let operator: SignerWithAddress;
  const l2Wallet = new Wallet(ethers.id("forced-transaction-l2-signer"));

  before(async () => {
    ({ admin, securityCouncil, operator } = await loadFixture(getAccountsFixture));
  });

  async function grantGatewayRole(rollup: ArtifactContract, gateway: ArtifactContract) {
    await (rollup.connect(securityCouncil) as ArtifactContract).grantRole(
      FORCED_TRANSACTION_SENDER_ROLE,
      await gateway.getAddress(),
    );
  }

  async function forcedTransactionFee(rollup: ArtifactContract): Promise<bigint> {
    // V8 returns 5 values from a zero-argument call (finalized state hash first); V9 authenticates the supplied last
    // finalized state and returns 4 values.
    const inputs = rollup.interface.getFunction("getRequiredForcedTransactionFields")!.inputs;
    if (inputs.length === 0) {
      return (await rollup.getRequiredForcedTransactionFields())[4];
    }
    const { timestamp, messageNumber, forcedTransactionNumber } = GENESIS_FINALIZED_STATE;
    return (await rollup.getRequiredForcedTransactionFields(timestamp, messageNumber, forcedTransactionNumber))[3];
  }

  async function deployV8Fixture() {
    const addressFilter = await deployAddressFilterArtifact(admin, securityCouncil.address);
    const { proxy: rollup, proxyAddress } = await deployArtifactProxy(
      LinethRollupV8Artifact as { abi: InterfaceAbi; bytecode: string },
      (verifier) => [
        legacyInitData(verifier, operator.address, securityCouncil.address, addressFilter),
        operator.address,
        Wallet.createRandom().address,
      ],
      admin,
    );
    const gateway = await deployLegacyForcedTransactionGateway(
      admin,
      proxyAddress,
      securityCouncil.address,
      addressFilter,
    );
    await grantGatewayRole(rollup, gateway);
    return { rollup, gateway };
  }

  async function deployV9Fixture() {
    const addressFilter = await deployAddressFilterArtifact(admin, securityCouncil.address);
    const { proxy: rollup, proxyAddress } = await deployArtifactProxy(
      LinethRollupV9StubArtifact as { abi: InterfaceAbi; bytecode: string },
      (verifier) => [
        v9InitData(verifier, operator.address, securityCouncil.address, addressFilter),
        operator.address,
        Wallet.createRandom().address,
      ],
      admin,
    );
    const gateway = await deployV9ForcedTransactionGateway(admin, proxyAddress, securityCouncil.address, addressFilter);
    await grantGatewayRole(rollup, gateway);
    return { rollup, gateway };
  }

  it("The two gateway versions have different submitForcedTransaction selectors", () => {
    expect(legacyGatewayInterface.getFunction("submitForcedTransaction")!.selector).to.not.equal(
      v9GatewayInterface.getFunction("submitForcedTransaction")!.selector,
    );
  });

  describe("V8 fresh deploy: LinethRollupV8 + legacy gateway", () => {
    it("Deploys LinethRollup 8.0 with a gateway that has no configurable gas floor", async () => {
      const { rollup, gateway } = await loadFixture(deployV8Fixture);
      expect(await rollup.CONTRACT_VERSION()).to.equal("8.0");
      expect(legacyGatewayInterface.getFunction("MIN_GAS_LIMIT")).to.equal(null);
      expect(await gateway.MAX_GAS_LIMIT()).to.equal(LOCAL_STACK_GATEWAY_CONFIG.maxGasLimit);
      expect(await gateway.LINEA_ROLLUP()).to.equal(await rollup.getAddress());
    });

    it("Accepts the 11-field transaction struct (with access list) at the fixed 21000 gas floor", async () => {
      const { rollup, gateway } = await loadFixture(deployV8Fixture);
      const data = await signForcedTransactionData(l2Wallet, { gasLimit: LEGACY_GATEWAY_MIN_GAS_LIMIT });

      const tx = await gateway.submitForcedTransaction(buildEip1559Transaction(data), LEGACY_GENESIS_FINALIZED_STATE, {
        value: await forcedTransactionFee(rollup),
      });

      const [added] = await decodeForcedTransactionAdded(tx, rollup);
      expect(added.args.forcedTransactionNumber).to.equal(1n);
      expect(added.args.from).to.equal(l2Wallet.address);
      expect(ethers.keccak256(added.args.rlpEncodedSignedTransaction)).to.equal(data.hash);
    });

    it("Rejects a gas limit below the fixed 21000 floor", async () => {
      const { rollup, gateway } = await loadFixture(deployV8Fixture);
      const data = await signForcedTransactionData(l2Wallet, { gasLimit: LEGACY_GATEWAY_MIN_GAS_LIMIT - 1n });

      await expectRevertWithCustomError(
        gateway,
        gateway.submitForcedTransaction(buildEip1559Transaction(data), LEGACY_GENESIS_FINALIZED_STATE, {
          value: await forcedTransactionFee(rollup),
        }),
        "GasLimitTooLow",
      );
    });

    it("Rejects the V9 10-field transaction struct", async () => {
      const { rollup, gateway } = await loadFixture(deployV8Fixture);
      const data = await signForcedTransactionData(l2Wallet, { gasLimit: LEGACY_GATEWAY_MIN_GAS_LIMIT });

      await expect(
        admin.sendTransaction({
          to: await gateway.getAddress(),
          data: v9GatewayInterface.encodeFunctionData("submitForcedTransaction", [
            buildForcedTransaction(data),
            GENESIS_FINALIZED_STATE,
          ]),
          value: await forcedTransactionFee(rollup),
        }),
      ).to.be.reverted;
      expect(await rollup.nextForcedTransactionNumber()).to.equal(1n);
    });
  });

  describe("V9 fresh deploy: LinethRollupV9Stub + gateway", () => {
    it("Deploys LinethRollup 9.0 with the deployment-configured gas floor", async () => {
      const { rollup, gateway } = await loadFixture(deployV9Fixture);
      expect(await rollup.CONTRACT_VERSION()).to.equal("9.0");
      expect(await gateway.MIN_GAS_LIMIT()).to.equal(LOCAL_STACK_GATEWAY_CONFIG.minGasLimit);
      expect(await gateway.MAX_GAS_LIMIT()).to.equal(LOCAL_STACK_GATEWAY_CONFIG.maxGasLimit);
      expect(await gateway.MAX_INPUT_LENGTH_LIMIT()).to.equal(LOCAL_STACK_GATEWAY_CONFIG.maxInputLength);
      expect(await gateway.LINEA_ROLLUP()).to.equal(await rollup.getAddress());
    });

    it("Accepts the 10-field transaction struct at the configured gas floor with the largest input", async () => {
      const { rollup, gateway } = await loadFixture(deployV9Fixture);
      const data = await signForcedTransactionData(l2Wallet, {
        gasLimit: LOCAL_STACK_GATEWAY_CONFIG.minGasLimit,
        data: ethers.hexlify(ethers.randomBytes(Number(LOCAL_STACK_GATEWAY_CONFIG.maxInputLength))),
      });

      const tx = await gateway.submitForcedTransaction(buildForcedTransaction(data), GENESIS_FINALIZED_STATE, {
        value: await forcedTransactionFee(rollup),
      });

      const [added] = await decodeForcedTransactionAdded(tx, rollup);
      expect(added.args.forcedTransactionNumber).to.equal(1n);
      expect(added.args.from).to.equal(l2Wallet.address);
      expect(ethers.keccak256(added.args.rlpEncodedSignedTransaction)).to.equal(data.hash);
    });

    it("Rejects a gas limit below the configured floor", async () => {
      const { rollup, gateway } = await loadFixture(deployV9Fixture);
      const data = await signForcedTransactionData(l2Wallet, {
        gasLimit: LOCAL_STACK_GATEWAY_CONFIG.minGasLimit - 1n,
      });

      await expectRevertWithCustomError(
        gateway,
        gateway.submitForcedTransaction(buildForcedTransaction(data), GENESIS_FINALIZED_STATE, {
          value: await forcedTransactionFee(rollup),
        }),
        "GasLimitTooLow",
      );
    });

    it("Rejects the V8 11-field transaction struct", async () => {
      const { rollup, gateway } = await loadFixture(deployV9Fixture);
      const data = await signForcedTransactionData(l2Wallet);

      await expect(
        admin.sendTransaction({
          to: await gateway.getAddress(),
          data: legacyGatewayInterface.encodeFunctionData("submitForcedTransaction", [
            buildEip1559Transaction(data),
            LEGACY_GENESIS_FINALIZED_STATE,
          ]),
          value: await forcedTransactionFee(rollup),
        }),
      ).to.be.reverted;
      expect(await rollup.nextForcedTransactionNumber()).to.equal(1n);
    });
  });

  describe("V9 artifacts match the compiled source", () => {
    const cases: [string, { abi: unknown }][] = [
      ["ForcedTransactionGateway", ForcedTransactionGatewayArtifact],
      ["AddressFilter", AddressFilterArtifact],
      ["LinethRollupV9Stub", LinethRollupV9StubArtifact],
      ["ValidiumV3Stub", ValidiumV3StubArtifact],
    ];

    for (const [contractName, localArtifact] of cases) {
      it(`${contractName} local deployment artifact has the compiled ABI`, async () => {
        const compiled = await artifacts.readArtifact(contractName);
        expect(localArtifact.abi).to.deep.equal(compiled.abi);
      });
    }
  });
});
