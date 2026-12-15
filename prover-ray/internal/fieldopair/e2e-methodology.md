# How the field-accelerator benchmark works

This explains `TestFieldOp_EndToEnd`, in `prover-ray/backend/fieldop_e2e_bench_test.go` and `fieldop_e2e_profile_test.go`. It covers what the test runs, what it measures and how, and which runs are behind the two reports:

- [e2e-report.md](e2e-report.md): the time and memory of proving whole blocks, with and without the accelerator.
- [trace-profile.md](trace-profile.md): where a shard's cells go.

## The question

The field accelerator (FA) is one RISC-V instruction, ECALL 0xF0, that does a field MUL, DIV or SQRT modulo a 256- or 384-bit prime. Its AIR (`field.zkc`, from arithmetization PR #4495) checks the result with one `mulmod_384`, which prover-ray proves with its NonNative gadget.

The accelerator cuts both ways:

- **It removes guest instructions.** Constantine's field arithmetic becomes one call, so there are fewer shards to prove.
- **It adds columns to the AIR.** Every shard proof is wider, and so is the leaf program that verifies them.

The benchmark proves the same blocks with and without the FA, through the same pipeline production uses, and measures both effects.

## What is compared

| Mode | AIR | Guest |
|---|---|---|
| `baseline` | the pinned arithmetization | `l2_execution` built with `CTT_FIELD_ACCEL=false` |
| `field-op` | the same, plus `field.zkc` (package `internal/fieldopair`) | built with `CTT_FIELD_ACCEL=true`: Constantine's field mul, inv and sqrt call the FA |
| `field-op-nofa` (optional) | with the FA | the baseline guest: the cost of the columns alone |

- **The guests.** Both ELFs come from one checkout and the same Constantine commit, so they differ only by the accelerator. Each run records the ELF's SHA-256.
- **The blocks.** `stateless_input` (no ecrecover), and `block_amsterdam` 175k, 786k, 500k and 2M (5 to 35 ecrecovers). 17M is left out: its shard 0 exceeds the column limit.

## One run, step by step

A **run** is one mode on one block. The test runs every block × mode, each in a new process of the test binary (`FIELDOP_E2E_RUN=<mode>/<block>`). That has three effects:

- each run starts with an empty heap;
- its peak memory is its own;
- a run killed for lack of memory doesn't take the others down.

The child saves its JSON record after every step, so a killed run still leaves what it did.

```mermaid
flowchart TD
  subgraph setup [Setup: one-off, not in the total]
    A[Compile the AIR] --> B[Compile the shard system]
    B --> C[Compile the leaf, internal and root programs]
    C --> D[gogen warm-up: build the execute and fast-pass binaries]
  end
  subgraph block [The block: timed]
    E[Execute the guest] --> F[Fast pass: cut into shards]
    F --> G[Shards, N at a time:<br/>trace, prove, verify]
    G -- each shard proof --> R[Reducer: leaf merge of 3 shards,<br/>internal merge of 6 nodes]
    G --> H[Tail: the merges left, then the root]
    R --> H
    H --> I[Check the root's public inputs<br/>against the executed output]
  end
  setup --> block
```

### Setup

The setup is one-off work, timed apart and left out of the block's total.

1. **Compile the AIR.** The zkc sources become a constraint system: `embedded.CompiledBinaryFile` with `fieldopair.CompileOptions(mode)`.
2. **Compile the shard system.** This is the R5 machine as a `wiop` system, compiled as the full prover mode compiles it:
   - the message bus, without shared randomness;
   - the lookups, as log-derivatives;
   - the global quotient;
   - the size-oblivious PCS, with the program key check (`pcs.CommitmentCheck`).

   This step records the committed columns and the opened width W, and writes the columns CSV.
3. **Compile the recursion programs** (`recursionguests/node`):
   - the leaf verifies 3 shard proofs;
   - the internal program verifies 6 leaf or internal proofs;
   - the root verifies 1 node, compiled for the Zig verifier.

   This step records each program's cells per proof and every chip's rows. The largest chip must stay under 2^22 rows, or the leaf would have to drop to 2 shard proofs.
4. **gogen warm-up.** Execute and the fast pass run once to build the Go binaries that gogen generates, so the block's steps don't pay for those builds.

### The block

The block's steps are timed, and the **Total** is their sum.

1. **Execute.** Runs the guest on the block's input with gogen. The output hash is kept for the last check.
2. **Fast pass.** A fast execution that records a checkpoint every 500,000 instructions: one per shard. It gives the shard count, and lets each shard be traced on its own later.
3. **Shards.** Up to `FIELDOP_E2E_WORKERS` shards at a time (10 by default, 1 for sequential runs). For each shard:
   1. **trace:** build the shard's zkc trace from its checkpoint;
   2. **check** that every module fits the column limit;
   3. **count the FA calls** by field and operation, from the rows of the `hint_field_op_384` module;
   4. **prove** with the PCS, then **verify** the proof natively. The heights of the proof's modules are read here, for the profile;
   5. **hand the proof** to the production conglomeration `Reducer`.

   The Reducer merges as soon as it can, one merge at a time as in production:
   - 3 shard proofs make a leaf merge;
   - 6 nodes make an internal merge.

   A merge is timed in five parts:
   1. build the inputs;
   2. execute the in-machine verifier;
   3. trace;
   4. prove;
   5. verify.
4. **Tail.** After the last shard, the merges left, then the root merge.
5. **Check.** The root's public inputs must carry the guest output hash the execute step produced.

## What is measured

| Quantity | How | Where it lands |
|---|---|---|
| Wall time of each step (execute, fast pass, shards, tail) | timer around the step; the merges overlap the shards step | record `steps`; report "Total (wall)" |
| Work (CPU-time-like) | Σ over shards of trace + prove, plus Σ over merges: the cost whatever overlaps | report "Work" |
| Trace and prove time per shard | per shard | record `shards` |
| Time per merge, by part | inputs, exec, trace, prove, verify, and start time | record `merges` |
| Peak memory per step | GC first, reset the peak, read it after (`/proc`, Linux only) | record `steps` |
| Peak memory per run | the child process's max RSS | record `processPeakGb` |
| Shards and instructions | fast pass; `interpreter` rows | record, modules CSV |
| FA calls | rows of `hint_field_op_384`, by field × op (MUL, DIV, SQRT) | record `fieldOps` per shard |
| Shard system size | committed columns, and W = Σ felts per row (an extension column counts 6) | record `columns`, `width`; columns CSV |
| Recursion programs' size | cells per proof, rows of every chip | record `programs` |
| zkc trace cells per shard | rows × columns of every zkc module, as zkc counts them | record `cells` |
| Committed cells per shard | the profile (below) | record `committedCells`; modules CSV |

### The trace profile

**Committed cells** are what a shard proof actually commits. For every committed column except the precomputed ones (which the key commits once), add the column's module height × its felts per row (1, or 6 for an extension column).

- **Why it's needed.** zkc's cell count misses two thirds of this. prover-ray adds columns to each module: quotients, log-derivative accumulators, lookup multiplicities and NonNative digits. It also pads each module to a power of two.
- **Where the columns live.** Every column a compiler adds lives in the zkc module it serves, so it has that module's height.

A module's height in a proof is found in one of three ways:

1. **Proving runs** read it from the proof's runtime, at no extra cost.
2. **Trace-only runs** (`FIELDOP_E2E_TRACE_ONLY=1`) compute it from the trace. A dynamic module's height is the next power of two of its zkc rows, at least its minimum size; a static module's is fixed. They don't prove anything.
3. **The check.** On the first shard of each trace-only run, the model above is compared with a real runtime. That runtime is a copy of the shard system compiled without the PCS (the PCS adds no column), run up to the round that fixes the module sizes. The run fails if the two differ.

`FIELDOP_E2E_UNPADDED=1` turns zkc's own padding off, so the zkc rows are each module's **logical** rows: the rows the execution really fills. The committed heights don't change. The difference between the two is the padding.

Each column is classified by its path and round:

| Kind | What it is |
|---|---|
| `zkc` | zkc's own columns |
| `zkc-native` | zkc columns of the native modules |
| `nonnative` | NonNative digits and carries |
| `lookup-multiplicity` | lookup multiplicities |
| `logderiv-accumulator` | log-derivative accumulators |
| `bus-grand-product` | the message bus's grand product |
| `quotient` | quotients |
| `precomputed` | fixed tables, which the key commits once |

The two CSVs:

- **`<mode>-<block>.columns.csv`:** one row per column, with its module, kind, round, felts and whether a proof commits it.
- **`<mode>-<block>.modules.csv`:** one row per shard × module × kind, with the zkc rows and columns, the committed rows, and the committed cells.

The Python scripts that turn them into the report's tables are in `prover-ray/fieldop-e2e/profile-20261209/scripts/`:

| Script | What it gives |
|---|---|
| `columns_summary.py` | W by kind and by module, baseline vs field-op |
| `modules_analysis.py` | committed cells by kind; call vs no-call shards; whole-block totals by module |
| `unpadded_analysis.py` | logical rows, padding, instructions removed per call, rows per instruction by class |
| `class_breakdown.py` | each class of shard by module group, committed and logical |
| `call_cost.py` | felts per row of the main modules, the cost of one call, the fixed cost per shard |
| `instr_analysis.py` | the instruction mix of each shard |

## The runs behind the reports

| Date | Machine | Code | Settings | Used for |
|---|---|---|---|---|
| 2026-12-04 | AWS r8a.24xlarge (96 vCPUs, 742 GiB) | main `54b9a7d9de` + harness | 5 blocks × 2 modes, proving and recursion, 10 workers | the parallel tables of the e2e report |
| 2026-12-04 | same | same | same, 1 worker | the sequential tables; the prove time per shard class in the trace profile |
| 2026-12-09 | MacBook (12 cores) | rebased on main `0f9666c9d9` | `SETUP_ONLY`, both modes | the recursion programs' sizes after the rebase: does a leaf of 3 still fit? |
| 2026-12-09 | same | same | `TRACE_ONLY`, `stateless_input` | the profile's first check |
| 2026-12-09 | same | same | `TRACE_ONLY`, 500k, 1 worker | committed cells per shard |
| 2026-12-09 | same | same | `TRACE_ONLY` + `UNPADDED`, 500k and 2M, 1 worker | logical rows: the cost of a call, the shard classes |

- **Proofs.** The 12-09 runs prove nothing. They compile, trace and count, which this laptop can do. Sizes and counts don't depend on the machine, so they hold on AWS. Times do depend on it, so all the times in the reports come from AWS.
- **Guests.** The guests were built on each machine, and the C code in the guest is compiled by that machine's own clang and Nim. So the ELFs differ, and a block can have up to 3 more shards on AWS (500k baseline: 52 there, 50 here). Compare the two machines per class of shard, not shard by shard.

## Limits

- **Not sound, for cost only.** The shard system has no shared randomness, as in the full prover mode. This is the same in both modes.
- **The root proof is verified in Go.** It is compiled with the Zig verifier's options, but the Zig verifier itself doesn't run.
- **The setup is left out of the total.** It is one-off: the AIR, the shard system and the programs are compiled once per deployment.
- **Peak memory is read on Linux only.** It shows −1 on macOS.
- **With 10 workers, shard prove times depend on which shards overlap.** Use the sequential run to compare shards.
- **Each configuration ran once.** The spread across a block's shards is the noise estimate.
- **The profile's proving path hasn't run on a real block yet.** That path reads the module heights from the proof; it has only run in the small-system unit test. The trace-only runs used the size model, checked against a runtime. The next AWS run will be its first real run: check that its committed cells match the trace-only ones for the same ELF.

## How to run it

From `prover-ray/backend`, with Go on the PATH (gogen builds Go binaries). First build the two guests from one checkout:

```sh
make -C riscv-guests/l2_execution compile CTT_FIELD_ACCEL=false   # copy zig-out/bin/evm_execution_guest to $ELF_NOFA
make -C riscv-guests/l2_execution compile CTT_FIELD_ACCEL=true    # copy it to $ELF_FA
```

| What | Settings | Time |
|---|---|---|
| Everything (AWS) | `REAL_GUEST_TESTS=1 FIELDOP_E2E_DIR=$DIR FIELDOP_E2E_ELF_BASELINE=$ELF_NOFA FIELDOP_E2E_ELF_FIELDOP=$ELF_FA` | about 20 min for 5 blocks × 2 modes (12-04) |
| Sequential | add `FIELDOP_E2E_WORKERS=1` | about 75 min |
| Does the leaf still fit? | add `FIELDOP_E2E_SETUP_ONLY=1` | under a minute per mode |
| Shard counts | add `FIELDOP_E2E_FASTPASS_ONLY=1` | minutes |
| Trace profile (laptop) | add `FIELDOP_E2E_TRACE_ONLY=1 FIELDOP_E2E_WORKERS=1`, optionally `FIELDOP_E2E_UNPADDED=1`, `FIELDOP_E2E_SHARDS=0-9,40`, `FIELDOP_E2E_BLOCKS=…` | about 8 s per shard |

```sh
go test . -run '^TestFieldOp_EndToEnd$' -v -timeout 0 -count=1 2>&1 | tee $DIR/console.log
```

Other settings:

| Setting | Effect |
|---|---|
| `FIELDOP_E2E_MODES` | which modes to run |
| `FIELDOP_E2E_RECURSION=mock` | no recursion |
| `FIELDOP_E2E_PCS=0` | check the shards' constraints instead of proving them, as dev-partial does |
| `FIELDOP_E2E_SHARD_SIZE` | instructions per shard |
| `FIELDOP_E2E_MERGES_IN_FLIGHT` | merges at a time |
| `FIELDOP_E2E_ROOT=gnark` | compile the root for the gnark verifier |
| `FIELDOP_E2E_GOGEN=0` | execute and fast-pass on the interpreter |

`$DIR` gets:

- `report.md`: the side-by-side tables;
- `e2e.jsonl`: one record per run;
- per run, its `.json` record, its `.log`, and the two profile CSVs.
