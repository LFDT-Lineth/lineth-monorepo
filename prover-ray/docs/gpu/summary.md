# GPU proving for prover-ray: summary

Status 2026-12-16, branch `exp/root-blowup-wrap` (last GPU change `30ee25bb2`).

- **GPU:** 1× L40S, PCIe gen4 x8, on AMD EPYC 7R13:
  - g6e.4xlarge, 16 vCPU (8 cores), 128 GiB: all GPU numbers, as of Dec 16;
  - g6e.2xlarge, 8 vCPU (4 cores), 64 GiB: the earlier runs, kept for comparison.
- **CPU:** Xeon Platinum 8488C (Sapphire Rapids):
  - r7i.12xlarge, 48 vCPU (24 cores), 384 GiB: the per-shard prove and throughput numbers, and the 2M block sections;
  - r7i.8xlarge, 32 vCPU (16 cores), 256 GiB: tracing, and the 2M block for comparison.
- **Workload:** the same full-size shard for the per-shard numbers, `mixed-shard0`: 500,000 instructions from the public
  mixed-loop guest. The block section uses a real 2M block (171 shards) instead.

Tests used for the numbers: `backend/zz_shard_dump_test.go` (dump and replay a shard), `backend/zz_cells_test.go` and
`backend/zz_cols_test.go` (committed cells, module columns and lookups).

## Status

- **On the GPU:**
  - the r1, r3 and r4 commits: Poseidon2 Merkle trees and NTTs, with codewords kept on the device;
  - the global quotient;
  - LogUp Z columns, lookup multiplicities and the grand product;
  - the opening: DEEP, FRI folds, LagrangeEval.
- **Kept on the device between steps:** FRI layers, commit trees, quotient shares and Z columns. The PCIe round trips
  that dominated on Dec 3 are gone.
- **Still on the CPU:**
  - Fiat–Shamir and small verifier-side steps;
  - **tracing**, at about 8.3 s per shard on one thread (7.85 s for the shard, plus 0.42 s of fast pass; measured below).

  Both are sequential: Fiat–Shamir and the verifier-side steps are small chained hashes and checks (about 7 ms per
  shard, too little to gain from the GPU), and tracing is mostly the zkc interpreter re-executing the shard one
  instruction at a time, which is out of scope of the GPU work.
- **Correctness:** proofs are byte-identical to the CPU prover's on the full shard, checked against golden bytes by
  the replay test (`backend/zz_shard_dump_test.go`). The GPU paths are opt-in: without the `gpu` tag and CUDA, the CPU
  build is unchanged.

## GPU against our CPU prover

Same shard, same replay test, CPU build without the `gpu` tag (proof bytes equal the golden ones in every CPU run).
The totals include a test-only trace replay: about 0.33 s on the CPU and about 0.2 s on the GPU. CPU on r7i.12xlarge
(48 vCPU, Xeon 8488C): Dec 16, mean of 5 reps (`PROF_REPS=5 PROF_TIMED=1`, `GOMAXPROCS=48`), built at `5e5bf895e`, proof
bytes equal to the golden ones. GPU on g6e.4xlarge: Dec 16, mean of 5 reps after a warm-up (`PROF_REPS=5 PROF_TIMED=1`), built at
`aa5624f67`, proof bytes equal to the golden ones.

| Step | CPU, r7i.12xlarge (48 vCPU) | L40S, g6e.4xlarge |
|---|---|---|
| Quotient | 1,334 ms | 185 ms |
| Lookup multiplicities | 456 | 149 |
| r1 commit | 433 | 97 |
| r3 commit | 451 | 58 |
| r4 commit | 434 | 55 |
| LogUp Z columns | 393 | 82 |
| Opening | 254 | 71 |
| **Total per shard** | **4.23 s** (3.96–4.41 s) | **0.95 s** |

- **Speed per shard:** the GPU is **4.5× faster** than 48 vCPU.
- **The GPU step times do not depend on the host:** the g6e.4xlarge, with twice the vCPU of the g6e.2xlarge (0.96 s), is
  within 2 ms on every step and 1% on the total (median 0.94 s, min 0.77 s, max 1.28 s). The trace replay inside the total
  is 221 ms on it. Peak host memory of the replay: 7.3 GB.
