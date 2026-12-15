# GPU proving for prover-ray: summary

Status 2026-12-15, branch `exp/root-blowup-wrap` (18 commits, last `216f6ca2a`).

- **GPU:** g6e.2xlarge, 1× L40S, PCIe gen4 x8, 8 vCPU.
- **CPU:** r7i.16xlarge, Sapphire Rapids, 64 vCPU.
- **Workload:** the same full-size shard for every number below, `mixed-shard0`: 500,000 instructions from the public
  mixed-loop guest.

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
  - **tracing**, at about 7 s per shard on one core.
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

Same shard, same replay test. The totals include a test-only trace replay: about 0.35 s on the CPU and about 0.2 s on
the GPU.

| Step | CPU, 8 cores | CPU, 16 cores | CPU, 64 cores | L40S GPU |
|---|---|---|---|---|
| Quotient | 3,104 ms | 1,662 ms | 1,086 ms | 187 ms |
| Lookup multiplicities | 640 | 466 | 422 | 147 |
| r1 commit | 1,048 | 588 | 335 | 97 |
| r3 commit | 914 | 534 | 358 | 58 |
| r4 commit | 914 | 528 | 351 | 55 |
| LogUp Z columns | 796 | 431 | 279 | 83 |
| **Total per shard** | **8.64 s** | **5.09 s** | **3.62 s** | **0.96 s** |

- **Speed:** the GPU is **3.8× faster than 64 cores**, and 9× faster than 8 cores.
- **Cost per shard:**
  - GPU: about **$0.0006**, at $2.24/h on-demand.
  - CPU: about **$0.004**, at about $4.2/h on-demand (estimate).
  - Roughly **7× cheaper** on the GPU.
- **Scaling:** the CPU stops scaling well past 16 cores, and the quotient is a third of its time at every core count. On
  the GPU no single step dominates.
- **What limits throughput now:**
  - Tracing stays on the CPU at about 7 s per shard per core.
  - Keeping one L40S busy at about 1 s per shard needs about 8 tracing cores.
  - The g6e.2xlarge's 8 vCPUs are just enough for that. Measure a box with more cores per GPU, such as a g6e.12xlarge
    (48 vCPU, 4× L40S), before scaling out.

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
  in flight per GPU, they overlap with the other shard's GPU work. That needs the GPU paths to lock per GPU instead of
  using the current process-wide state.
- **Streamed checkpoints** feed the trace stage unchanged: the prove stage only sees traced shards.
