import { expect } from "@jest/globals";
import { execFile } from "node:child_process";
import { posix } from "node:path";
import { promisify } from "node:util";
import { bytesToHex, hexToBytes, keccak256, stringToHex, zeroHash } from "viem";

import { L2RpcEndpoint } from "../../config/clients/l2-client";
import { TestContext } from "../../config/setup";
import { awaitUntil } from "../utils";

import type { Hex, TransactionReceipt } from "viem";

// prover-ray (root) writes owner-only files, so read them inside its container; the host user can't.
const PROVER_CONTAINER = "prover-ray";
const PIPELINE_DIRS = {
  execution: "/data/prover/riscv/execution",
  rollup: "/data/prover/riscv/rollup",
} as const;
type Pipeline = keyof typeof PIPELINE_DIRS;
const execFileAsync = promisify(execFile);

// Must match the prover-ray config mounted by `make start-env-with-riscv`.
const proverMode = process.env.LINETH_RISCV_PROVER_MODE ?? "dev-zkvm";
export const RISCV_PROOF_TIMEOUT_MS = proverMode === "dev-zkvm" ? 20 * 60_000 : 2 * 60_000;
const BATCH_STATUS_PROVEN = 2;

type ExecutionRequest = {
  guestProgramId: Hex;
  metadata: { startBlockNumber: number; endBlockNumber: number };
  proofRequest: {
    chainConfig: { chainId: number; forkName: string };
    payloads: {
      statelessInput: {
        newPayloadRequest: { executionPayload: { blockNumber: number; blockHash: Hex; transactions: Hex[] } };
        executionWitness: { codes: Hex[] };
      };
    }[];
  };
};

// The KoalaBear modulus, 2^31 - 2^24 + 1.
const KOALABEAR_MODULUS = 0x7f000001;

/**
 * The program VK prover-ray reports for a guest: zero in dev-mock, which runs no guest; in dev-zkvm, the Program ID with
 * each 4-byte big-endian limb reduced modulo KoalaBear, as no real VK is committed.
 */
function expectedProgramVk(guestProgramId: Hex): Hex {
  if (proverMode === "dev-mock") return zeroHash;
  const id = new DataView(hexToBytes(guestProgramId).buffer);
  const vk = new DataView(new ArrayBuffer(32));
  for (let i = 0; i < 8; i++) {
    vk.setUint32(4 * i, id.getUint32(4 * i) % KOALABEAR_MODULUS);
  }
  return bytesToHex(new Uint8Array(vk.buffer));
}

type ProofResponse = {
  proverVersion: string;
  startBlockNumber: number;
  proof: Hex;
  programVk: Hex;
  guestOutput: Hex;
};

// A guest output is keccak256(frame) || frame, with frame = schema id (2 bytes, big-endian) || SSZ(public inputs).
const L2_EXECUTION_OUTPUT_SCHEMA_ID = 0x0003;

// Byte positions of the block fields in the SSZ public inputs of the l2-execution guest output.
const L2_EXECUTION_FIELDS = {
  parentBlockHash: 0,
  endBlockHash: 32,
  endBlockNumber: 64,
  endBlockTimestamp: 72,
  blockCount: 272,
};

// guestOutputFields checks the hash and the schema id of a guest output and returns its block fields.
function guestOutputFields(guestOutput: Hex, schemaId: number, at: typeof L2_EXECUTION_FIELDS) {
  const bytes = hexToBytes(guestOutput);
  const frame = bytes.subarray(32);
  expect(bytesToHex(bytes.subarray(0, 32))).toBe(keccak256(frame));
  expect((frame[0] << 8) | frame[1]).toBe(schemaId);
  const publicInputs = frame.subarray(2);
  const u64 = (pos: number) =>
    Number(new DataView(publicInputs.buffer, publicInputs.byteOffset + pos, 8).getBigUint64(0, true));
  const hash32 = (pos: number) => bytesToHex(publicInputs.subarray(pos, pos + 32));
  return {
    parentBlockHash: hash32(at.parentBlockHash),
    endBlockHash: hash32(at.endBlockHash),
    endBlockNumber: u64(at.endBlockNumber),
    endBlockTimestamp: u64(at.endBlockTimestamp),
    blockCount: u64(at.blockCount),
  };
}

type Batch = { startBlockNumber: number; endBlockNumber: number; status: number };

async function queryBatches(): Promise<Batch[]> {
  const { stdout } = await execFileAsync(
    "docker",
    [
      "exec",
      "postgres",
      "psql",
      "-U",
      "postgres",
      "-d",
      "lineth_coordinator",
      "-tAF,",
      "-c",
      "SELECT start_block_number, end_block_number, status FROM batches ORDER BY start_block_number",
    ],
    { timeout: 10_000 },
  );
  return stdout
    .trim()
    .split("\n")
    .filter((line) => line.length > 0)
    .map((line) => line.split(",").map(Number))
    .map(([startBlockNumber, endBlockNumber, status]) => ({ startBlockNumber, endBlockNumber, status }));
}

const FAILURE_SUFFIX = /\.failure\.\d+$/;

class ProverFailureError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ProverFailureError";
  }
}

const retryUnlessProverFailed = (error: unknown) => !(error instanceof ProverFailureError);

async function proverExec(script: string, path: string): Promise<string> {
  const { stdout } = await execFileAsync("docker", ["exec", PROVER_CONTAINER, "sh", "-c", script, "sh", path], {
    timeout: 10_000,
    maxBuffer: 64 * 1024 * 1024,
  });
  return stdout;
}

async function readdirIfExists(pipeline: Pipeline, subdir: string): Promise<string[]> {
  const stdout = await proverExec('if [ -d "$1" ]; then ls -1A "$1"; fi', posix.join(PIPELINE_DIRS[pipeline], subdir));
  return stdout.split("\n").filter((name) => name.length > 0);
}