- On the CPU the quotient is a third of the time; on the GPU no single step dominates.
- **Peak host memory:** 33 GiB RSS for the CPU prove process on the r7i.12xlarge, 37–40 GiB per process in the
  parallel runs below (the replay holds the 1 GB dump).

### Throughput and cost

A CPU box can prove several shards at once, so the fair comparison is shards per second per dollar, measured with
whole shards in parallel. CPU: r7i.12xlarge, Dec 16, the replay test above run as separate processes at once, each
pinned with `taskset` to its share of the cores (whole cores with their hyperthreads) and `GOMAXPROCS` set to match,
8 reps per process (5 for the whole-box row); every proof matched the golden bytes.

| Box | Config | Each prove | Shards/s | $/h on-demand | $ per shard |
|---|---|---|---|---|---|
| r7i.12xlarge | 1 shard × 48 vCPU | 4.23 s | 0.237 | ~3.18 | 0.0037 |
| r7i.12xlarge | 2 shards × 24 vCPU | 7.18 s | 0.278 | ~3.18 | 0.0032 |
| r7i.12xlarge | 4 shards × 12 vCPU | 12.80 s | 0.313 | ~3.18 | 0.0028 |
| r7i.12xlarge | 6 shards × 8 vCPU | 18.54 s | **0.324** | ~3.18 | **0.0027** |
| **g6e.4xlarge** | 1 shard on the L40S | 0.95 s | **1.05** | 3.00 | **0.0008** |

- Running shards in parallel gains 37% over one shard on the whole box (0.324 against 0.237 shards/s): one prove
  cannot keep 48 vCPU busy. Most of the gain comes by 4 shards; 6 add 4% more.
- Prove only, the GPU proves **3.2× more shards per second** and is **3.4× cheaper per shard** than the best CPU
  configuration (6 shards in parallel). The GPU row is the replay above (0.95 s per shard); on the g6e.2xlarge, with
  the same L40S at ~$2.24/h, it was 1.04 shards/s and $0.0006 per shard.
- Prices are on-demand us-east-1: the g6e.4xlarge's $3.0042/h was checked on Dec 16, the r7i.12xlarge's from memory;
  check before quoting.

### Tracing

Measured on r7i.8xlarge with `TestZZTraceProfile` (`backend/zz_trace_profile_test.go`, `mixed:40000`, mean of 5):

| Phase | Time | Threads |
|---|---|---|
| Fast pass (whole guest, ≈ 1 full shard) | 0.42 s | 1 |
| Trace one 500k shard | 7.85 s | 1 |
| Trace-round column assignment (inside the prove; the replay stands in for it) | 0.10 s | parallel |

Where the 7.85 s goes (CPU profile, `TRACE_PROF`, zkc v1.2.37):
- zkc interpreter re-executing the shard from its checkpoint and recording module rows: 61% (~4.8 s). Sequential;
  stays on the CPU.
- Memory trace: 11% (~0.9 s).
- Trace expansion of computed columns (pseudo-inverses ~12%): 23% (~1.8 s). Data-parallel, a GPU candidate. zkc
  hard-codes `WithParallelism(false)` for it in `vm.NewTraceBuilder`.

### What limits throughput now

- **Tracing, on the GPU box.** Tracing takes about 8.3 s of one thread per shard on the r7i (fast pass plus trace),
  against a 0.95 s GPU prove. Keeping one L40S busy needs about 8.6 vCPU of tracing alone, before the prover's own
  host work.
