# GPU prover: plan to upstream `exp/root-blowup-wrap` in reviewable PRs

Status: draft, 2026-12-18. Measurements and their history are in [summary.md](summary.md).

## Summary

The GPU prover on `exp/root-blowup-wrap` should reach `main` as nine PRs. Each PR is under about 1,700 lines and
can be reviewed on its own.

Against `main` (merge base `12c7f4818`, Dec 17), the branch adds 10,057 lines and removes 137, across 67 files. Almost
all of it is new code.

- **What it does:** it proves a shard on one NVIDIA L40S. Its proofs are byte-identical to the CPU prover's.
  - A real 2M shard proves in 0.65 s.
  - A 2M block (206 shards) takes 361 s on a g6e.4xlarge.
- **How it is built:** a CUDA library and Go bindings behind the `gpu` build tag. They plug into the prover through
  optional hooks, which the default build never sets. Without the tag, or without `PROVER_ACCEL=gpu` at run time, the
  prover behaves exactly as on `main`.
- **How to split it:**
  1. First, the hooks that every build compiles. These PRs are small, and their review checks that the CPU path does
     not change.
  2. Then the CUDA code, in the order the prover uses it: commit, opening, quotient, lookups.
  3. Last, the production wiring.

  A CPU-only speed-up of the trace column copy can land first, on its own.
- **What stays out:**
  - the merged-quotient prototype, a protocol change behind `GLOBAL_MERGE_BUCKETS`;
  - the one-off measurement tests;
  - the measurement write-up.

## What can land for the CPU prover now

Only one change on the branch helps the CPU prover today, and it does not depend on the GPU code: the trace column
copy (PR 1 below). It is ready on the branch `perf/prover-ray-column-copy`, taken from `main` at `cf2d1ff36`.

- **What it does:** `zkcdriver/column_copy.go` copies each zkc column by its storage type, instead of one `Get` per
  cell:
  - 8- and 16-bit values go through lookup tables;
  - bit columns are unpacked eight cells at a time, through a table;
  - `StaticArray` columns are copied with `copy`.
- **What it gains:**
  - On real shard 5, the branch's version took 222 ms on one goroutine instead of 2.03 s, and 69 ms on 16 cores
    instead of 243 ms (9.1× less CPU).
  - On 2^20 rows, the PR's version is 10–19× faster than `Get` for bit, 8-bit, 16-bit and field-element columns, and
    1.6× for 32-bit ones.
- **Checks:** `column_copy_test.go` builds every zkc layout, padded or not, and checks each cell against `Get`. It also
  fails if a layout is not read directly, so a zkc release that changes one is caught.
- **On the CPU path the copy runs inside the prove.** So the gain shows up directly in the prove time and in CPU left
  over for the tracers.

Three other untagged pieces are not GPU code, but are not CPU speed-ups either:

- **`PrepareShard` / `AssignPreparedShard`** split the copy from the assignment. This only pays when something is held
  during the prove, such as the GPU lock; the CPU path has no such lock. On `main` nothing would call it, so it ships
  with PR 9, beside the lock.
- **Shard dump and replay** (`wiop/zz_runtime_dump.go`, `backend/zz_shard_dump_test.go`) records a real shard once,
  then replays its prove and compares the proof with golden bytes. It is as useful for profiling and regression
  checks on the CPU prover as on the GPU. It can land, cleaned, as soon as reviewers want it (see the tooling PR).
- **The FRI and compiler hooks** (PRs 2–4) change no CPU behaviour by design. With no backend set, they run
  `main`'s code. One example is the lazy DEEP denominators: on the CPU they are built on first use, which is right
  before they are needed anyway.

The `MergeBuckets` prototype is the only change on the branch that alters the protocol for both provers. It is left
out of this series (see below).

## What the diff contains

`git diff 12c7f4818..exp/root-blowup-wrap` touches 67 files over 60 commits. Grouped by what a reviewer has to check:

