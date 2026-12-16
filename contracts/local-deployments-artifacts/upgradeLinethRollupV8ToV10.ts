/*
 * Upgrades a local LinethRollup V8 proxy in place to the blob-spanning implementation (ABI 9.0), as production
 * moves from the zkEVM to the RISC-V prover. FOR LOCAL DEV ONLY.
 *
 * With CUTOVER_TIMESTAMP set, it first waits until L1 has finalized the last L2 block before the RISC-V cutover: the
 * V8 finalized shnarf it migrates must be the one of that block, and the zkEVM path cannot submit to the upgraded
 * contract. Then it runs upgradeAndCall with reinitializeLineaRollupV10() and allows the program keys of the RISC-V
 * guests in GUEST_PROGRAM_IDS. With CUTOVER_TIMESTAMP set, it then waits until L1 finalizes the first RISC-V block.
 * It skips each step that is already done, so it can be run again.
 */
import * as dotenv from "dotenv";
import { ethers } from "ethers";

import { abi as LinethRollupV9Abi, bytecode as LinethRollupV9Bytecode } from "./dynamic-artifacts/LinethRollupV9.json";
import { abi as ProxyAdminAbi } from "./static-artifacts/ProxyAdmin.json";
import { SET_PROGRAM_KEY_ROLE } from "../common/constants";
import { deployContractFromArtifacts } from "../common/helpers/deployments";
import { getRequiredEnvVar } from "../common/helpers/environment";
import { resolveOneModelFeeOverrides } from "../common/helpers/feeOverrides";

dotenv.config();

// EIP-1967 admin slot: bytes32(uint256(keccak256("eip1967.proxy.admin")) - 1).
const EIP1967_ADMIN_SLOT = "0xb53127684a568b3173ae13b9f8a6016e243e63b6e8ee1178d6a717850b5d6103";
const UPGRADED_CONTRACT_VERSION = "9.0";
const POLLING_INTERVAL_MS = 2_000;
// The KoalaBear modulus, 2^31 - 2^24 + 1.
const KOALABEAR_MODULUS = 0x7f000001;

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

/**
 * The program VK the dev-zkvm and dev-partial provers report for a guest, as prover-ray's devProgramVK derives it:
 * the guest's Program ID, each 4-byte big-endian limb reduced modulo the KoalaBear modulus.
 */
function devProgramVk(programId: string): string {
  const id = ethers.getBytes(programId);
  const vk = new Uint8Array(32);
  const view = new DataView(vk.buffer);
  for (let i = 0; i < 8; i++) {
    view.setUint32(4 * i, new DataView(id.buffer, id.byteOffset + 4 * i, 4).getUint32(0) % KOALABEAR_MODULUS);
  }
  return ethers.hexlify(vk);
}

async function lastL2BlockBefore(l2Provider: ethers.JsonRpcProvider, cutoverTimestamp: number): Promise<number> {
  let latest = await l2Provider.getBlock("latest");
  while (latest === null || latest.timestamp < cutoverTimestamp) {
    console.log(`Waiting for an L2 block at or after the cutover timestamp=${cutoverTimestamp}...`);
    await sleep(POLLING_INTERVAL_MS);
    latest = await l2Provider.getBlock("latest");
  }
  let blockNumber = latest.number;
  while (blockNumber > 0) {
    const block = await l2Provider.getBlock(blockNumber - 1);
    if (block === null) {
      throw new Error(`L2 block ${blockNumber - 1} not found`);
    }
    if (block.timestamp < cutoverTimestamp) {
      return block.number;
    }
    blockNumber--;
  }
  throw new Error(`No L2 block before the cutover timestamp=${cutoverTimestamp}`);
}

async function waitForL1Finalization(linethRollup: ethers.Contract, blockNumber: number): Promise<void> {
  for (;;) {
    const finalized = Number(await linethRollup.currentL2BlockNumber());
    if (finalized >= blockNumber) {
      console.log(`L1 finalized L2 block ${finalized}, the last pre-RISC-V block is ${blockNumber}`);
      return;
    }
    console.log(`Waiting for L1 to finalize the last pre-RISC-V L2 block ${blockNumber}: L1 finalized ${finalized}`);
    await sleep(POLLING_INTERVAL_MS);
  }
}

async function waitForFirstRiscvFinalization(linethRollup: ethers.Contract, lastPreRiscvBlock: number): Promise<void> {
  for (;;) {
    const finalized = Number(await linethRollup.currentL2BlockNumber());
    if (finalized > lastPreRiscvBlock) {
      console.log(`L1 finalized L2 block ${finalized}, the first RISC-V finalization: the switch is complete`);
      return;
    }
    console.log(`Waiting for the first RISC-V finalization on L1: L1 finalized ${finalized}`);
    await sleep(POLLING_INTERVAL_MS * 5);
  }
}