- **On the g6e.4xlarge** (AMD EPYC 7R13, 8 physical cores with 2 threads each), tracing is slower than on the r7i and
  scales well only up to the physical cores. `TestZZTraceParallelShards` (`backend/zz_trace_time_test.go`,
  `mixed:680000`, each worker on a different shard), Dec 16:

  | Workers | 1 | 2 | 4 | 6 | 8 | 10 | 16 |
  |---|---|---|---|---|---|---|---|
  | Each trace | 10.1 s | 9.3 s | 10.4 s | 10.7 s | 11.4 s | 13.1 s | 18.3 s |
  | Shards/s | 0.099 | 0.215 | 0.381 | 0.550 | 0.690 | 0.754 | 0.864 |

  - One trace takes 10.1 s alone here against 7.85 s on the r7i.
  - Throughput grows almost linearly to 8 workers (one per physical core); the second thread of each core adds 25%
    more (0.864 shards/s at 16 workers).
  - Even with all 16 vCPU tracing, the box traces 0.86 shards/s, 82% of the 1.05 shards/s its L40S proves. The
    g6e.2xlarge (4 physical cores) topped out at 0.46 shards/s, under half.
- **The prove's own host work is small:**
  - Fiat–Shamir (the round advances) takes 3 ms per shard.
  - The other CPU-side actions take about 4 ms.
  - The GPU steps keep 1.0–1.9 cores busy while they run.
- **In the production path the GPU prove takes 0.96–1.02 s per shard,** with the CPU verification after it at about
  0.2 s (`TestZZFullProve`, `backend/zz_full_prove_test.go`, 10 `mixed` shards, g6e.4xlarge, Dec 16):
  - 0.96 s alone (1 tracing worker), verification 0.21 s;
  - 1.02 s (0.94–1.17 s) with 6 tracing workers beside it, verification 0.23 s.

  On the g6e.2xlarge, the same took 1.14 s alone and 1.3 s with tracing (verification 0.37–0.54 s): with only 4
  physical cores, the prover's host work competed with the tracers.

## A 2M block end to end, CPU and GPU

The dev-partial benchmark (`TestDevPartial_Benchmark`, from `prover-ray/dev-partial-bench-2` at `47502e85a`, not on this
branch) on a real block: `block_amsterdam_52861_2M.ssz`, 171 shards of 500k instructions, real EVM guest, PCS on, every
shard proved and verified, mock merger (no recursion or final wrap).

- **CPU:** build of this branch at `e8c19f585`, on r7i.8xlarge (32 vCPU, 247 GiB) and, on Dec 16, r7i.12xlarge (48 vCPU,
  371 GiB, the same Xeon 8488C).
- **GPU:** `PROVER_ACCEL=gpu`, g6e.2xlarge (1× L40S, 8 vCPU, 62 GB), Dec 15, with the two GPU fixes of `5c36f17c5` and
  `30ee25bb2`. Each worker still traces a shard and then proves it, but `Core.proveShard` lets one prove onto the GPU
  at a time while the others wait. On Dec 16 also on g6e.4xlarge (the same L40S, 16 vCPU, 124 GiB, AMD EPYC 7R13),
  built at `aa5624f67` (no code change since `30ee25bb2`).

| | CPU r7i.8xlarge, 10 workers | CPU r7i.12xlarge, 10 workers | GPU g6e.2xlarge, 10 workers | GPU g6e.4xlarge, 10 workers |
|---|---|---|---|---|
| Fast pass (once per block, 1 thread) | 107 s | 105 s | 123 s | 122 s |
| Shards: trace, then prove and verify, workers in parallel | 932 s | 695 s | 559 s | 324 s |
| Merges | 0 s | 0 s | 0 s | 0 s |
| **Block** | 1,041 s (17.4 min) | 819 s (13.7 min) | 684 s (11.4 min) | **449 s (7.5 min)** |
| On-demand price | ~$2.12/h | ~$3.18/h | ~$2.24/h | ~$3.00/h |
| Cost per block | $0.61 | $0.72 | $0.43 | **$0.37** |
| Cost per shard (block ÷ 171) | $0.0036 | $0.0042 | $0.0025 | **$0.0022** |
| Mean trace per shard | 20.5 s (shard 0: 63.1 s) | 12.8 s (shard 0: 46.2 s) | 27.2 s (shard 0: 47.0 s) | 16.1 s (shard 0: 31.3 s) |
| **Mean prove and verify per shard (GPU: including the wait for the GPU)** | 33.0 s | 27.3 s | 5.0 s (min 1.9 s) | **2.5 s** (min 1.4 s) |
| Throughput | 0.183 shards/s | 0.246 shards/s | 0.306 shards/s | 0.527 shards/s |
| Peak host memory | 222 GB, with `GOMEMLIMIT=225GiB` | 300 GB, with `GOMEMLIMIT=340GiB` | 32.2 GB | 31.2 GB |

