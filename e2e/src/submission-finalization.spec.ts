import { describe, expect, it } from "@jest/globals";

import { getLinethRollupDataEventNames, LINETH_ROLLUP_DATA_EVENTS_ABI } from "./common/test-helpers/lineth-rollup";
import { waitForEvents, awaitUntil, getBlockByNumberOrBlockTag } from "./common/utils";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";

const context = createTestContext();
const { dataSubmitted, dataFinalized } = getLinethRollupDataEventNames(context);
const finalizationTimeoutMs = context.finalizationTimeoutMs(2 * 60 * 1000);

describe("Submission and finalization test suite", () => {
  describe("LinethRollup", () => {
    it.concurrent(
      "Check L1 data submission and finalization",
      async () => {
        const linethRollup = context.l1Contracts.linethRollup(context.l1PublicClient());
        const l1PublicClient = context.l1PublicClient();
        const currentL2BlockNumber = await linethRollup.read.currentL2BlockNumber();

        logger.debug(`Waiting for ${dataSubmitted} used to finalize with proof...`);
        const [dataSubmittedEvent] = await waitForEvents(l1PublicClient, {
          abi: LINETH_ROLLUP_DATA_EVENTS_ABI,
          address: linethRollup.address,
          eventName: dataSubmitted,
          fromBlock: 0n,
          toBlock: "latest",
          pollingIntervalMs: 1_000,
          strict: true,
          timeoutMs: finalizationTimeoutMs,
        });

        expect(dataSubmittedEvent).toBeDefined();

        logger.debug(`Waiting for ${dataFinalized} event with proof...`);
        const [dataFinalizedEvent] = await waitForEvents(l1PublicClient, {
          abi: LINETH_ROLLUP_DATA_EVENTS_ABI,
          address: linethRollup.address,
          eventName: dataFinalized,
          fromBlock: 0n,
          toBlock: "latest",
          args: {
            startBlockNumber: currentL2BlockNumber + 1n,
          },
          pollingIntervalMs: 1_000,
          strict: true,
          timeoutMs: finalizationTimeoutMs,
        });

        expect(dataFinalizedEvent).toBeDefined();

        const lastBlockFinalized = await linethRollup.read.currentL2BlockNumber();
        expect(lastBlockFinalized).toBeGreaterThanOrEqual(dataFinalizedEvent.args.endBlockNumber);

        if (dataFinalizedEvent.eventName === "DataFinalizedV4") {
          // V9 finalizes L2 block hashes, chained from the last finalized one.
          const { endBlockNumber, parentBlockHash, finalBlockHash } = dataFinalizedEvent.args;
          const l2PublicClient = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
          const [storedBlockHash, parentBlock, endBlock] = await Promise.all([
            context.l1Contracts.linethRollupV9(l1PublicClient).read.blockHashes([endBlockNumber]),
            l2PublicClient.getBlock({ blockNumber: currentL2BlockNumber }),
            l2PublicClient.getBlock({ blockNumber: endBlockNumber }),
          ]);
          expect(storedBlockHash).toEqual(finalBlockHash);
          expect(parentBlockHash).toEqual(parentBlock.hash);
          expect(finalBlockHash).toEqual(endBlock.hash);
        } else {
          const newStateRootHash = await linethRollup.read.stateRootHashes([dataFinalizedEvent.args.endBlockNumber]);
          expect(newStateRootHash).toEqual(dataFinalizedEvent.args.finalStateRootHash);
        }

        logger.debug(`Finalization with proof done. lastFinalizedBlockNumber=${lastBlockFinalized}`);
      },
      // A submission, then its finalization.
      2 * finalizationTimeoutMs + 10_000,
    );

    it.concurrent(
      "Check L2 safe/finalized tag update on sequencer",
      async () => {
        const sequencerClient = context.l2PublicClient({ type: L2RpcEndpoint.Sequencer });
        if (!context.isLocal()) {
          logger.warn('Skipped the "Check L2 safe/finalized tag update on sequencer" test');
          return;
        }

        const lastFinalizedL2BlockNumberOnL1 = 0;
        logger.debug(`lastFinalizedL2BlockNumberOnL1=${lastFinalizedL2BlockNumberOnL1}`);

        const { safeL2BlockNumber, finalizedL2BlockNumber } = await awaitUntil(
          async () => {
            const currentSafeL2BlockNumber = (await getBlockByNumberOrBlockTag(sequencerClient, { blockTag: "safe" }))
              ?.number;
            const currentFinalizedL2BlockNumber = (
              await getBlockByNumberOrBlockTag(sequencerClient, { blockTag: "finalized" })
            )?.number;

            const safe = currentSafeL2BlockNumber ? parseInt(currentSafeL2BlockNumber.toString()) : -1;
            const finalized = currentFinalizedL2BlockNumber ? parseInt(currentFinalizedL2BlockNumber.toString()) : -1;

            return { safeL2BlockNumber: safe, finalizedL2BlockNumber: finalized };
          },
          ({ safeL2BlockNumber, finalizedL2BlockNumber }) =>
            safeL2BlockNumber >= lastFinalizedL2BlockNumberOnL1 &&
            finalizedL2BlockNumber >= lastFinalizedL2BlockNumberOnL1,
          { pollingIntervalMs: 1_000, timeoutMs: 140_000 },
        );

        logger.debug(`safeL2BlockNumber=${safeL2BlockNumber} finalizedL2BlockNumber=${finalizedL2BlockNumber}`);

        expect(safeL2BlockNumber).toBeGreaterThanOrEqual(lastFinalizedL2BlockNumberOnL1);
        expect(finalizedL2BlockNumber).toBeGreaterThanOrEqual(lastFinalizedL2BlockNumberOnL1);

        logger.debug("L2 safe/finalized tag update on sequencer done.");
      },
      150_000,
    );

    it.concurrent(
      "Check latest L2 block number has been finalized on L1",
      async () => {
        const sequencerClient = context.l2PublicClient({ type: L2RpcEndpoint.Sequencer });
        if (!context.isLocal() || process.env.PARTIAL_PROVER != "true") {
          logger.warn('Skipped the "Check latest L2 block number has been finalized on L1" test');
          return;
        }

        const latestL2BlockNumber = (await getBlockByNumberOrBlockTag(sequencerClient, { blockTag: "latest" }))?.number;
        const targetL2BlockNumnber = latestL2BlockNumber ? parseInt(latestL2BlockNumber.toString()) : -1;
        logger.debug(`targetL2BlockNumnber=${targetL2BlockNumnber}`);

        const { finalizedL2BlockNumber } = await awaitUntil(
          async () => {
            const currentFinalizedL2BlockNumber = (
              await getBlockByNumberOrBlockTag(sequencerClient, { blockTag: "finalized" })
            )?.number;

            const finalized = currentFinalizedL2BlockNumber ? parseInt(currentFinalizedL2BlockNumber.toString()) : -1;

            return { finalizedL2BlockNumber: finalized };
          },
          ({ finalizedL2BlockNumber }) => finalizedL2BlockNumber >= targetL2BlockNumnber,
          { pollingIntervalMs: 1_000, timeoutMs: 1800_000 },
        );

        logger.debug(`finalizedL2BlockNumber=${finalizedL2BlockNumber}`);

        expect(finalizedL2BlockNumber).toBeGreaterThanOrEqual(targetL2BlockNumnber);

        logger.debug(`The target L2 block number ${targetL2BlockNumnber} has been finalized on L1`);
      },
      1800_000,
    );
  });
});
