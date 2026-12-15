# GPU proving for prover-ray: summary

Status 2026-12-15, branch `exp/root-blowup-wrap` (last GPU change `30ee25bb2`).

- **GPU:** g6e.2xlarge, 1× L40S, PCIe gen4 x8, 8 vCPU.
- **CPU:** r7i.8xlarge, Xeon Platinum 8488C (Sapphire Rapids), 32 vCPU (16 cores), 256 GiB.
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
- **Correctness:** proofs are byte-identical to the CPU prover's on the full shard. The replay test compares them
  against golden bytes.

| Gate | Result |
|---|---|
| A dumped shard reloads, re-proves, same bytes | passed |
| GPU paths are opt-in; the CPU build is unchanged without the tag and without CUDA | passed |
| GPU commit, byte-identical | passed |
| GPU quotient, byte-identical | passed |
| Whole prove on the GPU except Fiat–Shamir, byte-identical | passed |

Progress on the GPU, prove per shard:

| Date | Prove per shard |
|---|---|
| 2026-12-03, first full GPU path | 5.21 s |
| Now | **0.96 s** |

## GPU against our CPU prover

Same shard, same replay test, CPU build without the `gpu` tag (proof bytes equal the golden ones in every CPU run).
The totals include a test-only trace replay: about 0.33 s on the CPU and about 0.2 s on the GPU. CPU: mean of 5 reps,
branch at `9e71b641d`.

| Step | CPU, 32 vCPU | L40S GPU |
|---|---|---|
| Quotient | 1,911 ms | 187 ms |
| Lookup multiplicities | 502 | 147 |
| r1 commit | 635 | 97 |
| r3 commit | 667 | 58 |
| r4 commit | 652 | 55 |
| LogUp Z columns | 637 | 83 |
| Opening | 323 | — |
| **Total per shard** | **5.85 s** | **0.96 s** |

- **Speed per shard:** the GPU is **6.1× faster** than 32 vCPU.
- On the CPU the quotient is a third of the time; on the GPU no single step dominates.
- **Peak host memory:** 30–41 GiB RSS per CPU prove process (the replay holds the 1 GB dump).

### Throughput and cost

A CPU box can prove several shards at once, so the fair comparison is shards per second per dollar, measured with
whole shards in parallel (r7i.8xlarge, 8 reps per worker):

| Box | Config | Shards/s | $/h on-demand | $ per shard |
|---|---|---|---|---|
| r7i.8xlarge | 1 shard × 32 vCPU | 0.171 | ~2.12 | 0.0034 |
| r7i.8xlarge | 2 shards × 16 vCPU | 0.210 | ~2.12 | 0.0028 |
| r7i.8xlarge | 4 shards × 8 vCPU | **0.218** | ~2.12 | **0.0027** |
| **g6e.2xlarge** | 1 shard on the L40S | **1.04** | ~2.24 | **0.0006** |

- Running shards in parallel gains only 28% over one shard on the whole box (0.218 vs 0.171 shard/s).
- Prove only, the GPU is **4.5× cheaper per shard** than the best CPU configuration (4 shards in parallel).
- Prices are on-demand us-east-1 from memory; check before quoting.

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

- **Tracing, on the GPU box.** Tracing takes about 8.3 s of one thread per shard (fast pass plus trace), against a
  0.96 s GPU prove. Keeping one L40S busy needs about 8.6 vCPU of tracing alone, more than the g6e.2xlarge's 8 vCPU,
  before the prover's own host work.
- **On the g6e itself** (AMD EPYC 7R13, 4 physical cores with 2 threads each), tracing is slower and stops scaling at
  the physical cores. `TestZZTraceParallelShards` (`backend/zz_trace_time_test.go`, `mixed:400000`, each worker on a
  different shard):

  | Workers | 1 | 2 | 4 | 6 | 10 |
  |---|---|---|---|---|---|
  | Each trace | 10.3 s | 9.3 s | 11.3 s | 13.8 s | 21.5 s |
  | Shards/s | 0.097 | 0.214 | 0.350 | 0.427 | 0.460 |

  One trace takes 9.7–10.3 s alone here against 7.85 s on the r7i. The box tops out near 0.46 shards/s of tracing,
  under half of what its L40S proves.
- **The prove's own host work is small:**
  - Fiat–Shamir (the round advances) takes 3 ms per shard.
  - The other CPU-side actions take about 4 ms.
  - The GPU steps keep 1–2.6 cores busy while they run.
- **In the production path the GPU prove takes 1.1–1.5 s per shard, not 0.96 s,** with the CPU verification after it
  at 0.37–0.54 s (`TestZZFullProve`, `backend/zz_full_prove_test.go`, 10 `mixed` shards). It is 1.14 s alone and
  1.3 s with tracing running beside it.

## A 2M block end to end, CPU baseline

The dev-partial benchmark (`TestDevPartial_Benchmark`, from `prover-ray/dev-partial-bench-2` at `47502e85a`, not on this
branch) on a real block: `block_amsterdam_52861_2M.ssz`, 171 shards of 500k instructions, real EVM guest, PCS on, every
shard proved and verified. CPU build of this branch at `e8c19f585`, r7i.8xlarge (32 vCPU, 247 GiB).