async function readProverFile(pipeline: Pipeline, subdir: string, name: string): Promise<string> {
  return proverExec('cat "$1"', posix.join(PIPELINE_DIRS[pipeline], subdir, name));
}

// Fails fast with prover-ray's own error, where the rest of the pipeline would only time out.
async function throwOnProverFailure(): Promise<void> {
  for (const pipeline of Object.keys(PIPELINE_DIRS) as Pipeline[]) {
    const failed = (await readdirIfExists(pipeline, "requests-done")).filter((name) => FAILURE_SUFFIX.test(name));
    if (failed.length === 0) continue;

    const responseName = failed[0].replace(FAILURE_SUFFIX, "");
    const response = await readProverFile(pipeline, "responses", responseName).catch(() => "<no response body>");
    throw new ProverFailureError(
      `prover-ray failed ${failed.length} ${pipeline} request(s), first ${failed[0]}: ${response.slice(0, 2_000)}`,
    );
  }
}

// prover-ray moves answered requests to requests-done/ with a .success or .failure.<n> suffix.
async function awaitArchivedRequest(blockNumber: bigint): Promise<string> {
  const archived = await awaitUntil(
    async () => {
      await throwOnProverFailure();
      return (await readdirIfExists("execution", "requests-done")).find((name) => {
        const match = /^(\d+)-(\d+)-.*getZkL2ExecutionProof\.json\.success$/.exec(name);
        return match !== null && BigInt(match[1]) <= blockNumber && BigInt(match[2]) >= blockNumber;
      });
    },
    (name) => name !== undefined,
    { timeoutMs: RISCV_PROOF_TIMEOUT_MS, pollingIntervalMs: 2_000, shouldRetry: retryUnlessProverFailed },
  );
  return archived!;
}

/**
 * Checks that the RISC-V stack proved the block of a transaction: prover-ray executed the l2-execution guest on that
 * block, and the coordinator consumed the proof.
 */
export async function expectProvenBlock(context: TestContext, receipt: TransactionReceipt): Promise<void> {
  const client = context.l2PublicClient({ type: L2RpcEndpoint.BesuNode });
  const archivedName = await awaitArchivedRequest(receipt.blockNumber);
  expect(archivedName).toMatch(/\.success$/);
  const fileName = archivedName.replace(/\.success$/, "");

  const request: ExecutionRequest = JSON.parse(await readProverFile("execution", "requests-done", archivedName));
  const { startBlockNumber, endBlockNumber } = request.metadata;
  expect(request.guestProgramId).toMatch(/^0x[0-9a-f]{64}$/i);
  expect(request.proofRequest.chainConfig).toMatchObject({ chainId: context.getL2ChainId(), forkName: "Osaka" });
  const input = request.proofRequest.payloads
    .map((payload) => payload.statelessInput)
    .find((entry) => BigInt(entry.newPayloadRequest.executionPayload.blockNumber) === receipt.blockNumber);
  if (!input) throw new Error(`Block ${receipt.blockNumber} missing from ${archivedName}`);
  expect(input.newPayloadRequest.executionPayload.blockHash).toBe(receipt.blockHash);
  expect(input.newPayloadRequest.executionPayload.transactions.map((tx) => keccak256(tx))).toContain(
    receipt.transactionHash,
  );
  expect(input.executionWitness.codes.length).toBeGreaterThan(0);

  const response: ProofResponse = JSON.parse(await readProverFile("execution", "responses", fileName));
  expect(response).not.toHaveProperty("error");
  expect(response).toMatchObject({
    proverVersion: `riscv-local-${proverMode}`,
    startBlockNumber,
    programVk: expectedProgramVk(request.guestProgramId),
    // dev-mock sends a marker, dev-zkvm a devmode proof of the guest output hash.
    proof: proverMode === "dev-mock" ? stringToHex("dev-proof:dev-mock") : expect.stringMatching(/^0x[0-9a-f]+$/),
    // dev-mock runs no guest, so its guest output is empty.
    guestOutput: proverMode === "dev-mock" ? "0x" : expect.stringMatching(/^0x[0-9a-f]+$/),
  });

  if (proverMode === "dev-zkvm") {
    // dev-zkvm executes the guest, whose output holds the block fields.
    const [parentBlock, endBlock] = await Promise.all([
      client.getBlock({ blockNumber: BigInt(startBlockNumber - 1) }),
      client.getBlock({ blockNumber: BigInt(endBlockNumber) }),
    ]);
    expect(guestOutputFields(response.guestOutput, L2_EXECUTION_OUTPUT_SCHEMA_ID, L2_EXECUTION_FIELDS)).toEqual({
      endBlockNumber,
      parentBlockHash: parentBlock.hash,
      endBlockHash: endBlock.hash,
      endBlockTimestamp: Number(endBlock.timestamp),
      blockCount: endBlockNumber - startBlockNumber + 1,
    });
  }

  // A response file alone does not prove that the coordinator consumed it. The coordinator deletes the batches that L1
  // has finalized, which it only does once proven.
  const linethRollup = context.l1Contracts.linethRollupV9(context.l1PublicClient());
  await awaitUntil(
    async () => {
      await throwOnProverFailure();
      const batch = (await queryBatches()).find((row) => row.startBlockNumber === startBlockNumber);
      if (batch?.endBlockNumber === endBlockNumber && batch.status === BATCH_STATUS_PROVEN) return true;
      return (await linethRollup.read.currentL2BlockNumber()) >= BigInt(endBlockNumber);
    },
    (consumed) => consumed,
    { pollingIntervalMs: 1_000, shouldRetry: retryUnlessProverFailed },
  );
}