| Group | Main files | Lines | Built without `gpu` tag? |
|---|---|---|---|
| Fast trace column copy | `zkcdriver/column_copy.go`, `assignment.go`, `zkcdriver.go` | ~320 | Yes |
| FRI and commitment hooks | `fri/device.go`, `tree.go` (lazy tree), `fri.go`, `fri_prover_state.go`, `commitment.go`, `pcs.go` | ~710 | Yes |
| Device-backed columns | `wiop/common.go`, `wiop_runtime.go`, `wiop_column.go`, `device_preload.go`, `vecprog/export.go`, `pcs/pcs.go`, `manifest.go` | ~330 | Yes |
| Compiler accelerator hooks | `global.go`, `grandproduct/actions.go`, `logderivativesum.go`, `prover_tasks.go` | ~310 | Yes |
| CUDA kernels | `kb.cu`, `kbd.cu`, `kbm.cu`, `kbq.cu`, headers, `Makefile` | ~1,400 | No |
| Go bindings and device memory | `gpu.go`, `device.go`, `commit.go`, `resident.go`, `backend.go`, `stash.go`, `lookup.go`, `preload.go` | ~2,880 | No |
| GPU prover steps | `gpuprog/*`, `quotient_gpu.go`, `eval_gpu.go`, `grandproduct_gpu.go`, `logderiv_gpu.go`, `massign_gpu.go` | ~1,650 | No |
| Production wiring | `backend/core.go` | ~30 | Yes |
| Tests | `gpu_test.go`, `zz_column_copy_test.go`, GPU tests next to each step | ~500 | Mostly no |
| Measurement tooling | `zz_runtime_dump.go`, `zz_timed_prove.go`, `zz_shard_*_test.go`, `zz_nsys_gpu_test.go`, `zz_profiler.go`, `zz_cells`, `zz_cols`, `minimal-elf/zz_mixed.go` | ~1,190 | Mixed |
| Not for `main` | `MergeBuckets` in `global.go`, `recursion_shard_integration_test.go`, `docs/gpu/summary.md` | ~850 | — |

About 1,700 lines change code that every build compiles, and those lines carry the review risk for the CPU prover.
The other ~6,000 only build with `-tags gpu`.

## PR dependency graph

```mermaid
flowchart LR
  subgraph untagged["Untagged: every build compiles"]
    PR1["PR 1 · Column copy<br/>CPU speed-up · ~370"]
    PR2["PR 2 · FRI hooks<br/>~720"]
    PR3["PR 3 · Device columns<br/>~330"]
    PR4["PR 4 · Compiler hooks<br/>~330"]
  end
  subgraph gpu["Built only with -tags gpu"]
    PR5["PR 5 · CUDA foundation<br/>~1,500"]
    PR6["PR 6 · GPU commit, FRI<br/>~1,730"]
    PR7["PR 7 · GPU constraints<br/>~1,550"]
    PR8["PR 8 · GPU lookups<br/>~870"]
  end
  PR9["PR 9 · Production<br/>~300"]
  PR2 --> PR6
  PR5 --> PR6 --> PR7 --> PR8 --> PR9
  PR3 --> PR7
  PR4 --> PR7
  PR1 --> PR9
```

PRs 1–5 depend on nothing, so they can be reviewed at the same time. The GPU code then lands in the order the prover
runs it: 5, 6, 7, 8. Each hook PR is needed only by the GPU PR that uses it.

Arrows that other arrows already imply are left out: PR 7 also needs PR 5, and PR 9 also needs PR 6.

## The PRs one by one

Each PR must build and pass the CPU suite on its own. Untagged PRs must not change a single CPU proof byte.

### PR 1: Fast trace column copy (CPU, ~370 lines)

Ready: branch `perf/prover-ray-column-copy`, commit `9a6eb5ad2`, on `main` at `cf2d1ff36`.