| | 6 workers | 10 workers |
|---|---|---|
| Fast pass (gogen, once per block, 1 thread) | 107 s | 107 s |
| Shards: trace, then prove and verify, workers in parallel | 1,028 s | 932 s |
| Merges (mock merger: no recursion or final wrap) | 0 s | 0 s |
| **Block** | **1,138 s (19.0 min)** | **1,041 s (17.4 min)** |
| Cost per block, on-demand (~$2.12/h) | **$0.67** | **$0.61** |
| Mean trace per shard | 12.8 s (shard 0: 40.6 s) | 20.5 s (shard 0: 63.1 s) |
| Mean prove and verify per shard | 22.9 s | 33.0 s |
| Throughput | 0.166 shards/s | 0.183 shards/s |
| Peak host memory | 198 GB | 222 GB, with `GOMEMLIMIT=225GiB` |

- Shards take about shards × (trace + prove) ÷ workers: 171 × 35.7 s ÷ 6 = 1,017 s and 171 × 53.5 s ÷ 10 = 915 s.
  Going from 6 to 10 workers slows each shard by 1.5× (they share 32 vCPU), so the block is only 9% faster.
- Ten workers ran with `GOMEMLIMIT=225GiB` to stay inside 247 GiB; its extra GC is part of their times. Ten workers
  without it were not run.
- Prices are from memory: check before quoting.
- The real EVM shards are heavier than `mixed-shard0`: their trace takes 12.8 s with 6 in flight, against 7.85 s for
  `mixed-shard0` alone.
- The fast pass is sequential and the same on any box: 107 s of the block before any shard starts.

### The same block on the GPU

Same benchmark, block and guest, `PROVER_ACCEL=gpu`, on g6e.2xlarge (1× L40S, 8 vCPU, 62 GB), Dec 15, with the two
GPU fixes of `5c36f17c5` and `30ee25bb2`. Each worker still traces a shard and then proves it, but `Core.proveShard`
lets one prove onto the GPU at a time while the others wait.

| | CPU, 10 workers (above) | GPU, 6 workers | GPU, 10 workers |
|---|---|---|---|
| Fast pass | 107 s | 123 s | 123 s |
| Shards | 932 s | 597 s | 559 s |
| **Block** | **1,041 s (17.4 min)** | **723 s (12.0 min)** | **684 s (11.4 min)** |
| Cost per block, on-demand | $0.61 (~$2.12/h) | **$0.45** (~$2.24/h) | **$0.43** |
| Mean trace per shard | 20.5 s | 17.9 s (shard 0: 34.4 s) | 27.2 s (shard 0: 47.0 s) |
| Mean prove and verify per shard, including the wait for the GPU | 33.0 s | 2.8 s (min 2.0 s) | 5.0 s (min 1.9 s) |
| Throughput | 0.183 shards/s | 0.287 shards/s | 0.306 shards/s |
| Peak host memory | 222 GB | 26.7 GB | 32.2 GB |

- **The GPU box does the block 1.5× faster (684 s against 1,041 s) for 30% less money.** It is limited by tracing,
  not by the GPU:
  - its 8 vCPU trace one shard every 3.3 s;
  - a GPU prove and its verification take about 2 s.
- **10 workers beat 6 by only 5%.** Each trace slows from 17.9 s to 27.2 s, because they share 4 physical cores.
- **The fast pass is 18% of the GPU block (123 s),** sequential, before any shard starts. It is slower than on the
  r7i (107 s) because of the slower cores.
- **Shard 0 is the heaviest shard** (618M cells, `ram` at 4,194,304 rows): 8–10 s to prove on the GPU, against about
  1.4 s for the others.
- **With enough tracing cores** (about 14 of this box's, or a separate CPU fleet), the GPU's 2 s per shard and the fast
  pass would give about 171 × 2 s + 123 s ≈ 7.7 min. That is an estimate, not measured.
- **The two fixes this needed:**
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

## Against OpenVM and SP1

| | prover-ray, GPU | OpenVM v2 | SP1 Hypercube |
|---|---|---|---|
| Field, protocol | KoalaBear; univariate STARK, FRI | BabyBear; multilinear: zerocheck, LogUp-GKR, WHIR | KoalaBear; multilinear: zerocheck, LogUp-GKR, jagged PCS, Basefold |
| ISA | RV64 | RV32 | RV64 |
| Committed cells per Fibonacci step | ≈ 5,100 | ≈ 590 | ≈ 175 |
| GPU kernels (from reading their `.cu` sources) | — | comparable to ours | comparable; constraint evaluation in one fused launch, 64-bit Poseidon2 internal layer |
| Public claim | — | ~$0.09 per mainnet block | real-time block proving on a GPU cluster |

- **Kernels are not where we lose.**
  - Our commit hashing, NTT and quotient kernels are within a small factor of theirs.
  - Porting sppark's NTT, the one OpenVM uses, gained 4%, so we dropped it.
  - SP1's two kernel ideas, the fused constraint evaluation and the 64-bit Poseidon2 accumulation, are worth tens of
    percent, not multiples.
- **The gap is the work itself.**
  - We commit 8.7× more cells than OpenVM and 29× more than SP1 for the same computation, which matches the 10–20×
    per-block gap we estimated.
  - About 2/3 of our cells are LogUp Z columns and quotient shares, which neither of them commits.
  - The causes and ideas to cut them are in [issue #4749](https://github.com/LFDT-Lineth/lineth-monorepo/issues/4749).
  - Measured quick win: `GLOBAL_MERGE_BUCKETS=1` cuts our cells by 13%.

Sources and caveats:
- **OpenVM:** cells from its own metrics on its Fibonacci benchmark (v2.1.0).
- **SP1:** cells from its chip widths at commit `dc3047b`, assuming the same 5-instruction loop as ours. It has not been
  run on this workload.
- **Public claims:** theirs, not reproduced here.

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