- **The g6e.4xlarge does the block 1.8× faster than the r7i.12xlarge (449 s against 819 s) for 48% less money**
  ($0.37 against $0.72 per block, $0.0022 against $0.0042 per shard). The two boxes cost about the same per hour
  ($3.00 against $3.18); the difference is all speed. Without the r7i.12xlarge's 16.7 s cold-start `execute` (below),
  it is still 1.8× (802 s).
  - **Shards:** 324 s against 695 s, 2.1× faster. Prove and verify take 2.5 s per shard on the GPU, including the
    wait for it, against 27.3 s on the CPU.
  - **Tracing is now the larger part of a GPU shard:** 16.1 s per trace on the g6e.4xlarge's 16 vCPU against 12.8 s on
    the r7i.12xlarge's 48 vCPU, both with 10 in flight.
  - **The fast pass does not speed up:** 122 s against 105 s, on one thread before any shard starts. It is 27% of the
    g6e.4xlarge block.
  - **Host memory:** 31.2 GB peak against 300 GB.
- **The g6e.4xlarge is still mostly limited by tracing, but much less than the g6e.2xlarge:**
  - its 10 workers deliver a traced shard about every 1.9 s: 171 × (16.1 s + 2.5 s) ÷ 10 = 318 s, against 324 s
    measured;
  - a GPU prove and verify takes 1.48 s alone (below), so the L40S works about 80% of the shard phase (259 s of
    324 s) and idles the rest;
  - the first ~19 shards wait longest (4–16 s) because they all finish tracing at once and queue for the GPU;
  - this matches the tracing-scaling test above: 10 workers trace 0.754 `mixed` shards/s, and the real EVM shards
    take about 1.25× as long to trace (below), so about 0.60 shards/s, against the GPU's 0.68 shards/s;
  - with 16 workers the same test traces 0.864 `mixed` shards/s, about 0.69 real shards/s, just enough to keep the
    L40S busy: the block would then take about 6.4 min (below). That is an estimate; 16 workers were not run on the
    block.
- **Where the g6e.4xlarge block's $0.37 goes,** from the prove-only times below (the run did not record GPU busy time):

  | What the box is doing | Cost | Share |
  |---|---|---|
  | L40S proving and verifying (170 × 1.48 s + 7.5 s for shard 0 ≈ 259 s) | $0.22 | 58% |
  | L40S idle, waiting for traced shards (324 s − 259 s) | $0.05 | 14% |
  | L40S idle during execute and the fast pass (124 s) | $0.10 | 28% |

  With the GPU always busy, the block would take about 259 s + 124 s ≈ 6.4 min; the rest is the fast pass.
  Tracing stays a real cost even with the GPU busy: it runs only on the CPU, at about 13 core-seconds per real shard
  on this box (12.9 s alone, measured in the prove-only run below).
  Enough cores per GPU removes the cost of the idle L40S; only faster tracing (parallel column expansion, a faster zkc
  interpreter, about 61% of a trace) lowers the cost of tracing itself.
- **Against the smaller boxes:**
  - the g6e.4xlarge costs 34% more per hour than the g6e.2xlarge but is 1.52× faster (449 s against 684 s), so 12%
    cheaper per shard. With 8 vCPU (4 physical cores), the g6e.2xlarge traces a shard only every 3.3 s (10 workers at
    27.2 s each) while its L40S needs about 1.5 s, so about half of its $0.43 paid for an idle GPU. On `mixed` shards
    its tracing tops out at 0.46 shards/s, against 0.86 on the g6e.4xlarge (above). Shard 0, the fast pass and peak
    memory are the same on both;
  - the r7i.12xlarge is 21% faster than the r7i.8xlarge but 17% dearer per shard ($0.0042 against $0.0036). With 24
    physical cores instead of 16, its 10 tracers no longer slow each other (12.8 s per trace against 20.5 s), but the
    box costs 50% more per hour. Its `execute` step took 16.7 s against 1.2 s on the r7i.8xlarge, probably a cold start
    on the new instance; it is inside the 819 s.
