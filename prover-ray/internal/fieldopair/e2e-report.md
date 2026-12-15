# The field accelerator end to end, with recursion

The results of `TestFieldOp_EndToEnd` (`prover-ray/backend/fieldop_e2e_bench_test.go`) on AWS on 2026-12-04, for issue #4526. Rerun the test to reproduce the raw records (`e2e.jsonl` and each run's log). The DIV-hint optimisation is in [divhint/README.md](https://github.com/LFDT-Lineth/lineth-monorepo/blob/099445dc04cc8929366bedfe5ba06cf5f07aa810/prover-ray/internal/fieldopair/divhint/README.md).

## Update 2026-12-04: the field accelerator end to end, with recursion (main at `54b9a7d9de`)

### Summary

- The field accelerator (field-op) makes every block with ecrecovers faster: 1.20× to 1.95× sequentially and 1.12× to 1.84× with 10 shards in parallel, with 21% to 54% fewer shards. On stateless_input, which has no ecrecover, the time doesn't change (35s sequentially, 22s → 23s in parallel).
- Why: with the accelerator, each ecrecover runs about 0.7M fewer guest instructions (1.4 to 1.6 shards of 500,000), which saves about 11 s of sequential time. The accelerator's costs are small next to that:
  - The shard system has 48% more committed columns, but a shard costs the same to prove (median 1.31 s → 1.33 s) and to trace (stateless_input: 8.1 s → 8.0 s).
  - The leaf program commits 13% more cells, so a leaf merge takes 2.73 s → 3.33 s (+22%). Internal and root merges don't change. With one shard at a time, the merges overlap the shards and only add 0.3% to 1.8% to the total time of the ecrecover blocks.
  - Each ecrecover makes only 3 DIV and 1 SQRT calls, whose hints cost about 0.09 s of trace each. On 2M that is about 12 s of the 11m55s of tracing.
- Peak memory doesn't change much sequentially (-9% to +15%). In parallel it is the same or up to 41% higher (786k: 238.5 → 335.8 GiB). The parallel peak depends on which of the 10 shards in flight happen to overlap, and isn't even monotonic in block size for the baseline.
- 10 shards in parallel are 3.9× to 4.4× faster than one at a time on the ecrecover blocks. Field-op gains a little less (3.86× to 4.18× vs 4.15× to 4.39×): it has fewer shards to spread, and on 175k, 786k and 2M its tail is 4 s to 11 s longer. The tail is the merges left after the last shard, which run one at a time.
- Tracing is 82% to 83% of the sequential time in both modes and proving 16%; execute and the fast pass together are under 0.5%.
- Both modes use the Constantine fork's master. Its [constantine#11](https://github.com/Consensys-Incorporated/constantine/pull/11) alone, which applies without the accelerator, already cuts 18% to 36% of the shards of main's guest (2M: 202 → 150). The accelerator then cuts another 19% to 52% (2M: 150 → 101), on guests built on the same machine.
- Not run: 17M and PCS off. Every shard is proved with the PCS, and every merge is proved and verified.

### Compared with the 2026-11-26 report

| Block | Shards (11-26 → baseline → field-op) | Sequential (11-26 → baseline → field-op) | Parallel, 10 workers (11-26 → baseline → field-op) | Peak memory, parallel (11-26 → baseline → field-op) |
|---|---|---|---|---|
| stateless_input | 3 → 3 → 3 | 29s → 35s → 35s | 20s → 22s → 23s | 40.8 → 65.4 → 65.5 GiB |
| 175k | 39 → 38 → 30 | 6m2s → 5m21s → 4m27s | 1m16s → 1m17s → 1m9s | 170.9 → 277.5 → 293.9 GiB |
| 786k | 65 → 60 → 46 | 9m55s → 8m21s → 6m37s | 2m3s → 1m56s → 1m42s | 187.8 → 238.5 → 335.8 GiB |
| 500k | 69 → 52 → 24 | 10m6s → 7m12s → 3m42s | 2m9s → 1m43s → 56s | 170.3 → 239.5 → 238.1 GiB |
| 2M | 171 → 153 → 103 | 26m3s → 20m39s → 14m21s | 5m11s → 4m42s → 3m26s | 196.3 → 311.5 → 367.4 GiB |
| 17M | 977 → not run | 2h52m → not run | 33m → not run | 380.5 GiB → not run |

