import { describe, expect, it } from "@jest/globals";
import { readFileSync } from "node:fs";
import path from "node:path";
import { keccak256 } from "viem";

import {
  BATCH_STATUS_PROVEN,
  queryCoordinatorDb,
  readProverFile,
  readdirIfExists,
  retryUnlessProverFailed,
  throwOnProverFailure,
  type Pipeline,
} from "./common/riscv";
import { awaitUntil, estimateLineaGas, sendTransactionWithRetry } from "./common/utils";
import { L2RpcEndpoint } from "./config/clients/l2-client";
import { createTestContext } from "./config/setup";

import type { Hex } from "viem";

const context = createTestContext();
// Transactions go through the RPC node, as users send them.
const client = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
const linethRollup = context.l1Contracts.linethRollup(context.l1PublicClient());

const PIPELINES: Pipeline[] = ["execution", "rollup", "aggregation"];

// The genesis that `make start-env-with-riscv-transition` generates, as the local test config reads it: Amsterdam,
// proven by RISC-V, starts at the cutover.
const genesisPath =
  process.env.LOCAL_L2_GENESIS ??
  path.resolve(__dirname, "../..", "docker/config/l2-genesis-initialization", "genesis-besu.json");
const cutoverTimestamp = BigInt(JSON.parse(readFileSync(genesisPath, "utf8")).config.amsterdamTime);

// Pre-RISC-V proofs, aggregation and L1 finalization of the last pre-RISC-V block, then RISC-V proving, the blob and
// rollup deadlines (conflation.rollup in coordinator-config-riscv-transition.toml) and rollup aggregation.
const finalizationTimeoutMs = 10 * 60_000;
const riscvTimeoutMs = 15 * 60_000;

type Range = { startBlockNumber: number; endBlockNumber: number };

async function cutoverBlockNumber(): Promise<bigint> {
  // The first block at or after the cutover timestamp.
  const head = await client.getBlock();
  expect(head.timestamp).toBeGreaterThanOrEqual(cutoverTimestamp);
  let low = 0n;
  let high = head.number;
  while (low < high) {
    const mid = (low + high) / 2n;
    if ((await client.getBlock({ blockNumber: mid })).timestamp >= cutoverTimestamp) high = mid;
    else low = mid + 1n;
  }
  return high;
}

async function queryRanges(sql: string): Promise<Range[]> {
  return (await queryCoordinatorDb(sql)).map(([startBlockNumber, endBlockNumber]) => ({
    startBlockNumber,
    endBlockNumber,
  }));
}

function expectContiguousFrom(ranges: Range[], startBlockNumber: number) {
  expect(ranges[0].startBlockNumber).toBe(startBlockNumber);
  ranges.forEach((range, index) => {
    if (index > 0) expect(range.startBlockNumber).toBe(ranges[index - 1].endBlockNumber + 1);
  });
}

async function expectProofResponse(pipeline: Pipeline, range: Range, method: string) {
  const prefix = `${range.startBlockNumber}-${range.endBlockNumber}-`;
  const archived = (await readdirIfExists(pipeline, "requests-done")).find(
    (name) => name.startsWith(prefix) && name.endsWith(`${method}.json.success`),
  );
  if (!archived) throw new Error(`No proven ${pipeline} request for blocks ${prefix.slice(0, -1)}`);
  const response = JSON.parse(await readProverFile(pipeline, "responses", archived.replace(/\.success$/, "")));
  expect(response).not.toHaveProperty("error");
  expect(response.startBlockNumber).toBe(range.startBlockNumber);
}