- **On the CPU, shards take about shards × (trace + prove) ÷ workers:** 171 × 53.5 s ÷ 10 = 915 s on the r7i.8xlarge
  and 171 × 40.1 s ÷ 10 = 686 s on the r7i.12xlarge, against 932 s and 695 s measured.
- **The real EVM shards are about 1.25× heavier to trace than `mixed` shards.** On the g6e.4xlarge, a 2M block shard
  takes 12.9 s to trace alone against 10.1 s for a `mixed` shard (1.28×), and 16.1 s with 10 in flight against 13.1 s
  (1.23×). On the r7i.12xlarge it takes 12.8 s with 10 in flight, against 7.85 s for `mixed-shard0` alone on the r7i.
- **Shard 0 is the heaviest shard** (618M cells, `ram` at 4,194,304 rows): 8–10 s to prove on the GPU, against about
  1.4 s for the others.
- Ten CPU workers ran with `GOMEMLIMIT=225GiB` to stay inside 247 GiB; its extra GC is part of their times. Ten workers
  without it were not run.
- Prices are from memory, except the g6e.4xlarge's $3.0042/h (us-east-1, checked Dec 16): check before quoting.
- **The two GPU fixes this needed:**
  - `5c36f17c5` clears the error a failed `cudaMalloc` leaves behind, and drains both device caches before retrying.
    Before it, shard 0 failed with a false `k_combine_shares: out of memory` after other shards had been proved.
  - `30ee25bb2` adds the one-prove-at-a-time lock.

Run it with the harness's two files cherry-picked (`git cherry-pick -n 47502e85a`, then `c.merger.Finalize` →
`c.root.Finalize` and `root: mock` in `benchPCSCore`), the guest built with zig 0.16.0, and the block from this branch's
`riscv-guests/l2_execution/test/testdata`:

```
cd prover-ray/backend
REAL_GUEST_TESTS=1 BENCH_PCS=1 BENCH_SHARD_WORKERS=10 BENCH_BLOCK=block_amsterdam_52861_2M.ssz BENCH_MAX_SHARDS=0 \
  BENCH_RECORD=2M.json go test ./ -run 'TestDevPartial_Benchmark$' -v -count=1 -timeout 0
```

For the GPU, add `PROVER_ACCEL=gpu` and `-tags gpu`. Any number of workers works: they share the GPU one prove at a
time. The runs above used `BENCH_SHARD_WORKERS=10`. Building the guest also needs Nim for Constantine:
`make -C riscv-guests install-constantine-deps`, then `make -C riscv-guests/l2_execution compile`.

## The 2M block, prove only

The end-to-end table above includes tracing, which runs on the CPU on both boxes and is out of scope of the GPU
work. This section times only the prove (and its verification), the part the GPU replaces.

Same benchmark and block, with `BENCH_SHARD_WORKERS=1` and `BENCH_MAX_SHARDS=20`: one worker traces a shard, then proves
and verifies it, so each prove has the whole box to itself, with no tracing beside it and no wait for the GPU. Shards
0–19 of 171. GPU: g6e.4xlarge, Dec 16, built at `aa5624f67`. CPU: r7i.12xlarge, Dec 16, CPU build at `e8c19f585`
(the only non-GPU change since, the GPU prove lock in `core.go`, is off on the CPU).