async function main() {
  const provider = new ethers.JsonRpcProvider(getRequiredEnvVar("RPC_URL"));
  const deployer = new ethers.Wallet(getRequiredEnvVar("DEPLOYER_PRIVATE_KEY"), provider);
  const securityCouncil = new ethers.Wallet(getRequiredEnvVar("SECURITY_COUNCIL_PRIVATE_KEY"), provider);
  const linethRollupAddress = getRequiredEnvVar("LINETH_ROLLUP_ADDRESS");
  // The local stack proves in a dev mode, where a guest's program VK derives from its Program ID. dev-mock leaves the
  // Program IDs unset or zero and has no VK, and the contract rejects zero keys.
  const programKeys = getRequiredEnvVar("GUEST_PROGRAM_IDS")
    .split(",")
    .map((id) => id.trim())
    .filter((id) => id !== "" && id !== ethers.ZeroHash)
    .map(devProgramVk);
  const cutoverTimestamp = process.env.CUTOVER_TIMESTAMP?.trim() ?? "";

  const linethRollup = new ethers.Contract(linethRollupAddress, LinethRollupV9Abi, provider);

  let lastPreRiscvBlock: number | undefined;
  if (cutoverTimestamp !== "") {
    const l2Provider = new ethers.JsonRpcProvider(getRequiredEnvVar("L2_RPC_URL"));
    lastPreRiscvBlock = await lastL2BlockBefore(l2Provider, Number(cutoverTimestamp));
    await waitForL1Finalization(linethRollup, lastPreRiscvBlock);
  }

  const feeOverrides = await resolveOneModelFeeOverrides(provider, "L1_DEPLOY_GAS_PRICE_WEI");

  const currentVersion: string = await linethRollup.CONTRACT_VERSION();
  if (currentVersion === UPGRADED_CONTRACT_VERSION) {
    console.log(`LinethRollup at ${linethRollupAddress} is already at version ${currentVersion}; skipping upgrade`);
  } else {
    const proxyAdminAddress = ethers.getAddress(
      ethers.dataSlice(await provider.getStorage(linethRollupAddress, EIP1967_ADMIN_SLOT), 12),
    );
    const implementation = await deployContractFromArtifacts(
      "LinethRollupV10Implementation",
      LinethRollupV9Abi,
      LinethRollupV9Bytecode,
      deployer,
      feeOverrides,
    );
    const implementationAddress = await implementation.getAddress();

    console.log(
      `Upgrading LinethRollup at ${linethRollupAddress} from version ${currentVersion} to ` +
        `${implementationAddress} through ProxyAdmin ${proxyAdminAddress}...`,
    );
    const proxyAdmin = new ethers.Contract(proxyAdminAddress, ProxyAdminAbi, deployer);
    const upgradeTx = await proxyAdmin.upgradeAndCall(
      linethRollupAddress,
      implementationAddress,
      linethRollup.interface.encodeFunctionData("reinitializeLineaRollupV10", []),
      feeOverrides,
    );
    await upgradeTx.wait();
    console.log(
      `LinethRollup upgraded to version ${await linethRollup.CONTRACT_VERSION()}, ` +
        `currentDataRollingHash=${await linethRollup.currentDataRollingHash()}`,
    );
  }

  const linethRollupAsCouncil = linethRollup.connect(securityCouncil) as ethers.Contract;
  if (!(await linethRollup.hasRole(SET_PROGRAM_KEY_ROLE, securityCouncil.address))) {
    await (await linethRollupAsCouncil.grantRole(SET_PROGRAM_KEY_ROLE, securityCouncil.address, feeOverrides)).wait();
    console.log(`SET_PROGRAM_KEY_ROLE granted to the security council ${securityCouncil.address}`);
  }
  const missingProgramKeys = [];
  for (const programKey of programKeys) {
    if (!(await linethRollup.programKeys(programKey))) {
      missingProgramKeys.push(programKey);
    }
  }
  if (missingProgramKeys.length > 0) {
    await (await linethRollupAsCouncil.setProgramKeys(missingProgramKeys, feeOverrides)).wait();
  }
  console.log(`Program keys allowed on L1: ${programKeys.join(", ")}`);

  if (lastPreRiscvBlock !== undefined) {
    await waitForFirstRiscvFinalization(linethRollup, lastPreRiscvBlock);
  }
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