- **Contents:**
  - `zkcdriver/column_copy.go`, called from `assignShardRound` in place of the loop over `Get`;
  - `zkcdriver/column_copy_test.go`: every zkc layout against `Get`, a fallback test and a benchmark.
- **Not in it:** `PrepareShard` / `AssignPreparedShard` (moved to PR 9), the measurement switch and report of
  `zz_column_copy.go`.
- **Why first:** it does not depend on anything else, and it speeds up the CPU prover now.
- **Review focus:** the copy reads zkc's internal storage by reflection. Should a zkc `CopyTo` method replace that?
  (See Open questions.)

### PR 2: FRI and commitment backend hooks (untagged, ~720)

- **Contents:**
  - the `fri.Device` interface and its nil default;
  - the lazy Merkle tree;
  - lazy DEEP denominators;
  - the prover-state and `pcs.go` hooks that let a backend keep columns and trees on the device.
- **Review focus:** with no device set, every path must be the code that `main` runs today. Diff CPU proofs before and
  after.

### PR 3: Device-backed columns (untagged, ~330)

- **Contents:**
  - a `ConcreteVector` that can be backed by device memory;
  - the runtime and column hooks, and `DevicePreload`;
  - the `vecprog` export that the GPU program compiler needs;
  - the device-column paths in `pcs/pcs.go` and `manifest.go`.
- **Review focus:** the exported `vecprog` surface is the smallest one the GPU compiler needs.

### PR 4: Compiler accelerator hooks (untagged, ~330)

- **Contents:** optional accelerator functions, called from `global.go`, `grandproduct/actions.go`,
  `logderivativesum.go` and `prover_tasks.go`, for:
  - the global quotient;
  - Lagrange evaluation;
  - the grand product;
  - LogUp Z, with a batched signature;
  - the multiplicities.
- **Excludes:** the `MergeBuckets` prototype and its `checkMerged` verifier change.
- **Review focus:** each hook falls back to the CPU code when it is not set, or when it declines.

### PR 5: CUDA library foundation (`gpu` tag, ~1,500)

- **Contents:**
  - `kb.cu`: field arithmetic, Poseidon2, leaf hashing, NTT, memory and streams;
  - `Makefile`, with `CUDA_ARCH=sm_89`;
  - `gpu.go`;
  - the buffer pool and stream parts of `device.go`;
  - `gpu_test.go`.
- **Before opening:** fix `TestCommitShapes`, which fails on the branch today.
- **Review focus:**
  - the cgo boundary: pinned memory, stream ownership, frees;
  - each kernel's output against the Go reference in `gpu_test.go`.

### PR 6: GPU commit and device-resident FRI (`gpu` tag, ~1,730; needs 2 and 5)

- **Contents:** `commit.go`, `resident.go`, `backend.go`, `stash.go`, and `kbd.cu` (row gathers, DEEP, folds,
  extension leaves).
- **Can split in two:**
  - 6a, the commit: `commit.go`, `stash.go`;
  - 6b, the opening: `resident.go`, DEEP and folds.
- **Review focus:** the proof bytes equal the CPU's, both for a commit alone and for a full opening.

### PR 7: GPU constraint programs (`gpu` tag, ~1,550; needs 3, 4, 5, 6)

- **Contents:**
  - `gpuprog/*`, which lowers a vecprog program to the device;
  - `kbq.cu`: the interpreter, AoS and planar layouts, selectors, scans;
  - `quotient_gpu.go`, `eval_gpu.go` and `RunPrograms`.
- **Review focus:** the program lowering, the hardest code in the series. Ask for one reviewer who knows `vecprog`.

### PR 8: GPU lookups (`gpu` tag, ~870; needs 7)

- **Contents:**
  - `logderiv_gpu.go`, the batched LogUp Z;
  - `grandproduct_gpu.go` and `massign_gpu.go`;
  - `lookup.go` and `kbm.cu`.