- The 11-26 runs checked the shards with the PCS off and used a mock merge. These runs prove every shard and every merge, and still take about as long or less; only stateless_input is slower (29s → 35s sequentially). The gogen fast pass (#4717) paid for it: the fast pass was about 25% of the parallel time on 11-26, and is now 0.2% of the work (4.6 s on 2M).
- On 11-26, 2M with the PCS on (no recursion) took 5m57s with a 328.3 GiB peak. It now takes 4m42s with recursion, with a 311.5 GiB peak.
- The baseline has fewer shards than on 11-26 (500k: 69 → 52) because it is not main's guest. Main pins Constantine `19036653`; both guests here use the fork's master `47267e2`. With the accelerator off, the only fork change between the two pins that applies is [constantine#11](https://github.com/Consensys-Incorporated/constantine/pull/11) (clang optimises the `mem*` calls in the freestanding build), which takes about 1.5 shards off each ecrecover. The fast pass, on guests built on one Mac from main and from this branch:

| Block | Main's guest (Constantine `19036653`) | Baseline (`47267e2`, accelerator off) | Field-op (`47267e2`, accelerator on) |
|---|---|---|---|
| stateless_input | 3 | 3 | 3 |
| 175k | 45 | 37 (-18%) | 30 (-19%) |
| 786k | 74 | 59 (-20%) | 45 (-24%) |
| 500k | 78 | 50 (-36%) | 24 (-52%) |
| 2M | 202 | 150 (-26%) | 101 (-33%) |

All three guests were built on the same Mac. Each change is from the column to its left. Built on AWS, the same sources give up to 3 more shards (baseline 38, 60, 52, 153; field-op 30, 46, 24, 103). Zig 0.17.1 is pinned, but the guest's Constantine code is compiled by the build host's own clang and Nim (here Homebrew clang 21.1.8 and Nim 2.4.0), so the ELFs differ between hosts. The 11-26 counts come from AWS builds, so compare main's guest with them only roughly. Still, 2M going from 171 to 202 is well beyond the difference between hosts, and is worth a separate look: Zig 0.17.1 (#4675) and the accelerator refactoring (#4670) landed since.

### Environment

- Machine: r8a.24xlarge, 96 vCPUs (AMD EPYC 9R45), 742 GiB. Go 1.27.4, GOMAXPROCS 96.
- Code: branch `prover-ray/bench-fieldop-recursion` at `276a8831c8`, which is main `54b9a7d9de` (with #4690, the in-machine verifier, and #4717, gogen) plus the field-op AIR and the harness. The test is `TestFieldOp_EndToEnd` in `prover-ray/backend/fieldop_e2e_bench_test.go`.
- Modes:
  - **baseline**: the pinned arithmetization, and the guest built with `CTT_FIELD_ACCEL=false`.
  - **field-op**: the arithmetization with the field accelerator (`internal/fieldopair`, from arithmetization PR #4495: ECALL 0xF0, one `mulmod_384` per call), and the guest built with `CTT_FIELD_ACCEL=true`. Constantine's mul, inv and sqrt in each field go to the accelerator.
  - Both guests come from the same checkout, built with Zig 0.17.1 and the Constantine fork's master `47267e2` (main pins `19036653`). The formulas are projective. The unmerged affine branch (`perf/affine-for-accelerated`) is left out: it trades MULs for DIVs, and #4495's DIV hint costs about 0.09 s of trace. An extended-Euclid DIV hint cuts that about 10×; see [divhint/README.md](https://github.com/LFDT-Lineth/lineth-monorepo/blob/099445dc04cc8929366bedfe5ba06cf5f07aa810/prover-ray/internal/fieldopair/divhint/README.md).
- Shards of 500,000 instructions, each proved with the size-oblivious PCS and verified natively.
- Recursion: the production conglomeration Reducer (a leaf merges 3 shard proofs, an internal node merges up to 6 nodes, 1 merge in flight). The merges use the production node programs with the in-machine verifier, and the root is compiled for the Zig verifier. Every merge is proved and verified, alongside the shards.
- Execute and the fast pass run with gogen; shard tracing runs on the interpreter.
- Not sound, for cost only: the shard system drops `risc5.ProgramVKChecker`, which the in-machine verifier can't run yet, and has no shared randomness. This is the same in both modes.
- The total time is the wall time from execute to the root proof. The one-off setup (compiling the AIR, the shard system and the recursion programs, and the gogen builds) is left out. The work is every step's time added up.

### Results: sequential (`shard_workers = 1`)

| Block | Mode | Shards | Result | Total time | Execute | Fast pass (time, peak memory) | Trace per shard | Prove per shard | Trace + prove (all shards) | Merges (leaf + internal + root) | Merge (all) | Peak memory (whole block) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| stateless_input | baseline | 3 | pass | 35s | 0.1 s | 0.2 s, 8.4 GiB | 8.1 s | 2.0 s | 30s | 1 + 0 + 1 | 5s | 71.0 GiB |
| stateless_input | field-op | 3 | pass | 35s | 0.1 s | 0.2 s, 9.2 GiB | 8.0 s | 1.9 s | 30s | 1 + 0 + 1 | 6s | 64.9 GiB |
| 175k | baseline | 38 | pass | 5m21s | 0.2 s | 1.0 s, 9.8 GiB | 6.9 s | 1.4 s | 5m15s | 13 + 2 + 1 | 41s | 104.5 GiB |
| 175k | field-op | 30 | pass | 4m27s | 0.2 s | 0.8 s, 10.2 GiB | 7.3 s | 1.4 s | 4m23s | 10 + 1 + 1 | 37s | 108.3 GiB |
| 786k | baseline | 60 | pass | 8m21s | 0.3 s | 1.6 s, 10.7 GiB | 6.9 s | 1.3 s | 8m16s | 20 + 3 + 1 | 1m1s | 105.0 GiB |
| 786k | field-op | 46 | pass | 6m37s | 0.3 s | 1.2 s, 10.8 GiB | 7.1 s | 1.4 s | 6m30s | 16 + 2 + 1 | 58s | 120.9 GiB |
| 500k | baseline | 52 | pass | 7m12s | 0.3 s | 1.4 s, 10.5 GiB | 6.8 s | 1.4 s | 7m6s | 18 + 3 + 1 | 56s | 110.4 GiB |
| 500k | field-op | 24 | pass | 3m42s | 0.2 s | 0.7 s, 10.0 GiB | 7.6 s | 1.4 s | 3m37s | 8 + 1 + 1 | 31s | 105.4 GiB |
| 2M | baseline | 153 | pass | 20m39s | 0.6 s | 4.4 s, 15.4 GiB | 6.7 s | 1.3 s | 20m31s | 51 + 9 + 1 | 2m34s | 119.2 GiB |
| 2M | field-op | 103 | pass | 14m21s | 0.5 s | 3.1 s, 13.7 GiB | 6.9 s | 1.3 s | 14m12s | 35 + 6 + 1 | 2m7s | 121.0 GiB |

The merges run alongside the shard being traced, one at a time. "Merge (all)" is their time added up, most of which overlaps the shards.

### Share of the total time per step (sequential)

| Block | Mode | Execute | Fast pass | Trace (all shards) | Prove (all shards) | Merge (after the last shard, root) | Other |
|---|---|---|---|---|---|---|---|
| stateless_input | baseline | 0.3% | 0.5% | 70.1% | 17.1% | 12.0% | 0.0% |
| stateless_input | field-op | 0.3% | 0.5% | 68.9% | 16.4% | 13.9% | 0.0% |
| 175k | baseline | 0.1% | 0.3% | 82.0% | 16.1% | 1.5% | 0.0% |
| 175k | field-op | 0.1% | 0.3% | 82.1% | 16.1% | 1.4% | 0.0% |
| 786k | baseline | 0.1% | 0.3% | 82.8% | 16.1% | 0.7% | 0.0% |
| 786k | field-op | 0.1% | 0.3% | 82.3% | 16.0% | 1.4% | 0.0% |
| 500k | baseline | 0.1% | 0.3% | 82.0% | 16.5% | 1.1% | 0.0% |
| 500k | field-op | 0.1% | 0.3% | 82.2% | 15.6% | 1.8% | 0.0% |
| 2M | baseline | 0.1% | 0.4% | 83.0% | 16.3% | 0.3% | 0.0% |
| 2M | field-op | 0.1% | 0.4% | 83.1% | 15.8% | 0.6% | 0.0% |

### Results: parallel (`shard_workers = 10`)

| Block | Mode | Shards | Result | Total time | Execute | Fast pass (time, peak memory) | Trace per shard (10 at once) | Prove per shard (10 at once) | Trace + prove + merge (all shards) | Tail (last merges, root) | Merges (leaf + internal + root) | Peak memory (whole block) |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| stateless_input | baseline | 3 | pass | 22s | 0.1 s | 0.2 s, 8.4 GiB | 8.4 s | 2.1 s | 17s | 4.6 s | 1 + 0 + 1 | 65.4 GiB |
| stateless_input | field-op | 3 | pass | 23s | 0.1 s | 0.2 s, 9.2 GiB | 8.4 s | 2.0 s | 17s | 5.1 s | 1 + 0 + 1 | 65.5 GiB |
| 175k | baseline | 38 | pass | 1m17s | 0.2 s | 1.0 s, 9.8 GiB | 9.3 s | 7.1 s | 1m7s | 8.7 s | 13 + 2 + 1 | 277.5 GiB |
| 175k | field-op | 30 | pass | 1m9s | 0.2 s | 0.8 s, 10.2 GiB | 9.8 s | 7.0 s | 53s | 14.9 s | 10 + 1 + 1 | 293.9 GiB |
| 786k | baseline | 60 | pass | 1m56s | 0.3 s | 1.6 s, 10.7 GiB | 9.2 s | 7.5 s | 1m42s | 12.2 s | 20 + 3 + 1 | 238.5 GiB |
| 786k | field-op | 46 | pass | 1m42s | 0.3 s | 1.3 s, 10.8 GiB | 9.7 s | 7.1 s | 1m24s | 16.2 s | 16 + 2 + 1 | 335.8 GiB |
| 500k | baseline | 52 | pass | 1m43s | 0.3 s | 1.4 s, 10.4 GiB | 9.3 s | 6.7 s | 1m24s | 16.6 s | 18 + 3 + 1 | 239.5 GiB |
| 500k | field-op | 24 | pass | 56s | 0.2 s | 0.7 s, 10.0 GiB | 10.1 s | 5.8 s | 45s | 9.4 s | 8 + 1 + 1 | 238.1 GiB |
| 2M | baseline | 153 | pass | 4m42s | 0.6 s | 4.6 s, 15.5 GiB | 9.0 s | 7.4 s | 4m13s | 23.8 s | 51 + 9 + 1 | 311.5 GiB |
| 2M | field-op | 103 | pass | 3m26s | 0.5 s | 3.0 s, 13.7 GiB | 9.7 s | 6.2 s | 2m48s | 35.0 s | 35 + 6 + 1 | 367.4 GiB |

"Trace + prove + merge" is the shards step: 10 shards at a time, with the merges that overlap them. The tail is the merges left after the last shard, one at a time, and then the root. With 10 shards at once, a shard takes about 35% longer to trace and 5× longer to prove than alone.

### Share of the work per step (parallel)

In parallel, the steps overlap, so these are shares of the work (every step's time added up), not of the total time.

| Block | Mode | Work | Execute | Fast pass | Trace (all shards) | Prove (all shards) | Merge (leaf, internal, root) |
|---|---|---|---|---|---|---|---|
| stateless_input | baseline | 37s | 0.3% | 0.5% | 68.3% | 17.2% | 13.7% |
| stateless_input | field-op | 37s | 0.3% | 0.5% | 68.0% | 16.2% | 15.0% |
| 175k | baseline | 11m25s | 0.0% | 0.2% | 51.4% | 39.1% | 9.3% |
| 175k | field-op | 9m23s | 0.0% | 0.1% | 52.5% | 37.4% | 9.9% |
| 786k | baseline | 18m12s | 0.0% | 0.1% | 50.4% | 41.0% | 8.5% |
| 786k | field-op | 14m20s | 0.0% | 0.1% | 51.7% | 38.1% | 10.0% |
| 500k | baseline | 15m17s | 0.0% | 0.2% | 52.5% | 38.2% | 9.2% |
| 500k | field-op | 7m4s | 0.1% | 0.2% | 57.2% | 32.6% | 10.0% |
| 2M | baseline | 46m10s | 0.0% | 0.2% | 49.9% | 40.6% | 9.3% |
| 2M | field-op | 30m32s | 0.0% | 0.2% | 54.6% | 34.8% | 10.4% |

### Sequential vs parallel

| Block | Mode | Total time (sequential) | Total time (parallel) | Faster by | Peak memory (sequential) | Peak memory (parallel) |
|---|---|---|---|---|---|---|
| stateless_input | baseline | 35s | 22s | 1.55× | 71.0 GiB | 65.4 GiB |
| stateless_input | field-op | 35s | 23s | 1.54× | 64.9 GiB | 65.5 GiB |
| 175k | baseline | 5m21s | 1m17s | 4.15× | 104.5 GiB | 277.5 GiB |
| 175k | field-op | 4m27s | 1m9s | 3.86× | 108.3 GiB | 293.9 GiB |
| 786k | baseline | 8m21s | 1m56s | 4.32× | 105.0 GiB | 238.5 GiB |
| 786k | field-op | 6m37s | 1m42s | 3.89× | 120.9 GiB | 335.8 GiB |
| 500k | baseline | 7m12s | 1m43s | 4.21× | 110.4 GiB | 239.5 GiB |
| 500k | field-op | 3m42s | 56s | 3.97× | 105.4 GiB | 238.1 GiB |
| 2M | baseline | 20m39s | 4m42s | 4.39× | 119.2 GiB | 311.5 GiB |
| 2M | field-op | 14m21s | 3m26s | 4.18× | 121.0 GiB | 367.4 GiB |

### Baseline vs field-op

| Block | Shards | Sequential: baseline | Sequential: field-op | Faster by | Parallel: baseline | Parallel: field-op | Faster by | Peak memory, sequential (baseline → field-op) | Peak memory, parallel (baseline → field-op) |
|---|---|---|---|---|---|---|---|---|---|
| stateless_input | 3 → 3 | 35s | 35s | 1.00× | 22s | 23s | 0.99× | 71.0 → 64.9 GiB | 65.4 → 65.5 GiB |
| 175k | 38 → 30 | 5m21s | 4m27s | 1.20× | 1m17s | 1m9s | 1.12× | 104.5 → 108.3 GiB | 277.5 → 293.9 GiB |
| 786k | 60 → 46 | 8m21s | 6m37s | 1.26× | 1m56s | 1m42s | 1.14× | 105.0 → 120.9 GiB | 238.5 → 335.8 GiB |
| 500k | 52 → 24 | 7m12s | 3m42s | 1.95× | 1m43s | 56s | 1.84× | 110.4 → 105.4 GiB | 239.5 → 238.1 GiB |
| 2M | 153 → 103 | 20m39s | 14m21s | 1.44× | 4m42s | 3m26s | 1.37× | 119.2 → 121.0 GiB | 311.5 → 367.4 GiB |

What the accelerator costs, item by item (sequential run, where nothing else competes for the cores):

| | Baseline | Field-op | Change |
|---|---|---|---|
| Shard system: committed columns | 2,933 | 4,342 | +48% |
| Shard system: opened width W (felts per row) | 6,158 | 8,347 | +36% |
| Prove per shard, median of the 4 ecrecover blocks | 1.31 s | 1.33 s | +2% |
| Trace per shard, stateless_input (no call) | 8.1 s | 8.0 s | -1% |
| Leaf program: committed cells per proof | 1,250.8M | 1,412.0M | +13% |
| Leaf program: largest chip (`witness`), rows of 4,194,304 | 2,812,710 (67%) | 3,652,098 (87%) | +30% |
| Leaf merge | 2.73 s | 3.33 s | +22% |
| of which, executing the in-machine verifier | 1.04 s | 1.33 s | +28% |
| of which, proving | 1.50 s | 1.78 s | +19% |
| Internal merge | 1.50 s | 1.50 s | +0% |
| Root merge | 2.15 s | 2.15 s | +0% |

- **Recursion fits with field-op:** the leaf of 3 shard proofs uses 87% of the 2^22 rows of its largest chip. Of the leaf program's chips, `window` (1.81M → 2.31M rows, 2^21 → 2^22) and `lookup` (244k → 263k, 2^18 → 2^19) cross a power of two, which accounts for the 13% more cells.
- **Little headroom:** with field-op, `p2` is at 95% of 2^21 and `e6` at 91%, so a few percent of verifier growth would double another chip. The internal and root programs are the same in both modes (660.9M cells each).
- **Trace per shard is 3% to 11% higher with field-op on the ecrecover blocks, but a shard doesn't cost more to trace.** Sequentially, field-op shards with calls trace in 7.13 s and those without in 7.10 s. What changes is which shards are left: the shards field-op removes are the ecrecover field arithmetic, which trace faster than the average shard, so the mean of the rest goes up.

### Field accelerator calls

| Block | ecrecovers | secp256k1 Fp (MUL / DIV / SQRT) | secp256k1 Fr (MUL / DIV / SQRT) | BLS12-381 Fp (MUL / DIV / SQRT) | Shards saved | Time saved (sequential) | Per ecrecover |
|---|---|---|---|---|---|---|---|
| 175k | 5 | 9366 / 10 / 5 | 10 / 5 / 0 | - | 8 (1.60 per ecrecover) | 54s | 10.7 s |
| 786k | 10 | 18687 / 20 / 10 | 20 / 10 / 0 | - | 14 (1.40 per ecrecover) | 1m44s | 10.4 s |
| 500k | 19 | 35514 / 38 / 19 | 38 / 19 / 0 | - | 28 (1.47 per ecrecover) | 3m31s | 11.1 s |
| 2M | 35 | 65291 / 70 / 35 | 70 / 35 / 0 | 22 / 1 / 0 | 50 (1.43 per ecrecover) | 6m18s | 10.8 s |

The ecrecovers are counted as the secp256k1 Fp SQRT calls, one per ecrecover. Each ecrecover makes about 1,870 Fp MULs, 2 Fp DIVs, 1 Fp SQRT, 2 Fr MULs and 1 Fr DIV. Its one square root is in Fp: the y of the point R, from the signature's r. In Fr it only computes the scalars r⁻¹, −z·r⁻¹ and s·r⁻¹, so the Fr SQRT count is 0 on every block. A "-" means the block makes no call in that field.

### Should we use the field accelerator?

Yes: merge the accelerator AIR (arithmetization PR #4495) and the Constantine hooks, with the two conditions below.

- **The gain is large where there are ecrecovers:** 1.20× to 1.95× faster sequentially and 1.12× to 1.84× in parallel, with 21% to 54% fewer shards. It is about 11 s of sequential time per ecrecover, on every block.
- **There is no real downside when unused:** stateless_input, with no call, is 1.00× sequentially and 0.99× in parallel. No block was materially worse.
- **The fixed costs are small:**
  - A leaf merge takes 0.6 s longer per three shards, about 2% of those shards' cost.
  - A shard costs the same to prove, and its peak memory doesn't change.
  - The root program is the same size in both modes (660.9M cells, the same chip heights), so the root merge (2.15 s) and the Zig verifier's work don't change. Its key does change: the root embeds the leaf program's key, which depends on the shard system.

Conditions:

1. **Watch the leaf program's headroom.** Its largest chip uses 87% of the 2^22 rows, and `p2` (95% of 2^21) and `e6` (91%) are close to doubling. Overflowing the cap would force a leaf of 2 shard proofs instead of 3, so more leaf merges, which eats part of the gain. Check any verifier change that adds rows, including putting `risc5.ProgramVKChecker` back, against the leaf with the accelerator on. `FIELDOP_E2E_SETUP_ONLY=1` does that in under a minute.
2. **Keep the projective formulas.** Leave the affine branch out: with #4495's DIV hint, its ~300 DIVs per ecrecover would add about 26 s of trace each, more than the accelerator saves. The extended-Euclid DIV hint ([divhint/README.md](https://github.com/LFDT-Lineth/lineth-monorepo/blob/099445dc04cc8929366bedfe5ba06cf5f07aa810/prover-ray/internal/fieldopair/divhint/README.md)) cuts that to about 2.5 s, which is the precondition for re-evaluating the branch.

Independently of the accelerator, bumping main's Constantine pin past the fork's [constantine#11](https://github.com/Consensys-Incorporated/constantine/pull/11) cuts 18% to 36% of the shards (2M: 202 → 150) with no AIR change. That is the cheapest win here.

Not covered: security. The benchmark measures cost. The accelerator's hint is unconstrained, and only its result is checked by the `mulmod_384` constraint, which needs the usual review in #4495. The dropped `risc5.ProgramVKChecker` and the missing shared randomness are the same in both modes, so they don't bias the comparison.