describe("Pre-RISC-V to RISC-V transition", () => {
  let cutover: bigint;
  let riscvTransferBlockNumber: bigint;

  it(
    "reaches the cutover after the L2 contracts are deployed",
    async () => {
      const waitMs = Math.max(0, Number(cutoverTimestamp) * 1000 - Date.now());
      await awaitUntil(
        () => client.getBlock(),
        (head) => head.timestamp >= cutoverTimestamp,
        { timeoutMs: waitMs + 2 * 60_000, pollingIntervalMs: 2_000 },
      );
      cutover = await cutoverBlockNumber();

      // A stack slower to start than the cutover delay would run everything on RISC-V.
      const [deployment] = await client.getLogs({
        address: context.l2Contracts.l2MessageService(client).address,
        fromBlock: 0n,
        toBlock: cutover,
      });
      expect(deployment).toBeDefined();
      expect(deployment.blockNumber).toBeLessThan(cutover);
    },
    10 * 60_000,
  );

  it(
    "seals the last pre-RISC-V batch before the cutover block and finalizes it on L1",
    async () => {
      const lastPreRiscvBlock = cutover - 1n;
      await awaitUntil(
        () => linethRollup.read.currentL2BlockNumber(),
        (finalized) => finalized >= lastPreRiscvBlock,
        { timeoutMs: finalizationTimeoutMs, pollingIntervalMs: 5_000 },
      );
      // RISC-V blocks are not finalized on L1 yet.
      expect(await linethRollup.read.currentL2BlockNumber()).toBe(lastPreRiscvBlock);

      const [[spanning]] = await queryCoordinatorDb(
        `SELECT count(*) FROM batches WHERE start_block_number < ${cutover} AND end_block_number >= ${cutover}`,
      );
      expect(spanning).toBe(0);
    },
    finalizationTimeoutMs + 60_000,
  );

  it(
    "proves RISC-V blocks with prover-ray from the cutover block",
    async () => {
      const [account] = await context.getL2AccountManager().generateAccounts(1);
      const wallet = context.l2WalletClient({ account });
      const to = account.address;
      const estimate = await estimateLineaGas(client, { account, to, value: 1n });
      const { receipt } = await sendTransactionWithRetry(client, (fees) =>
        wallet.sendTransaction({ to, value: 1n, ...estimate, ...fees }),
      );
      expect(receipt.status).toBe("success");
      expect(receipt.blockNumber).toBeGreaterThanOrEqual(cutover);
      riscvTransferBlockNumber = receipt.blockNumber;

      const archived = await awaitUntil(
        async () => {
          await throwOnProverFailure(PIPELINES);
          return (await readdirIfExists("execution", "requests-done")).find((name) => {
            const match = /^(\d+)-(\d+)-.*getZkL2ExecutionProof\.json\.success$/.exec(name);
            return match !== null && BigInt(match[1]) <= receipt.blockNumber && BigInt(match[2]) >= receipt.blockNumber;
          });
        },
        (name) => name !== undefined,
        { timeoutMs: riscvTimeoutMs, pollingIntervalMs: 2_000, shouldRetry: retryUnlessProverFailed },
      );
      const request = JSON.parse(await readProverFile("execution", "requests-done", archived!));
      expect(request.proofRequest.chainConfig.forkName).toBe("Amsterdam");
      const transactions: Hex[] = request.proofRequest.payloads.flatMap(
        (payload: { statelessInput: { newPayloadRequest: { executionPayload: { transactions: Hex[] } } } }) =>
          payload.statelessInput.newPayloadRequest.executionPayload.transactions,
      );
      expect(transactions.map((tx) => keccak256(tx))).toContain(receipt.transactionHash);

      const { startBlockNumber, endBlockNumber } = request.metadata;
      await awaitUntil(
        () =>
          queryCoordinatorDb(
            `SELECT status FROM batches WHERE start_block_number = ${startBlockNumber} AND end_block_number = ${endBlockNumber}`,
          ),
        (rows) => rows[0]?.[0] === BATCH_STATUS_PROVEN,
        { pollingIntervalMs: 1_000 },
      );

      // prover-ray proves no pre-RISC-V block.
      const firstRequestedBlock = Math.min(
        ...(await readdirIfExists("execution", "requests-done")).map((name) => Number(name.split("-")[0])),
      );
      expect(firstRequestedBlock).toBe(Number(cutover));
    },
    riscvTimeoutMs + 60_000,
  );

  it(
    "chains RISC-V rollups and their aggregations from the cutover block",
    async () => {
      const rollupsSql = "SELECT start_block_number, end_block_number FROM riscv_rollups ORDER BY start_block_number";
      const rollups = await awaitUntil(
        async () => {
          await throwOnProverFailure(PIPELINES);
          return queryRanges(rollupsSql);
        },
        (rows) => (rows.at(-1)?.endBlockNumber ?? 0) >= Number(riscvTransferBlockNumber),
        { timeoutMs: riscvTimeoutMs, pollingIntervalMs: 2_000, shouldRetry: retryUnlessProverFailed },
      );
      expectContiguousFrom(rollups, Number(cutover));
      for (const rollup of rollups) {
        await expectProofResponse("rollup", rollup, "getZkRollupProofV1");
      }

      // Pre-RISC-V and RISC-V aggregations share the table: the RISC-V ones start at the cutover block.
      const aggregationsSql = `SELECT start_block_number, end_block_number FROM aggregations
        WHERE start_block_number >= ${cutover} AND aggregation_proof IS NOT NULL ORDER BY start_block_number`;
      const aggregations = await awaitUntil(
        async () => {
          await throwOnProverFailure(PIPELINES);
          return queryRanges(aggregationsSql);
        },
        (rows) => rows.length > 0,
        { timeoutMs: riscvTimeoutMs, pollingIntervalMs: 2_000, shouldRetry: retryUnlessProverFailed },
      );
      expectContiguousFrom(aggregations, Number(cutover));
      // Aggregations are of whole rollups.
      const rollupEnds = (await queryRanges(rollupsSql)).map((rollup) => rollup.endBlockNumber);
      for (const aggregation of aggregations) {
        expect(rollupEnds).toContain(aggregation.endBlockNumber);
        await expectProofResponse("aggregation", aggregation, "getZkRollupAggregationProofV1");
      }

      await throwOnProverFailure(PIPELINES);
    },
    2 * riscvTimeoutMs + 60_000,
  );
});
