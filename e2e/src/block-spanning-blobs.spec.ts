import { describe, expect, it } from "@jest/globals";
import { randomBytes } from "crypto";
import { Hash, Hex, keccak256, toHex } from "viem";

import { BLOB_PAYLOAD_CAPACITY, TRANSACTION_CALLDATA_LIMIT } from "./common/constants";
import {
  awaitUntil,
  estimateLineaGas,
  generateRandomUUIDv4,
  getRawTransactionHex,
  pollForBlockNumber,
} from "./common/utils";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";

const context = createTestContext();
const l2AccountManager = context.getL2AccountManager();

// linea_sendBundle on the RPC node runs each tx through the pool validator, so a tx cannot carry more calldata than
// TRANSACTION_CALLDATA_LIMIT. Several txs, forced into one block by the bundle, add up past one blob instead.
const BUNDLE_TX_CALLDATA_BYTES = TRANSACTION_CALLDATA_LIMIT - 1_000;
const BUNDLE_TX_COUNT = 5;
const BUNDLE_CALLDATA_BYTES = BUNDLE_TX_COUNT * BUNDLE_TX_CALLDATA_BYTES;

const BLOCKS_AHEAD_OF_HEAD = 5n;
const L1_FINALIZATION_TIMEOUT_MS = 8 * 60 * 1000;

/**
 * A block that does not fit in a single blob only exists if the sequencer lets it: its
 * `plugin-linea-blob-size-limit` must be above BUNDLE_CALLDATA_BYTES plus the block overhead. Under that limit the
 * bundle is rejected as a whole (BLOCK_COMPRESSED_SIZE_OVERFLOW) and its txs never get a receipt.
 *
 * RISC-V stack only: blob spanning is a feature of its DA codec and of LinethRollup V9. The zkEVM coordinator cannot
 * place a block bigger than a blob, and the tracer limits would reject this much calldata anyway.
 */
describe("Block spanning several blobs test suite", () => {
  const l2PublicClient = context.l2PublicClient();
  const lineaSendBundleClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });

  it(
    "Should include, and finalize on L1, a block that is too large to fit into a single blob",
    async () => {
      if (!context.isLocal()) {
        logger.warn('Skipped the "block too large to fit into a single blob" test');
        return;
      }

      // Guards the test itself: with a smaller bundle the block would fit in one blob and prove nothing.
      expect(BUNDLE_CALLDATA_BYTES).toBeGreaterThan(BLOB_PAYLOAD_CAPACITY);

      const senderAccount = await l2AccountManager.generateAccount();
      const recipientAccount = await l2AccountManager.generateAccount(0n);

      let senderNonce = await l2PublicClient.getTransactionCount({ address: senderAccount.address });
      const txs: Hex[] = [];
      const txHashes: Hash[] = [];

      for (let i = 0; i < BUNDLE_TX_COUNT; i++) {
        // Random bytes do not compress, so every calldata byte also costs one byte of blob space. toHex over a hex
        // string would not do: it halves the entropy per byte and the block would compress to about half.
        const data = toHex(randomBytes(BUNDLE_TX_CALLDATA_BYTES));

        const fees = await estimateLineaGas(lineaSendBundleClient, {
          account: senderAccount,
          to: recipientAccount.address,
          data,
        });

        const txRequest = await lineaSendBundleClient.prepareTransactionRequest({
          type: "eip1559",
          account: senderAccount,
          to: recipientAccount.address,
          data,
          nonce: senderNonce++,
          ...fees,
        });

        const rawTx = await getRawTransactionHex(l2PublicClient, txRequest);
        txs.push(rawTx);
        txHashes.push(keccak256(rawTx));
      }

      const targetBlockNumber = (await l2PublicClient.getBlockNumber()) + BLOCKS_AHEAD_OF_HEAD;

      const { bundleHash } = await lineaSendBundleClient.lineaSendBundle({
        txs,
        replacementUUID: generateRandomUUIDv4(),
        blockNumber: toHex(targetBlockNumber),
      });
      logger.debug(
        `Bundle sent. bundleHash=${bundleHash} txCount=${BUNDLE_TX_COUNT} calldataBytes=${BUNDLE_CALLDATA_BYTES} targetBlockNumber=${targetBlockNumber}`,
      );

      expect(await pollForBlockNumber(l2PublicClient, targetBlockNumber)).toBeTruthy();

      const receipts = await Promise.all(
        txHashes.map((hash) =>
          l2PublicClient.waitForTransactionReceipt({ hash, timeout: 30_000 }).catch((error: unknown) => {
            throw new Error(
              `Bundled tx ${hash} was not included. Is the sequencer plugin-linea-blob-size-limit above ` +
                `${BUNDLE_CALLDATA_BYTES} bytes? cause=${error instanceof Error ? error.message : String(error)}`,
            );
          }),
        ),
      );

      // A bundle is all or nothing and sits in a single block.
      const blockNumbers = new Set(receipts.map((receipt) => receipt.blockNumber));
      expect(receipts.every((receipt) => receipt.status === "success")).toBeTruthy();
      expect(blockNumbers.size).toStrictEqual(1);
      const [blockNumber] = blockNumbers;

      const block = await l2PublicClient.getBlock({ blockNumber });
      logger.debug(`Large block included. blockNumber=${blockNumber} blockSize=${block.size}`);

      // The RLP of the block is what the coordinator compresses into blobs, and random calldata does not shrink.
      expect(block.size).toBeGreaterThan(BigInt(BLOB_PAYLOAD_CAPACITY));
      expect(block.transactions).toEqual(expect.arrayContaining(txHashes));

      // The block only reaches L1 if the coordinator cuts it over several blobs and the guests prove it.
      const linethRollup = context.l1Contracts.linethRollup(context.l1PublicClient());
      const finalizedL2BlockNumber = await awaitUntil(
        () => linethRollup.read.currentL2BlockNumber(),
        (currentL2BlockNumber) => currentL2BlockNumber >= blockNumber,
        { pollingIntervalMs: 2_000, timeoutMs: L1_FINALIZATION_TIMEOUT_MS },
      );

      logger.debug(
        `Large block finalized on L1. blockNumber=${blockNumber} finalizedL2BlockNumber=${finalizedL2BlockNumber}`,
      );
      expect(finalizedL2BlockNumber).toBeGreaterThanOrEqual(blockNumber);
    },
    L1_FINALIZATION_TIMEOUT_MS + 2 * 60 * 1000,
  );
});
