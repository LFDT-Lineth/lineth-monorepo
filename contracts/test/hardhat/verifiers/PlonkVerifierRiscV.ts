import { expect } from "chai";
import { toBeHex, zeroPadValue } from "ethers";
import { ethers } from "hardhat";

import { IPlonkVerifier, PlonkVerifierForDataAggregationRiscV__factory } from "../../../typechain-types";
import { expectEventDirectFromReceiptData, expectRevertWithCustomError } from "../common/helpers";

const RISCV_VERIFIER_NAMES = [
  "PlonkVerifierDevRiscV",
  "PlonkVerifierForDataAggregationRiscV",
  "PlonkVerifierFullRiscV",
];

const COINBASE = "0x8F81e2E3F8b46467523463835F965fFE476E1c9E";
const L2_MESSAGE_SERVICE = "0xe537D669CA013d86EBeF1D64e40fC74CADC91987";

describe("PlonkVerifier RISC-V variants", () => {
  async function deployContract(name: string, params: IPlonkVerifier.ChainConfigurationParameterStruct[]) {
    const factory = await ethers.getContractFactory(name);
    const verifier = await factory.deploy(params);
    await verifier.waitForDeployment();
    return verifier;
  }

  // The four values and order supplied by deploy/01_deploy_PlonkVerifierRiscV.ts.
  const riscvParams = [
    { value: toBeHex(1337, 32), name: "chainId" },
    { value: zeroPadValue(COINBASE, 32).toLowerCase(), name: "coinbase" },
    {
      value: zeroPadValue(L2_MESSAGE_SERVICE, 32).toLowerCase(),
      name: "l2MessageServiceAddress",
    },
    { value: toBeHex(7, 32), name: "baseFee" },
  ];

  for (const name of RISCV_VERIFIER_NAMES) {
    describe(name, () => {
      it("Should revert when no chain configuration has been provided", async () => {
        await expectRevertWithCustomError(
          new PlonkVerifierForDataAggregationRiscV__factory(),
          deployContract(name, []),
          "ChainConfigurationNotProvided",
        );
      });

      it("Should hash the supplied values as 32-byte words in the order given", async () => {
        const verifier = await deployContract(name, riscvParams);
        const receipt = await verifier.deploymentTransaction()?.wait();

        const expectedHash = ethers.keccak256(ethers.concat(riscvParams.map((p) => p.value)));

        expect(await verifier.getChainConfiguration()).to.equal(expectedHash);
        expectEventDirectFromReceiptData(verifier, receipt!, "ChainConfigurationSet", [
          expectedHash,
          riscvParams.map((p) => [p.value, p.name]),
        ]);
      });

      it("Should hash addresses left-padded to 32 bytes, not packed to 20 bytes", async () => {
        const verifier = await deployContract(name, riscvParams);
        const types = ["uint256", "address", "address", "uint256"];
        const values = [1337n, COINBASE, L2_MESSAGE_SERVICE, 7n];

        // Padded layout: 4 x 32 = 128 bytes, identical to abi.encode of the four typed values.
        const paddedHash = ethers.keccak256(ethers.AbiCoder.defaultAbiCoder().encode(types, values));
        // Packed layout: 32 + 20 + 20 + 32 = 104 bytes.
        const packedHash = ethers.solidityPackedKeccak256(types, values);

        expect(await verifier.getChainConfiguration()).to.equal(paddedHash);
        expect(await verifier.getChainConfiguration()).to.not.equal(packedHash);
      });

      it("Should produce a different hash when the order changes", async () => {
        const verifier = await deployContract(name, riscvParams);
        const reordered = await deployContract(name, [...riscvParams].reverse());

        expect(await reordered.getChainConfiguration()).to.not.equal(await verifier.getChainConfiguration());
      });

      it("Should accept any number of parameters", async () => {
        const params = [...riscvParams, { value: toBeHex(42, 32), name: "extra" }];
        const verifier = await deployContract(name, params);

        expect(await verifier.getChainConfiguration()).to.equal(
          ethers.keccak256(ethers.concat(params.map((p) => p.value))),
        );
      });

      it("Should hash a value with its top bit set as a single 32-byte word (no 128-bit split)", async () => {
        const value = toBeHex("0x8900000000000000000000000000000000000000000000000000000000000089", 32);
        const verifier = await deployContract(name, [{ value, name: "highBit" }]);

        expect(await verifier.getChainConfiguration()).to.equal(ethers.keccak256(value));

        const legacySplitHash = ethers.keccak256(
          ethers.concat([
            toBeHex(BigInt(value) >> 128n, 32),
            toBeHex(BigInt(value) & BigInt("0xFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFFF"), 32),
          ]),
        );
        expect(await verifier.getChainConfiguration()).to.not.equal(legacySplitHash);
      });
    });
  }
});