- **Review focus:** the hash-table sizing in `kbm.cu`, and the batch limits (`zBatchBytes`).

### PR 9: Production integration (~300; needs 1, 6, 8)

- **Contents:**
  - `zkcdriver`: `PrepareShard` / `AssignPreparedShard`, which copy and upload a shard's columns before the prove
    (lower their "column copy" log from Info to Debug);
  - `backend/core.go`:
    - one GPU prove at a time, under `gpuProveMu`;
    - the out-of-memory fix;
    - the copy and upload done before the lock is taken;
  - `preload.go`;
  - the `PROVER_ACCEL=gpu` switch.
- **Review focus:**
  - the lock's scope;
  - what happens when the GPU is missing or out of memory;
  - the 3 GiB preload budget.

### Optional: shard replay and profiling tooling

- **Contents:**
  - shard dump and replay: `zz_runtime_dump.go`, `zz_shard_dump_test.go`;
  - the timed prove;
  - the nsys test and `zz_profiler.go`.
- **Recommendation:**
  - Land a cleaned replay early, without the `zz_` prefix. It is the golden-bytes check that PRs 6–9 use, and it is
    useful for the CPU prover too.
  - Keep nsys and the per-step timers on the branch.

## Left out / to clean up

- **`MergeBuckets`** (`bccdd4005`, env `GLOBAL_MERGE_BUCKETS`): it merges quotient buckets and changes the verifier,
  through `checkMerged`. That is a protocol change. It needs its own write-up and soundness review, not a place in a
  performance series.
- **`recursion_shard_integration_test.go`:** a recursion benchmark that has nothing to do with the GPU. Drop it, or
  send it on its own.
- **`docs/gpu/summary.md`:** a measurement log.
  - Move the lasting parts (setup, how to run, limits) into a short `docs/gpu/README.md`, with PR 9.
  - Keep the log on a wiki.
- **`zz_` files:** rename the ones that land, and delete the others: `zz_cells`, `zz_cols`,
  `minimal-elf/zz_mixed.go`, `zz_shard_prof_test.go`.
- **Before each PR:**
  - Rebase onto the current `main`. `main` proves 1M shards; the branch was measured on 2M shards.
  - Run `go vet` with and without `-tags gpu`.
  - Remove the env knobs that were only there to experiment.

## Testing and CI

| Check | Applies to | Where |
|---|---|---|
| Full CPU test suite; CPU proof bytes unchanged | PRs 1–4, 9 | Existing CI |
| `go vet` and build with `-tags gpu` | PRs 5–9 | New CI job on a CUDA devel image; compiling needs no GPU |
| `gpu` package kernel tests, against the Go reference | PRs 5–8 | By hand, on a g6e (L40S) |
| Real-shard replay: proof bytes equal the golden ones | PRs 6–9 | By hand, on a g6e |
| 2M-block benchmark: all shards verify; time and peak memory | PR 9 | By hand on a g6e, result pasted in the PR |

The golden-bytes replay is the strongest check: a GPU proof that differs from the CPU proof by one byte fails it. Each
GPU PR should paste its replay output and its median prove time.

## Open questions

1. **Who reviews the CUDA code?** PRs 5–8 need someone who reads CUDA and cgo.
2. **A GPU CI runner:** do we pay for a g6e runner, so the replay and kernel tests run on each PR?
3. **zkc `CopyTo`:** can zkc add a bulk-read method, so that PR 1 no longer reads its internal storage by
   reflection?
4. **How to turn the GPU on:** the `PROVER_ACCEL` env var, or a prover config field? Today the hooks are set in
   `init`, from the env.
5. **1M shards:** `main` proves 1M shards. The device memory, `zBatchBytes` and the 3 GiB preload budget were all tuned
   at 2M, and need measuring again.
6. **Logging:** is one Info line per shard for the column copy (PR 9) acceptable, or should it go to Debug?
