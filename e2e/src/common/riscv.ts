import { execFile } from "node:child_process";
import { posix } from "node:path";
import { promisify } from "node:util";

// prover-ray (root) writes owner-only files, so read them inside its container; the host user can't.
const PROVER_CONTAINER = "prover-ray";
const PIPELINE_DIRS = {
  execution: "/data/prover/riscv/execution",
  rollup: "/data/prover/riscv/rollup",
  aggregation: "/data/prover/riscv/aggregation",
} as const;
export type Pipeline = keyof typeof PIPELINE_DIRS;

const execFileAsync = promisify(execFile);

export const BATCH_STATUS_PROVEN = 2;

export async function queryCoordinatorDb(sql: string): Promise<number[][]> {
  const { stdout } = await execFileAsync(
    "docker",
    ["exec", "postgres", "psql", "-U", "postgres", "-d", "linea_coordinator", "-tAF,", "-c", sql],
    { timeout: 10_000 },
  );
  return stdout
    .trim()
    .split("\n")
    .filter((line) => line.length > 0)
    .map((line) => line.split(",").map(Number));
}

const FAILURE_SUFFIX = /\.failure\.\d+$/;

export class ProverFailureError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ProverFailureError";
  }
}

export const retryUnlessProverFailed = (error: unknown) => !(error instanceof ProverFailureError);

async function proverExec(script: string, path: string): Promise<string> {
  const { stdout } = await execFileAsync("docker", ["exec", PROVER_CONTAINER, "sh", "-c", script, "sh", path], {
    timeout: 10_000,
    maxBuffer: 64 * 1024 * 1024,
  });
  return stdout;
}

export async function readdirIfExists(pipeline: Pipeline, subdir: string): Promise<string[]> {
  const stdout = await proverExec('if [ -d "$1" ]; then ls -1A "$1"; fi', posix.join(PIPELINE_DIRS[pipeline], subdir));
  return stdout.split("\n").filter((name) => name.length > 0);
}

export async function readProverFile(pipeline: Pipeline, subdir: string, name: string): Promise<string> {
  return proverExec('cat "$1"', posix.join(PIPELINE_DIRS[pipeline], subdir, name));
}

// prover-ray moves answered requests to requests-done/ with a .success or .failure.<n> suffix.
export async function throwOnProverFailure(pipelines: Pipeline[] = ["execution", "rollup"]): Promise<void> {
  for (const pipeline of pipelines) {
    const failed = (await readdirIfExists(pipeline, "requests-done")).filter((name) => FAILURE_SUFFIX.test(name));
    if (failed.length === 0) continue;

    const responseName = failed[0].replace(FAILURE_SUFFIX, "");
    const response = await readProverFile(pipeline, "responses", responseName).catch(() => "<no response body>");
    throw new ProverFailureError(
      `prover-ray failed ${failed.length} ${pipeline} request(s), first ${failed[0]}: ${response.slice(0, 2_000)}`,
    );
  }
}
