# GPU proving for prover-ray: summary

Status 2026-12-18, branch `exp/root-blowup-wrap` (last GPU change `7807632cf`).

- **GPU:** g6e.4xlarge, 1× L40S, PCIe gen4 x8 link, 16 vCPU (AMD EPYC 7R13), $3.00/h on-demand.
- **CPU:** r7i.12xlarge, Xeon Platinum 8488C (Sapphire Rapids), 48 vCPU, ~$3.18/h on-demand.
- The two boxes cost about the same per hour, so any difference in cost comes from speed.
- **Workload:** the same full-size shard for the per-shard numbers, `mixed-shard0`: 500,000 instructions from the public
  mixed-loop guest. The block numbers use a real 2M block (171 shards), and the GPU block was re-run after merging
  main (gogen fast pass, main's guest: 206 shards; see "The 2M block after merging main"). The section "A 2M block end
  to end, CPU and GPU" also keeps earlier runs on other boxes (r7i.8xlarge and g6e.2xlarge, Dec 15). The Dec 18
  profile uses `real2M-shard5`, shard 5 of the 2M block after merging main (265.8M cells; see "A real shard, profiled").

Tests used for the numbers: `backend/zz_shard_dump_test.go` (dump and replay a shard), `backend/zz_cells_test.go` and
`backend/zz_cols_test.go` (committed cells, module columns and lookups), `backend/zz_nsys_gpu_test.go` (a replayed
prove under Nsight Systems) and `backend/zz_column_copy_test.go` (the trace column copy).

## Status

- **On the GPU:**
  - the r1, r2, r3 and r4 commits: Poseidon2 Merkle trees and NTTs, with codewords kept on the device;
  - the global quotient;
  - LogUp Z columns, lookup multiplicities and the grand product;
  - the evaluations and the opening: LagrangeEval, DEEP, FRI folds.
- **Kept on the device between steps:** FRI layers, commit trees, quotient shares and Z columns. The PCIe round trips
  that dominated on Dec 3 are gone.
- **Done before the GPU is held** (`zkcdriver.PrepareShard`): the copy of a shard's trace columns into the prover and,
  since Dec 18, their upload to the device. A prove now uploads 32 MB instead of 1.1 GB.
- **Still on the CPU:**
  - Fiat–Shamir and small verifier-side steps: about 7 ms per shard;
  - **tracing:** about 10 s per shard on one thread of the g6e.4xlarge (9.52 s for the shard, plus 0.47 s of fast
    pass).
- **Why they stay there:** both are sequential. Fiat–Shamir and the verifier-side steps are small chained hashes and
  checks, too little to gain from the GPU. Tracing is mostly the zkc interpreter re-executing the shard one
  instruction at a time.
- **Correctness:** proofs are byte-identical to the CPU prover's on the full shard. The replay test compares them
  against golden bytes.

| Gate | Result |
|---|---|
| A dumped shard reloads, re-proves, same bytes | passed |
| GPU paths are opt-in; the CPU build is unchanged without the tag and without CUDA | passed |
| GPU commit, byte-identical | passed |
| GPU quotient, byte-identical | passed |
| Whole prove on the GPU except Fiat–Shamir, byte-identical | passed |

## GPU against our CPU prover

### The GPU's lead depends on what you count

Each row adds work that the GPU does not do: verification and heavier real shards, then proving several shards at
once on the CPU, then tracing and the fast pass.

| What is compared | CPU r7i.12xlarge | GPU g6e.4xlarge | GPU ahead |
|---|---|---|---|
| One prove, whole box (`mixed-shard0` replay, prove only, columns copied before the prove) | 3.90 s | 0.74 s | 5.3× faster |
| Prove throughput, best setup (`mixed-shard0`; CPU: 6 shards at once on 8 vCPU each) | 0.324 shards/s, $0.0027 per shard | 1.35 shards/s, $0.0006 per shard | 4.2× faster, 4.4× cheaper |
| One prove and verify, whole box (real 2M block shards, mean of shards 1–19) | 4.55 s | 1.48 s | 3.1× faster |
| Prove throughput, real block (CPU: 4 shards at once on 12 vCPU each) | 0.277 shards/s, $0.0032 per shard | 0.68 shards/s, $0.0012 per shard | 2.5× faster, 2.7× cheaper |
| **The whole 2M block, end to end** (fast pass, then 10 workers trace and prove) | **819 s, $0.72 per block, $0.0042 per shard** | **449 s, $0.37 per block, $0.0022 per shard** | **1.8× faster, 1.9× cheaper** |
| The 2M block after merging main (gogen fast pass, main's guest, 206 shards) | not run | 392 s, $0.33 per block, $0.0016 per shard | — |
| One prove, whole box (real 2M shard 5 replay, after merging main, prove only, columns copied and uploaded before the prove; Dec 18) | not run | 0.65 s | — |
| The same 2M block, Dec 18 (column copy per storage type, LogUp Z and multiplicities batched, trace uploaded before the GPU lock) | not run | **361 s, $0.30 per block, $0.0015 per shard** | — |

- **Real shards:** a real EVM shard has more cells than `mixed-shard0`, and its verification (about 0.2 s) runs on the
  CPU on both boxes.
- **Parallel proves:** one CPU prove cannot keep 48 vCPU busy, so several at once give the CPU 26–37% more throughput.
  The L40S proves one shard at a time, so it gains nothing.
- **The whole block:** tracing and the fast pass run on the CPU on both boxes, and they hold the GPU box back (below).
- **The last three rows are not comparable with the CPU column:** main's guest runs about 20% more instructions on the
  same block (206 shards against 171), and the CPU box has not run it. The Dec 18 prove changes only touch the GPU path;
  the 0.65 s is not comparable with the 0.74 s of `mixed-shard0` either, as the old dump does not load after the merge.

### One prove alone against one prove in the block

The same CPU shard takes 4.55 s alone and about 27.3 s in the block run. The work is the same; the cores are not.

- **Alone:** one prove has all 48 vCPU, about 4.55 s × 48 ≈ 220 vCPU-seconds of work, so it finishes in 4.55 s.
- **In the block, 10 workers:** each worker traces a shard (12.8 s), then proves and verifies it (27.3 s), so about 7
  shards are proving and 3 tracing at any moment. They share the 48 vCPU, so each prove gets roughly 7 vCPU and takes
  about 27.3 s from start to finish (220 ÷ 7 ≈ 30 s; the ~7 vCPU is an estimate from the time split).
- **Box time per shard is what sets the cost:** each shard takes about 40 s from start to finish, but 10 overlap, so the
  box finishes one every (12.8 + 27.3) ÷ 10 ≈ 4.0 s (measured 695 s ÷ 171 = 4.06 s). That is close to the 4.55 s of one
  prove alone, slightly better, because one prove cannot keep 48 vCPU busy and the other shards fill its idle cores.

| CPU, r7i.12xlarge | vCPU per prove | One prove takes | Box finishes a shard every |
|---|---|---|---|
| One shard alone (prove and verify) | 48 | 4.55 s | 4.55 s |
| 10 workers, trace and prove, full block | about 7 | about 27.3 s | 4.06 s |

The GPU box works the same way: one prove and verify alone takes 1.48 s; in the block it took 2.2–2.5 s, including the
wait for the GPU lock.

### Inside one prove: rounds in order, each step multi-threaded

Each round's commit has to finish before the Fiat–Shamir challenge for the next round exists, so the rounds run in
order. The parallelism is inside each step: up to about 46 cores on the CPU, thousands of GPU threads on the L40S.

| Round | Step | CPU r7i.12xlarge, 48 vCPU | L40S, g6e.4xlarge | GPU faster |
|---|---|---|---|---|
| r1 | Lookup multiplicities | 456 ms | 146 ms | 3.1× |
| r1 | Commit | 433 ms | 97 ms | 4.5× |
| r2 | Grand product and commit | 48 ms | 4 ms (grand product 2 ms, commit 2 ms) | 12× |
| r3 | LogUp Z columns | 393 ms | 82 ms | 4.8× |
| r3 | Commit | 451 ms | 57 ms | 7.9× |
| r4 | Global quotient (the largest step on the CPU: a third of its time) | 1,334 ms | 184 ms | 7.3× |
| r4 | Commit | 434 ms | 55 ms | 7.9× |
| r5 | Evaluations (LagrangeEval at the challenge point; commits nothing) | 83 ms | 27 ms | 3.1× |
| r6 | Opening: DEEP, FRI folds | 254 ms | 71 ms | 3.6× |
| | Other: Fiat–Shamir advances between rounds, and actions under 1 ms | 12 ms | 4 ms | — |
| | **Total per shard** | **3.90 s** | **0.74 s** (0.70–0.78 s) | **5.3×** |
| | Earlier, with the test's copy of the dump inside the prove (332 ms CPU, 221 ms GPU) | 4.23 s (3.96–4.41 s) | 0.95 s | 4.5× |

- **The commits and the quotient gain the most** (7–8×): they are wide, regular work, NTTs, Poseidon2 Merkle trees and
  constraint evaluation over every row.
- **Lookup multiplicities, the evaluations and the opening gain least** (3–4×) among the GPU steps.
- **The copy of the trace columns into the prover is left out of both totals.** It is host-memory work that the GPU
  does not speed up (the test's copy of the dump gained only 1.5×). In production it now runs before the prove on
  the GPU path (`zkcdriver.PrepareShard`, called by `Core.proveShard` before the GPU lock), so the GPU is not held
  while the CPU copies; the CPU path still copies inside the prove, about 0.10 s on the r7i. Its cost on the GPU box
  is under "Tracing" below, and the end-to-end numbers include it.
- **Round 2 is small on both:** 3 grand-product columns of 524,800 extension cells. r0 (the 1,152 fixed cells) takes
  about 0 ms and is left out.
- Measured with `TestZZShardReplay` on `mixed-shard0`. CPU: r7i.12xlarge, Dec 16, mean of 5 reps, less its 332 ms
  trace replay action (not re-run with the copy before the prove). GPU: g6e.4xlarge, Dec 17, with the dump's columns
  copied before each timed prove (`wiop.ZZPrepareReplay`), mean of 5 reps after a warm-up, every action timed
  (`PROF_MIN_ACT=0s`; the default hides actions under 5 ms). Proof bytes equal the golden ones on both. On the GPU, Fiat–Shamir takes 3 ms and the other
  CPU-side actions about 4 ms; the GPU steps keep 1–2 cores busy while they run.

### A real shard, profiled, and its waits removed (Dec 18)

Shard 5 of the 2M block after merging main (265.8M cells, `real2M-shard5`), replayed on the g6e.4xlarge with its
columns copied before each timed prove. Before Dec 18 it proved in 0.79 s (median of 5), 7% more than `mixed-shard0`:
real shards are not much heavier. The 1.48 s of the block runs also counted the column copy inside the prove, the
0.2 s verification and the contention with the tracers.

**Nsight Systems showed the L40S idle 31% of the prove** (`TestZZShardNsys`, one prove of 824 ms traced): busy 567 ms,
kernels 456 ms. The idle time was not slow kernels but the host waiting on the device, in small steps:

- 14,925 stream syncs, 10,002 copies (6,256 of them under 64 KiB) and 4,866 kernel launches in one prove;
- LogUp Z: 267 columns, each waiting about 20 times, 7 of them to read back a single word; idle 64% of the step;
- the multiplicities: a blocking upload per fragment descriptor (16–40 bytes) and per trace column read (about 1,430
  columns, 700 of them 4 rows), and a blocking download per M column;
- the 1.1 GB trace upload, inside the prove, at 13.3 GB/s: **the L40S is on a PCIe Gen4 x8 link**, so the upload alone
  costs about 85 ms per shard.

Four changes, each with the same proof bytes:

| Commit | Change | Effect on real shard 5 |
|---|---|---|
| `b52743fb4` | The trace columns are copied per storage type: 8- and 16-bit values through tables, bits unpacked, `StaticArray` by `copy`, instead of one `Get` per cell | Copy before the lock: 2.03 s → 222 ms on one goroutine, 243 → 69 ms on 16 cores; every cell equal to `Get` |
| `254cfd4eb` | LogUp Z columns in one batch: one upload of the programs, one read of their flags and totals, one upload of the averages | 68 waits instead of 5,378 |
| `f35489d4c` | Multiplicities: descriptors in one upload, the M columns in one download, the column uploads pipelined through pinned staging | 56 waits instead of 3,569 |
| `7807632cf` | The trace is uploaded before the GPU lock, on a stream of its own, and handed to the commit through the stash | The prove uploads 32 MB instead of 1,096 MB |

| Step (mean of 7 reps; before: mean of 5) | Before Dec 18's changes | After |
|---|---|---|
| r4 global quotient | 201 ms | 199 ms |
| r1 lookup multiplicities | 155 ms | **60 ms** |
| r1 commit | 106 ms | **91 ms** |
| r4 commit | 100 ms | 104 ms |
| r6 opening | 76 ms | 79 ms |
| r3 LogUp Z columns | 71 ms | **39 ms** |
| r3 commit | 64 ms | 67 ms |
| r5 evaluations | 30 ms | 30 ms |
| r0 commit | 7 ms | 3 ms |
| **Prove, median** | **793 ms** | **650 ms** (643–752 ms) |

- **The GPU is still idle 25% of the prove** (traced again: busy 503 of 670 ms, 4,502 syncs). The most idle steps
  left are the opening (48 of 77 ms idle) and the evaluations (19 of 33 ms), which wait on the device in small steps
  like LogUp Z did, then the r4, r1 and r3 commits (about 13–24 ms each).
- **The kernels take 455 ms**, of which the NTT passes 168 ms (790 launches), constraint evaluation 76 ms and the
  Merkle leaf hashing 75 ms. Beyond the idle time, a faster prove needs kernel work.
- **Preloads are bounded:** those not yet handed to a prove hold at most 3 GiB of device memory, so workers waiting
  for the GPU do not fill it.
- **Two reps in seven take about 750 ms** instead of 650 ms, before and after these changes: an r1 commit download is
  then about 25 ms slower, and some other steps too.
- **Profiling a Go program with nsys:** it records CUDA only up to `cudaProfilerStop()`, as Go exits without the C exit
  handlers; `TestZZShardNsys` brackets each prove with start/stop and uses NVTX start/end ranges (push/pop ranges are
  per OS thread, and a goroutine changes thread). Nsight Systems 2025.6 warns that it does not support the CUDA 13.2
  driver and falls back to 13.1; its traces are consistent with the untraced times (824 against 793 ms).

```
cd prover-ray/backend
go test -tags gpu -c -o replay.test .
PROVER_ACCEL=gpu DUMP_DIR=/home/ubuntu/gpu-proving/shards DUMP_NAME=real2M-shard5 PROF_REPS=3 \
  nsys profile -t cuda,nvtx -s none --cpuctxsw=none -c cudaProfilerApi --capture-range-end=repeat-shutdown:3 \
  -o real5 ./replay.test -test.run 'TestZZShardNsys$' -test.v -test.timeout 0
```

### Throughput and cost

A CPU box can prove several shards at once, so the fair comparison is shards per second and dollars per shard, not the
time of one prove. The same shard (`mixed-shard0`), prove only, with whole shards in parallel on the r7i.12xlarge,
each copy pinned to its share of the cores:

| Box | Config | Shards/s | $ per shard |
|---|---|---|---|
| r7i.12xlarge | 1 shard × 48 vCPU (4.23 s each) | 0.237 | 0.0037 |
| r7i.12xlarge | 2 shards × 24 vCPU (7.18 s each) | 0.278 | 0.0032 |
| r7i.12xlarge | 4 shards × 12 vCPU (12.80 s each) | 0.313 | 0.0028 |
| r7i.12xlarge | 6 shards × 8 vCPU (18.54 s each) | **0.324** | **0.0027** |
| **g6e.4xlarge** | 1 shard at a time on the L40S (0.74 s each) | **1.35** | **0.0006** |

- **Parallel proves help the CPU by 37%:** six shards at once prove 0.324 shards/s, against 0.237 for one shard on all
  48 vCPU.
- **The L40S still proves 4.2× more shards per second** than the best CPU setup, and costs 4.4× less per shard. Its
  rate is one shard per prove, with the trace columns copied beside it on the host (before Dec 17 the copy was inside
  the prove: 0.95 s, 1.05 shards/s, $0.0008 per shard).
- Each CPU row is a mean over 8 reps per copy (5 for the whole-box row); every proof matched the golden bytes.
- Prices are on-demand us-east-1: the g6e.4xlarge's $3.0042/h was checked on Dec 16; the r7i.12xlarge's ~$3.18/h is
  from memory.

**Where the GPU block's $0.37 goes** (449 s at $3.00/h; estimated from the prove-only times, as the run did not record
GPU busy time):

| What the box is doing | Time | Cost | Share |
|---|---|---|---|
| L40S proving (170 × 1.48 s + 7.5 s for shard 0) | about 259 s | $0.22 | 58% |
| L40S idle, waiting for traced shards | about 66 s | $0.05 | 14% |
| L40S idle during execute and the fast pass | 124 s | $0.10 | 28% |

### The 2M block after merging main

The GPU block re-run on the g6e.4xlarge on Dec 17, after merging main into this branch (`2556e82c0`, fixed in
`32102b7bf`): zkc v1.2.38, the fast pass with gogen (#4717), the amsterdam guest built from main, 500k shards as before,
10 workers, every shard proved and verified.

| | Dec 15 (old guest) | Dec 17 (after merging main) | Dec 18 (Dec 18's prove changes) |
|---|---|---|---|
| Shards | 171 | 206 | 206 |
| Execute | 1.5 s | 1.6 s | 1.6 s |
| Fast pass (1 thread) | 122 s | **12.9 s** (gogen, 9.5× faster) | 12.8 s |
| Shards: trace, then prove and verify | 324 s, 1.9 s per shard | 376 s, 1.83 s per shard | 345.5 s, **1.68 s per shard** |
| **Block** | **449 s, $0.37** | **392 s, $0.33** | **361 s, $0.30** |
| Per shard | $0.0022 | $0.0016 | **$0.0015** |
| Mean trace per shard (10 in flight) | 16.1 s | 15.6 s | 14.8 s |
| Mean copy, prove and verify per shard, with the wait for the GPU | 2.5 s | 2.2 s | 1.61 s (median 1.22 s) |
| Peak host memory | | 44.5 GB | 45.7 GB |

- **The fast pass is no longer a cost that matters:** 3% of the block, against 28% before.
- **Tracing still sets the pace:** on Dec 18 each worker traces for 14.8 s, then copies, uploads, proves and verifies
  for 1.61 s, so 10 workers finish a shard about every 1.64 s (1.68 s measured). The run did not record GPU busy time;
  at about 0.65 s per prove the L40S is busy roughly 40% of the block (an estimate from the replayed shard).
- **Dec 18 is 8% faster than Dec 17 per shard** with the four changes of "A real shard, profiled": the GPU is held
  less, and the cheaper column copy leaves more CPU to the tracers (14.8 s against 15.6 s per trace).
- **The block is not like for like with Dec 15:** main's guest runs about 20% more instructions on the same block.
  Compare per shard.
- **On main the first shard is 1 instruction and production shards are 1M**; this run kept 500k
  (`DEV_PARTIAL_SHARD_SIZE=500000`) to compare with the earlier runs.

```
cd prover-ray/backend
PROVER_ACCEL=gpu REAL_GUEST_TESTS=1 BENCH_PCS=1 BENCH_SHARD_WORKERS=10 DEV_PARTIAL_SHARD_SIZE=500000 \
  GUEST_ELF=../../riscv-guests/l2_execution/zig-out/amsterdam/bin/evm_execution_guest \
  BENCH_BLOCK=devnet7/block_amsterdam_52861_2M.ssz BENCH_MAX_SHARDS=0 BENCH_RECORD=2M.json \
  go test -tags gpu ./ -run 'TestDevPartial_Benchmark$' -v -count=1 -timeout 0
```

The guest builds natively: `make -C riscv-guests/l2_execution compile FORK=amsterdam`, with Zig and Nim from
`riscv-guests/scripts/install-deps.sh`.

### Tracing

Measured on r7i.8xlarge on the mixed guest (`mixed:40000`, mean of 5):

| Phase | Time | Threads |
|---|---|---|
| Fast pass (whole guest, ≈ 1 full shard) | 0.42 s | 1 |
| Trace one 500k shard | 7.85 s | 1 |
| Copy of the trace columns into the prover (GPU path: before the prove; CPU path: inside it) | 0.10 s | parallel |

On one thread of the g6e.4xlarge's EPYC 7R13 the same shard traces in 9.52 s, plus 0.47 s of fast pass. The column
copy took 0.26–1.4 s there (mean 0.85 s) when 6 tracers shared the cores (`TestZZFullProve`, below), copying one `Get`
per cell; since `b52743fb4` it copies per storage type, 9.1× less CPU (real shard 5: 222 ms on one goroutine instead
of 2.03 s, 69 ms on 16 idle cores).

The g6e.4xlarge (8 physical cores with 2 threads each) scales tracing well only up to its physical cores (`mixed`
shards, each worker on a different shard, Dec 16):

| Workers | 1 | 2 | 4 | 6 | 8 | 10 | 16 |
|---|---|---|---|---|---|---|---|
| Each trace | 10.1 s | 9.3 s | 10.4 s | 10.7 s | 11.4 s | 13.1 s | 18.3 s |
| Shards/s | 0.099 | 0.215 | 0.381 | 0.550 | 0.690 | 0.754 | 0.864 |

- Throughput grows almost linearly to 8 workers (one per physical core); the second thread of each core adds 25% more.
- Real EVM shards take about 1.25× as long to trace as `mixed` shards (12.9 s alone against 10.1 s, 16.1 s with 10 in
  flight against 13.1 s), so 10 workers trace about 0.60 real shards/s, under the 0.68 shards/s the L40S proves.

Where the 7.85 s goes (CPU profile, zkc v1.2.37):
- zkc interpreter re-executing the shard from its checkpoint and recording module rows: 61% (~4.8 s). Sequential;
  stays on the CPU.
- Memory trace: 11% (~0.9 s).
- Trace expansion of computed columns (pseudo-inverses ~12%): 23% (~1.8 s). Data-parallel, a GPU candidate. zkc
  hard-codes `WithParallelism(false)` for it in `vm.NewTraceBuilder`.

### What limits throughput now

- **The fast pass, solved by gogen:** it took 124 s of the 449 s GPU block (28%), on one thread, before any shard
  starts. With gogen (merged from main) it takes 12.9 s, 3% of the block.
- **Tracing, on the GPU box:** in the Dec 18 block, the 16 vCPU deliver a traced real shard about every 1.7 s, while
  the L40S proves one in about 0.65 s. The L40S waits for traced shards most of the block; faster proving no longer
  shortens it on this box, faster tracing does.
- **Real shards prove only a little slower than `mixed-shard0`:** 0.79 s against 0.74 s with the copy before the prove
  (Dec 18, before that day's changes; 0.65 s after). The 1.48 s to prove and verify shards 1–19 of the 2M block
  (Dec 16) also counted the copy inside the prove and the verification. Shard 0 takes about 7.5 s.
- **The trace upload is bounded by the PCIe link:** the g6e.4xlarge's L40S runs at Gen4 x8, 13.3 GB/s, about 85 ms
  for a real shard's 1.1 GB. Since `7807632cf` it runs before the GPU lock, beside another shard's prove.
- **The prove's own host work is small:** Fiat–Shamir takes 3 ms per shard and the other CPU-side actions about 4 ms.
- **Copying the trace columns before the GPU lock frees the GPU sooner but does not speed up this box yet.**
  `TestZZFullProve` (8 `mixed` shards, 6 tracing workers, g6e.4xlarge, Dec 17, one run each; the test was at
  `2d2b21363` with a `FULL_PROVE_COPY_IN_PROVE` switch, and `0383aa2ad` removed it from the branch):

  | | Copy inside the prove | Copy before the GPU lock |
  |---|---|---|
  | GPU prove per shard | 1.05 s | **0.74 s** |
  | Column copy, outside the prove | — | 0.85 s (0.26–1.4 s) |
  | Verify | 0.24 s | 0.23 s |
  | Prover idle, waiting for traces | 1.8 s | 2.3 s |
  | Wall per shard | 3.71 s | 3.84 s |
  | Peak host memory | 12.7 GB | 14.5 GB |

  - The GPU is held 0.3 s less per shard, but tracing limits this box, so the wall time does not move (one run each:
    the 3% difference is not significant).
  - It pays once tracing keeps up with the GPU: about 30% more proves per L40S.
  - A copied shard waits for the lock with its columns in prover vectors: about 1.8 GB more peak memory here.
  - The Dec 15–17 block numbers were measured with the copy inside the prove; the Dec 18 block run copies (per storage
    type) and uploads before the lock.

### More GPUs per box helps only once tracing is cheaper

A second L40S on the g6e.4xlarge would not cut the 1.7 s per shard: the 16 vCPU trace too slowly to keep even one L40S
busy (since Dec 18 it proves about 0.65 s of each 1.7 s). Box time per shard is the larger of the tracing time per
shard ÷ tracing workers and the prove time ÷ GPUs.

- **Once gogen cuts the tracing cost,** we could consider a box with more GPUs and proportionally more vCPU, for example
  4 L40S with about 128 vCPU: it would cut the time per shard by roughly the GPU count.
- **Today, with tracing the limit,** the cost per shard of such a box follows its price per vCPU-hour, and the larger
  g6e boxes are not cheaper per vCPU. With cheaper tracing, fewer vCPU per GPU are needed and the cost follows the GPU
  instead.
- **Two limits remain:** the one-thread fast pass does not divide (13 s per block with gogen, 124 s before), and the prover drives one GPU
  today (one workspace and one lock), so several GPUs need one workspace per device.

## A 2M block end to end, CPU and GPU

The dev-partial benchmark (`TestDevPartial_Benchmark`, from `prover-ray/dev-partial-bench-2` at `47502e85a`, not on this
branch) on a real block: `block_amsterdam_52861_2M.ssz`, 171 shards of 500k instructions, real EVM guest, PCS on, every
shard proved and verified, mock merger (no recursion or final wrap).

### On the r7i.12xlarge and the g6e.4xlarge, 10 workers (Dec 16)

CPU: r7i.12xlarge (48 vCPU, 371 GiB), built at `e8c19f585`. GPU: g6e.4xlarge (16 vCPU, 124 GiB), built at `aa5624f67`
(no code change since `30ee25bb2`).

| | CPU r7i.12xlarge | GPU g6e.4xlarge |
|---|---|---|
| Fast pass (once per block, 1 thread) | 105 s | 122 s |
| Shards: trace, then prove and verify, 10 workers in parallel | 695 s | 324 s |
| **Block** | 819 s (13.7 min) | **449 s (7.5 min)** |
| Cost per block (~$3.18/h CPU, $3.00/h GPU) | $0.72 | **$0.37** |
| Cost per shard (block ÷ 171) | $0.0042 | **$0.0022** |
| Mean trace per shard | 12.8 s (shard 0: 46.2 s) | 16.1 s (shard 0: 31.3 s) |
| **Mean prove and verify per shard** (GPU: including the wait for the GPU) | 27.3 s | **2.5 s** (min 1.4 s) |
| Throughput | 0.246 shards/s | 0.527 shards/s |
| Peak host memory | 300 GB, with `GOMEMLIMIT=340GiB` | 31.2 GB |

- **The g6e.4xlarge does the block 1.8× faster for 48% less money.** Shards take 324 s against 695 s (2.1×); the fast
  pass does not speed up (122 s against 105 s, 27% of the GPU block).
- **The 27.3 s and the 2.5 s are not the speed-up:** the CPU runs about 7 proves at once on 48 vCPU, the GPU one after
  another (see "One prove alone against one prove in the block").
- **On the CPU, shards take about shards × (trace + prove) ÷ workers:** 171 × 40.1 s ÷ 10 = 686 s, against 695 s
  measured.
- **The g6e.4xlarge is limited by tracing:** 171 × (16.1 s + 2.5 s) ÷ 10 = 318 s, against 324 s measured. The first
  ~19 shards wait longest for the GPU (4–16 s), as they finish tracing together.
- The r7i.12xlarge's `execute` took 16.7 s, probably a cold start on the new instance; it is inside the 819 s.

### Earlier, on the r7i.8xlarge and the g6e.2xlarge (Dec 15)

- **CPU:** build of this branch at `e8c19f585`, r7i.8xlarge (32 vCPU, 247 GiB).
- **GPU:** `PROVER_ACCEL=gpu`, g6e.2xlarge (1× L40S, 8 vCPU, 62 GB), Dec 15, with the two GPU fixes of `5c36f17c5` and
  `30ee25bb2`. Each worker still traces a shard and then proves it, but `Core.proveShard` lets one prove onto the GPU
  at a time while the others wait.

| | CPU, 6 workers | CPU, 10 workers | GPU, 6 workers | GPU, 10 workers |
|---|---|---|---|---|
| Fast pass (once per block, 1 thread) | 107 s | 107 s | 123 s | 123 s |
| Shards: trace, then prove and verify, workers in parallel | 1,028 s | 932 s | 597 s | 559 s |
| Merges | 0 s | 0 s | 0 s | 0 s |
| **Block** | **1,138 s (19.0 min)** | **1,041 s (17.4 min)** | **723 s (12.0 min)** | **684 s (11.4 min)** |
| Cost per block, on-demand (~$2.12/h CPU, ~$2.24/h GPU) | $0.67 | $0.61 | **$0.45** | **$0.43** |
| Mean trace per shard | 12.8 s (shard 0: 40.6 s) | 20.5 s (shard 0: 63.1 s) | 17.9 s (shard 0: 34.4 s) | 27.2 s (shard 0: 47.0 s) |
| Mean prove and verify per shard (GPU: including the wait for the GPU) | 22.9 s | 33.0 s | 2.8 s (min 2.0 s) | 5.0 s (min 1.9 s) |
| Throughput | 0.166 shards/s | 0.183 shards/s | 0.287 shards/s | 0.306 shards/s |
| Peak host memory | 198 GB | 222 GB, with `GOMEMLIMIT=225GiB` | 26.7 GB | 32.2 GB |

- **The GPU box does the block 1.5× faster (684 s against 1,041 s) for 30% less money.** It is limited by tracing,
  not by the GPU:
  - its 8 vCPU trace one shard every 3.3 s;
  - a GPU prove and its verification take about 2 s.
- **About half of the GPU block's $0.43 pays for an L40S waiting on tracing.** Estimated, as the run did not record GPU
  busy time:

  | What the box is doing | Cost | Share |
  |---|---|---|
  | L40S proving (171 × about 1.1–1.5 s, shard 0 about 9 s) | $0.12–0.16 | 30–37% |
  | L40S idle, waiting for traced shards | $0.18–0.22 | 45–50% |
  | L40S idle during execute and the fast pass (124 s) | $0.08 | 18% |

  The cause is throughput, not the order of the steps. A shard must be traced before it is proved, but with 10
  workers that alone would not idle the GPU: while one worker proves, the other nine trace. The GPU waits because
  the box cannot trace fast enough:
  - the 4 physical cores deliver a traced shard about every 3.3 s (10 workers at 27.2 s each, sharing the cores with
    verification);
  - the L40S needs about 1.3 s per shard, so it proves for about 1.3 s, then idles for about 2 s;
  - more workers do not help, as they share the same 4 cores (below).

  Tracing stays a real cost even with the GPU busy: it runs only on the CPU, at about 10–12 core-seconds per shard,
  about a third of a shard's cost on a box with enough cores. Enough cores per GPU removes the cost of the idle L40S;
  only faster tracing (parallel column expansion, a faster zkc interpreter, about 61% of a trace) lowers the cost of
  tracing itself.
- **More workers barely help on either box.**
  - CPU: shards take about shards × (trace + prove) ÷ workers: 171 × 35.7 s ÷ 6 = 1,017 s and 171 × 53.5 s ÷ 10 =
    915 s. Going from 6 to 10 workers slows each shard by 1.5× (they share 32 vCPU), so the block is only 9% faster.
  - GPU: 10 workers beat 6 by only 5%. Each trace slows from 17.9 s to 27.2 s, because they share 4 physical cores.
- **The fast pass is sequential, before any shard starts:** 107 s on the r7i, 123 s on the g6e (slower cores), 18% of
  the GPU block.
- **The real EVM shards are heavier than `mixed-shard0`:** their trace takes 12.8 s with 6 in flight on the r7i, against
  7.85 s for `mixed-shard0` alone.
- **Shard 0 is the heaviest shard** (618M cells, `ram` at 4,194,304 rows): 8–10 s to prove on the GPU, against about
  1.4 s for the others.
- **With enough tracing cores** (about 14 of this box's, or a separate CPU fleet), the GPU's 2 s per shard and the fast
  pass would give about 171 × 2 s + 123 s ≈ 7.7 min. That is an estimate, not measured.
- Ten CPU workers ran with `GOMEMLIMIT=225GiB` to stay inside 247 GiB; its extra GC is part of their times. Ten workers
  without it were not run.
- Prices are from memory: check before quoting.
- **The two GPU fixes this needed:**
  - `5c36f17c5` clears the error a failed `cudaMalloc` leaves behind, and drains both device caches before retrying.
    Before it, shard 0 failed with a false `k_combine_shares: out of memory` after other shards had been proved.
  - `30ee25bb2` adds the one-prove-at-a-time lock.

Run it with the harness's two files cherry-picked (`git cherry-pick -n 47502e85a`, then `c.merger.Finalize` →
`c.root.Finalize` and `root: mock` in `benchPCSCore`), the guest built with zig 0.16.0, and the block from this branch's
`riscv-guests/l2_execution/test/testdata`:

```
cd prover-ray/backend
REAL_GUEST_TESTS=1 BENCH_PCS=1 BENCH_SHARD_WORKERS=6 BENCH_BLOCK=block_amsterdam_52861_2M.ssz BENCH_MAX_SHARDS=0 \
  BENCH_RECORD=2M.json go test ./ -run 'TestDevPartial_Benchmark$' -v -count=1 -timeout 0
```

For the GPU, add `PROVER_ACCEL=gpu` and `-tags gpu`. Any number of workers works: they share the GPU one prove at a
time. The runs above used `BENCH_SHARD_WORKERS=6` and `10`.

## The 2M block, prove only

The end-to-end runs include tracing, which runs on the CPU on both boxes. This section times only the prove and its
verification, the part the GPU replaces: the same benchmark and block with `BENCH_SHARD_WORKERS=1` and
`BENCH_MAX_SHARDS=20`, so each prove has the whole box to itself (shards 0–19 of 171). GPU: g6e.4xlarge, Dec 16, built
at `aa5624f67`. CPU: r7i.12xlarge, Dec 16, built at `e8c19f585`.

| | CPU r7i.12xlarge | GPU g6e.4xlarge |
|---|---|---|
| **Prove and verify per shard** (shards 1–19) | **4.55 s** (4.43–4.60 s) | **1.48 s** (1.46–1.94 s) |
| Shard 0 (618M cells) | 11.3 s | 7.5 s |
| Prove throughput | 0.220 shards/s one at a time; **0.277 shards/s** 4 at once (4 × 12 vCPU, 14.5 s each) | 0.68 shards/s |
| Prove-only time for the 171 shards | ≈ 624 s ((170 × 14.46 s + 39.0 s) ÷ 4) | ≈ 259 s (170 × 1.48 s + 7.5 s) |
| **Cost per shard, prove only** | **$0.0032** (one at a time: $0.0040) | **$0.0012** |
| Cost per block, prove only | ≈ $0.55 | ≈ $0.22 |
| Peak host memory | 56 GB one at a time; 4 × 54 GB 4 at once | 14.6 GB |

- **The GPU times are steady:** 18 of shards 1–19 take 1.46–1.51 s, including about 0.2 s of CPU-side verification.
  The trace columns were copied inside the prove in these runs.
- **The block rows extrapolate shards 1–19 to all 171.** Shards from 34 on have about 5% fewer cells, so they probably
  slightly overstate the time.
- **The CPU's 4 at once** are 4 copies of the `BENCH_SHARD_WORKERS=1` run, each pinned with `taskset` to 12 vCPU (6
  cores and their hyperthreads) with `GOMAXPROCS=12`: 14.46 s each (13.9–15.0 s, 76 proves), 26% more throughput than
  one at a time. `BENCH_SHARD_WORKERS=4` does not do this: with `BENCH_MAX_SHARDS` set, the harness proves the shards
  one at a time.

```
cd prover-ray/backend
REAL_GUEST_TESTS=1 BENCH_PCS=1 BENCH_SHARD_WORKERS=1 BENCH_BLOCK=block_amsterdam_52861_2M.ssz BENCH_MAX_SHARDS=20 \
  BENCH_RECORD=2M-prove-1w.json go test ./ -run 'TestDevPartial_Benchmark$' -v -count=1 -timeout 0
```

For the GPU, add `PROVER_ACCEL=gpu` and `-tags gpu`.

## Next steps

1. **Cut committed cells** (#4749). This is now the main lever, and it speeds up the CPU and GPU provers alike.
   - Start with the quotient merge, merged lookups and the register-read fixes.
   - Then decide on SP1's row layout and on LogUp-GKR.
2. **Build the trace/prove pipeline** (design note below), on a box with enough cores for tracing.
3. **Optional kernel work:** fused constraint evaluation and 64-bit Poseidon2 accumulation, after the cell cuts change
   the shapes. The NTT passes are the largest kernel time (168 of 455 ms on real shard 5).
4. **The GPU idle time left in a prove** (25%): batch the opening's and the evaluations' small device round trips as
   LogUp Z's were, and gather LogUp Z's totals with one kernel instead of 1,602 one-word copies.
5. **A bulk read in zkc** (`CopyTo` on its arrays) would let the column copy drop its reflection on zkc's unexported
   fields; today an unknown layout falls back to `Get`, slower but exact.
6. **Check the PCIe link** of other GPU boxes: the g6e.4xlarge's L40S is at Gen4 x8; an x16 link would halve the
   1.1 GB trace upload, which now overlaps another shard's prove.

## Pipeline design note (not built)

- **Split `proveOneShard`** (`backend/core.go`) into two stages joined by a bounded channel:
  - **trace stage:** CPU workers run `traceShard`;
  - **prove stage:** one worker per GPU runs `sys.Prove`.
- **Backpressure:**
  - a traced shard holds about 1–2 GB of host memory, so bound the channel at about 2 shards per GPU;
  - device memory is about 12 GB per shard: one in flight per GPU, plus the next one's r1 upload, fits in 46 GB. The
    upload ahead of the lock exists since `7807632cf` (`gpu.PreloadBase`, at most 3 GiB not yet handed to a prove).
- **CPU-side steps** of a prove (Fiat–Shamir, small verifier actions) run on the prove worker's goroutine. With 2 shards
  in flight per GPU, they overlap with the other shard's GPU work.
- **A first step exists:** with `PROVER_ACCEL=gpu`, `Core.proveShard` already lets one prove at a time onto the GPU
  (`30ee25bb2`), so today's trace-then-prove workers share one GPU. The lock is process-wide; several GPUs need one lock
  per GPU.
- **Streamed checkpoints** feed the trace stage unchanged: the prove stage only sees traced shards.
