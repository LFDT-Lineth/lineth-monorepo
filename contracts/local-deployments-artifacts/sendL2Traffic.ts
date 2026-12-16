/*
 * Sends a 1 wei self-transfer on the local L2 every few seconds until it is stopped, so that blocks keep coming on a
 * stack whose Maru does not produce empty blocks. FOR LOCAL DEV ONLY.
 *
 * A failed send, as while the sequencer restarts, is retried with the nonce read again from the node.
 */
import * as dotenv from "dotenv";
import { ethers } from "ethers";

import { getRequiredEnvVar } from "../common/helpers/environment";

dotenv.config();

const INTERVAL_MS = 3_000;
const SELF_TRANSFER_GAS_LIMIT = 21_000n;

const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

async function main() {
  const provider = new ethers.JsonRpcProvider(getRequiredEnvVar("L2_RPC_URL"));
  const wallet = new ethers.Wallet(getRequiredEnvVar("L2_TRAFFIC_PRIVATE_KEY"), provider);
  console.log(`Sending an L2 transaction from ${wallet.address} every ${INTERVAL_MS / 1000}s`);

  let nonce: number | undefined;
  for (;;) {
    try {
      nonce ??= await provider.getTransactionCount(wallet.address, "pending");
      const { gasPrice } = await provider.getFeeData();
      await wallet.sendTransaction({
        to: wallet.address,
        value: 1n,
        type: 0,
        nonce,
        gasPrice,
        gasLimit: SELF_TRANSFER_GAS_LIMIT,
      });
      nonce++;
    } catch (error) {
      console.log(`L2 transaction failed, retrying: ${(error as Error).message}`);
      nonce = undefined;
    }
    await sleep(INTERVAL_MS);
  }
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