| | CPU r7i.12xlarge | GPU g6e.4xlarge |
|---|---|---|
| **Prove and verify per shard** (shards 1–19) | **4.55 s** (4.43–4.60 s) | **1.48 s** (1.46–1.94 s) |
| Shard 0 (618M cells) | 11.3 s | 7.5 s |
| Prove throughput | 0.220 shards/s one at a time; **0.277 shards/s** 4 at once (4 × 12 vCPU, 14.5 s each) | 0.68 shards/s (one shard at a time on the L40S) |
| Prove-only time for the 171 shards | ≈ 624 s (10.4 min: (170 × 14.46 s + 39.0 s) ÷ 4) | ≈ 259 s (4.3 min: 170 × 1.48 s + 7.5 s) |
| On-demand price | ~$3.18/h | ~$3.00/h |
| **Cost per shard, prove only** | **$0.0032** (one at a time: $0.0040) | **$0.0012** |
| Cost per block, prove only | ≈ $0.55 | ≈ $0.22 |
| Peak host memory | 56 GB one at a time; 4 × 54 GB 4 at once | 14.6 GB |

- **The GPU times are steady:** 18 of shards 1–19 take 1.46–1.51 s. They include the CPU-side verification after the
  prove (about 0.2 s on `mixed` shards on this box, see `TestZZFullProve` above).
- **The block-level rows extrapolate shards 1–19 to all 171.** Shards from 34 on have about 5% fewer cells (about 251M
  against 266M), so they probably slightly overstate the GPU time.
- **In the end-to-end run, the same prove and verify take 2.5 s on average:**
  - the first ~19 shards finish tracing together and queue for the GPU (4–16 s);
  - after them, 1.74 s on average against 1.48 s alone, as the CPU-side steps share the cores with 10 tracers;
  - the end-to-end GPU run reaches 0.527 shards/s, 78% of the 0.68 shards/s the GPU proves alone: the rest is tracing.
- **The L40S proves a shard 3.1× faster than the whole r7i.12xlarge** (1.48 s against 4.55 s), and at prove-only
  throughput it is 2.5× faster and 2.7× cheaper per shard ($0.0012 against $0.0032).
- **The CPU's 27.3 s in the end-to-end table is not comparable:** it is 10 proves in parallel sharing 48 vCPU with
  10 tracers. The CPU column comes from two kinds of runs:
  - `BENCH_SHARD_WORKERS=1`: one prove with the whole box, as for the GPU above (4.55 s);
  - 4 copies of that run at once, each pinned with `taskset` to 12 vCPU (6 cores and their hyperthreads) with
    `GOMAXPROCS=12`. They do the same shards in step, so their proves overlap: 14.46 s each (13.9–15.0 s, 76 proves),
    so 4 ÷ 14.46 s = 0.277 shards/s, 26% more than one at a time. As in the replay (6 × 8 vCPU, above), a few
    shards in parallel beat one shard on every core.
  - `BENCH_SHARD_WORKERS=4` does not do this: with `BENCH_MAX_SHARDS` set, the harness proves the shards one at a time
    (`benchDevPartial` runs them in parallel only when `BENCH_MAX_SHARDS=0`). A 4-worker run gave the same 4.55 s.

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
   the shapes.

## Pipeline design note (not built)

- **Split `proveOneShard`** (`backend/core.go`) into two stages joined by a bounded channel:
  - **trace stage:** CPU workers run `traceShard`;
  - **prove stage:** one worker per GPU runs `sys.Prove`.
- **Backpressure:**
  - a traced shard holds about 1–2 GB of host memory, so bound the channel at about 2 shards per GPU;
  - device memory is about 12 GB per shard: one in flight per GPU, plus the next one's r1 upload, fits in 46 GB.
- **CPU-side steps** of a prove (Fiat–Shamir, small verifier actions) run on the prove worker's goroutine. With 2 shards
  in flight per GPU, they overlap with the other shard's GPU work.
- **A first step exists:** with `PROVER_ACCEL=gpu`, `Core.proveShard` already lets one prove at a time onto the GPU
  (`30ee25bb2`), so today's trace-then-prove workers share one GPU. The lock is process-wide; several GPUs need one lock
  per GPU.
- **Streamed checkpoints** feed the trace stage unchanged: the prove stage only sees traced shards.
