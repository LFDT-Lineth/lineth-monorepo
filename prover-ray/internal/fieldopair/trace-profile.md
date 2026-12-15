# Where a shard's cells go, with and without the field accelerator

This is a cell-level profile of the R5 shard system, done on 2026-12-09 to answer the zkc team's questions on the [end-to-end report](e2e-report.md):

- Why do shards that call the field accelerator (FA) have fewer cells, when shards are cut at a fixed number of instructions and a call counts as one?
- Is the right metric the number of shards, rather than the width of each shard?
- Does that mean the more accelerators the better, against the earlier push to cut columns?

The data comes from `TestFieldOp_EndToEnd`, which now writes a profile of every shard; [e2e-methodology.md](e2e-methodology.md) explains how the test works and which runs are behind each number. It covers block 500k (19 ecrecovers) and block 2M (35 ecrecovers), with the code rebased on main `0f9666c9d9`.

## Short answers

1. **A call doesn't make a shard cheaper. The other ~497k instructions of the shard do.**
   - A call costs about 7k logical cells: its own modules, plus 8 `read_64`, 4 `write_64` and 24 `ram` rows. That is the cost of about 7 average instructions. In exchange, it removes 372 RISC-V instructions on average.
   - What the zkc team compares, though, is not "499,999 instructions + 1 call" against "500,000 of the same instructions". It is 500k instructions of the ecrecover code around the calls, against 500k instructions of EVM, keccak and RLP code.
   - The two mixes cost almost the same per instruction: 978 vs 996 logical cells, leaving out the fixed part of a shard.
   - Committed cells per shard differ by 5% (778.5M vs 816.7M on 500k), mostly because different modules cross a power of two.
   - The baseline, with no accelerator, has the same spread: its ecrecover shards average 787.2M and its other shards 812.4M.
   - Block 2M, the one the zkc team quoted, shows the same:
     - 373 instructions removed per call;
     - 958 vs 987 logical cells per instruction;
     - 759.9M vs 806.9M committed per shard;
     - baseline: 790.5M for its ecrecover shards vs 801.1M for the others.
2. **Proving cost follows committed cells, and a column costs only as many cells as its module has rows.**
   - A shard commits Σ over modules of rows × felts per row. That is about 790M cells for a 500k shard, with a standard deviation of 4–5% from the mix.
   - The FA is wide: it adds 2,189 felts to a row of the system. But it is short: about 3k rows per shard. So it is 1.3% of a call shard's cells.
   - The FA wins because it cuts instructions, and so shards: −53% instructions and −52% committed cells on 500k, and −33% of both on 2M.
   - Over the whole 2M block, committed cells per instruction are the same with and without FA: 1,610 vs 1,611.
   - On AWS, a call shard proves in 0.96× the time of a no-call shard, on both blocks. The profile predicts 0.95× (500k) and 0.94× (2M) from committed cells.
3. **Width still costs, but per proof, not per cell.**
   - Each proof opens every column at each of its Q = 229 queries. The opened row grows from 6,158 to 8,347 felts (+36%), so a shard proof opens 1.41M → 1.91M felts.
   - The leaf merge verifies three such proofs: it takes 2.73 s → 3.33 s (+22%), and its largest chip fills 67% → 87% of 2^22 rows.
   - That was the reason for cutting columns two months ago, and it still holds.
   - Per block, though, the opened felts go down, because there are fewer proofs: 500k goes from 50 × 1.41M to 24 × 1.91M (−35%).
4. **More accelerators help only where they remove many instructions.**
   - The gain of a call is the instructions it removes, at about 1,240 committed cells each.
   - Its cost is its own cells, plus the width it adds to every proof's opening and to every leaf merge, whether or not the block calls it.
   - The FA removes about 0.7M instructions per ecrecover. An accelerator that is rarely called only adds width.
   - The leaf's largest chip is at 87% of 2^22 rows. More width could push it over, and force leaves of 2 proofs instead of 3.
5. **Two thirds of committed cells are columns prover-ray adds, which `zkc trace --stats` can't see.**
   - Quotients are 38–40%, logderiv accumulators 26–27%, and multiplicities, the bus and NonNative digits 2%. zkc's own columns are 32–33%.
   - zkc's cell count is about a third of the committed cells, and the ratio varies by module from 1.2× to 9.4×. `--stats` gives the right rows, but not the cost per row.
6. **Other findings:**
   - Every shard commits 167M cells (21% of a 500k shard) that don't depend on its instructions: `blobs_data` at 2^21 rows and `decoded` at 2^19.
   - Shard 0 commits 1,952M cells in every block, as much as 2.5 other shards, because it loads the input into RAM: `ram` reaches 2^22 rows.
   - `registers` is 29% of a shard: 3.0 to 3.7 rows per instruction at 110 felts per row, which fills 2^21 rows.
   - Power-of-two padding is 16–27% of committed cells.

## After the rebase on main: does FA still win, with leaves of 3?

Yes. Main brought three relevant changes:

- **#4711:** leaf arity 3, internal arity 6, root arity 1.
- **#4729:** `pcs.CommitmentCheck` replaces `risc5.ProgramVKChecker`. The in-machine verifier now checks the program's key, so the benchmark no longer drops that check.
- **#4674:** the recursion program runs concurrently.

| | Baseline | Field-op |
|---|---|---|
| Shard system: columns / felts per row (W) | 2,933 / 6,158 | 4,342 / 8,347 |
| Leaf program: cells per proof | 1,250.8M | 1,412.0M |
| Leaf program: largest chip (`witness`), rows of 2^22 | 2,812,710 (67%) | 3,652,098 (87%) |
| Internal program: cells per proof | 660.9M | 660.9M |
| Root program: cells per proof | 119.6M (was 660.9M) | 119.6M (was 660.9M) |
| Shards (local guests: 500k / 2M) | 50 / 150 | 24 / 101 |

- **Leaves of 3 still fit with FA on.** The leaf is the same size as before the rebase. `p2` is at 95% of 2^21 rows and `e6` at 91%, so the headroom is still small.
- **The root is 5.5× smaller in both modes.** With root arity 1, each tree has one more internal merge (2M on AWS: 51 leaves + 10 internal + 1 root for the baseline, 35 + 7 + 1 for field-op).
- **Shard counts and the shard system are unchanged,** so the FA keeps its lead. The timings need an AWS rerun; the command is at the end.

## What a shard commits

A shard proof commits every column of every module. A dynamic module's height is the next power of two of its longest column, fixed by the trace. Every column prover-ray adds lives in the zkc module it serves, so it has that module's height. A cell of an extension column counts 6 felts.

The system's columns by kind, with their felts per row:

| Kind | What it is | Baseline cols | Baseline felts | Field-op cols | Field-op felts |
|---|---|---|---|---|---|
| zkc | zkc's own columns | 2,169 | 2,169 | 2,785 | 2,785 |
| zkc-native | zkc columns of the native (`mulmod_384`, hint) modules | 0 | 0 | 195 | 195 |
| nonnative | NonNative gadget digits and carries of `mulmod_384` | 0 | 0 | 405 | 405 |
| zkc-program | the program's columns | 18 | 18 | 18 | 18 |
| lookup-multiplicity | `lookuptologderiv/group-N/M-N` | 82 | 82 | 90 | 90 |
| logderiv-accumulator | `lookuptologderiv/.../z-*` (extension) | 267 | 1,602 | 399 | 2,394 |
| bus-grand-product | `message-bus/...` (extension) | 3 | 18 | 3 | 18 |
| quotient | `global-quotient/mI/q-rR-sK` (extension) | 375 | 2,250 | 399 | 2,394 |
| precomputed | fixed tables (not committed per proof) | 19 | 19 | 48 | 48 |
| **Total (W)** | | **2,933** | **6,158** | **4,342** | **8,347** |

- **Quotients.** Most modules (47 of the 73 with quotients) get 7 extension quotient columns (`q-r1-s0`, `q-r2-s0..1`, `q-r4-s0..3`), which is 42 felts per row, whatever the module's zkc width.
- **Logderiv accumulators.** These are extension columns (6 felts per row each), and a module gets more of them the more lookups it makes. `mulmod_384` range-checks its NonNative digits with 96 of them (576 felts).
- **The +2,189 felts of field-op:**

  | Source | Felts |
  |---|---|
  | logderiv | +792 (576 of them in `mulmod_384`) |
  | zkc | +616 (`field_op` 407, `field_load` 192, `process_syscall` +17) |
  | nonnative | +405 |
  | native | +195 |
  | quotients | +144 |

Felts per row of the modules that matter. The full list is in the columns CSV.

| Module | zkc felts | Added by prover-ray | Total | Committed / zkc |
|---|---|---|---|---|
| interpreter | 28 | 54 | 82 | 2.9× |
| interpreter_a | 156 | 151 | 307 | 2.0× |
| interpreter_b | 140 | 133 | 273 | 2.0× |
| interpreter_c | 167 | 211 | 378 | 2.3× |
| registers | 30 | 80 | 110 | 3.7× |
| ram | 27 | 74 | 101 | 3.7× |
| read_64 / write_64 | 38 | 67 | 105 | 2.8× |
| decoded | 18 | 61 | 79 | 4.4× |
| blobs_data | 11 | 49 | 60 | 5.5× |
| $bit_xoa_u16 | 16 | 51 | 67 | 4.2× |
| signed_sum_of_double_word | 28 | 61 | 89 | 3.2× |
| mul64_uu | 110 | 171 | 281 | 2.6× |
| process_syscall (field-op) | 92 | 103 | 195 | 2.1× |
| field_op | 407 | 151 | 558 | 1.4× |
| field_load | 192 | 109 | 301 | 1.6× |
| native-mulmod_384 | 120 | 1,012 | 1,132 | 9.4× |
| native-hint_field_op_384 | 75 | 13 | 88 | 1.2× |

A module with the usual 7 quotient columns pays 42 felts per row in quotients alone, plus its logderiv accumulators, however few zkc columns it has. A tall module with few zkc columns can cost more than a wide, short one.

Committed cells by kind, block 500k:

| Kind | Baseline (50 shards) | Field-op (24 shards) |
|---|---|---|
| quotient | 15,565M (38%) | 7,862M (40%) |
| zkc + zkc-program + native | 13,500M (33%) | 6,308M (32%) |
| logderiv-accumulator | 10,837M (27%) | 5,111M (26%) |
| lookup-multiplicity + bus + nonnative | 695M (2%) | 390M (2%) |
| **Total** | **40,597M** | **19,671M (−52%)** |

## FA on vs FA off, per shard

These are means over the middle shards of block 500k; the first shard, which loads the input, and the last, partial one are left out. The baseline's shards are split by their `mul64_uu` rows: those above 2% of the instructions run ecrecover's field arithmetic in software. The field-op shards are split by whether they make a call.

- **Committed** cells are what the prover commits: power-of-two rows × felts.
- **Logical** cells use the rows the trace fills, from a run without zkc's padding.

| Module group | Baseline, ecrecover (38) | Baseline, other (10) | Field-op, with calls (12) | Field-op, no call (10) |
|---|---|---|---|---|
| interpreter + interpreter_a (every instruction) | 203.9M | 203.9M | 203.9M | 203.9M |
| interpreter_b + interpreter_c | 102.6M | 9.9M | 55.1M | 6.3M |
| registers | 230.7M | 230.7M | 230.7M | 230.7M |
| memory (ram, read_\*, write_\*) | 44.5M | 44.5M | 75.9M | 44.6M |
| bitwise and range lookups ($bit_\*, $range_\*) | 13.7M | 118.1M | 20.3M | 123.0M |
| other helpers (signed_sum, mul64_uu, …) | 21.5M | 35.0M | 11.8M | 37.4M |
| accelerator (field_op, field_load, mulmod_384, hint, process_syscall, its tables) | 0 | 0 | 10.5M | 0.4M |
| fixed: blobs_data + decoded | 167.2M | 167.2M | 167.2M | 167.2M |
| fixed: static tables | 3.0M | 3.0M | 3.0M | 3.0M |
| **Committed cells per shard** | **787.2M** | **812.4M** | **778.5M** | **816.7M** |
| Logical cells per shard | 652.9M | 605.0M | 588.7M | 597.3M |
| Logical cells per instruction, fixed groups left out | 1,093 | 997 | 978 | 996 |
| Padding, share of committed | 17% | 25% | 24% | 27% |
| zkc trace cells (padded, as zkc counts them) | 265.9M | 258.1M | 254.9M | 258.7M |
| Field-op calls | 0 | 0 | 2,969 | 0 |

Logical rows per instruction, field-op shards:

| Class | interpreter_b | interpreter_c | registers | ram | read_64 | write_64 | $bit_xoa_u16 | signed_sum | $bit_shf_u64_u4 | field_op |
|---|---|---|---|---|---|---|---|---|---|---|
| with calls | 0.138 | 0.093 | 3.31 | 0.583 | 0.171 | 0.097 | 0.293 | 0.164 | 0.021 | 0.006 |
| no call | 0.023 | 0.008 | 2.92 | 0.395 | 0.084 | 0.080 | 1.276 | 0.496 | 0.153 | 0 |

What this shows:

- **Every shard pays the same base.** `interpreter` and `interpreter_a` take a row per instruction, and `registers` sits at 2^21 rows, in every shard. `blobs_data` and `decoded` don't depend on the instructions at all. Together that is 605M of the ~800M.
- **The call shards' code is tier b/c- and memory-heavy, and has almost no bitwise work.** Around the calls, the ecrecover code makes function calls (JAL, JALR), loads and stores limbs, and compares. That costs 6× the `interpreter_b` and 12× the `interpreter_c` rows of a no-call shard: +49M cells.
- **The no-call shards' code is bitwise-heavy.** Keccak, RLP and the EVM need 1.28 `$bit_xoa_u16` rows and 0.5 `signed_sum` rows per instruction, against 0.29 and 0.16. That is +103M of bitwise lookups and +26M of helpers.
- **The calls themselves cost 10.5M in their own modules.** Their operands and results also go through memory (8 `read_64`, 4 `write_64` and 24 `ram` rows each). That is most of why `ram` (2^18 → 2^19 rows) and `read_64` cross a power of two: +31M. In total, the calls cost about 42M per call shard, 5% of it.
- **The net:** the call shards' mix is 38M cheaper. It comes from what the rest of their code doesn't do, not from the call.
- **The baseline shows it with no accelerator.** Its ecrecover shards run the field arithmetic in software (MUL, MULHU: `mul64_uu` and `interpreter_c`). They cost more per instruction (1,093 logical cells) but pad less (17%), and land at 787.2M against the other shards' 812.4M.

Block 2M, the one the zkc team quoted, with the same split:

| Module group | Baseline, ecrecover (72) | Baseline, other (76) | Field-op, with calls (29) | Field-op, no call (70) |
|---|---|---|---|---|
| interpreter + interpreter_a (every instruction) | 203.9M | 203.9M | 203.9M | 203.9M |
| interpreter_b + interpreter_c | 103.4M | 8.0M | 41.4M | 5.5M |
| registers | 230.7M | 230.7M | 230.7M | 230.7M |
| memory (ram, read_\*, write_\*) | 45.2M | 43.6M | 63.8M | 44.1M |
| bitwise and range lookups ($bit_\*, $range_\*) | 15.7M | 109.8M | 29.3M | 115.8M |
| other helpers (signed_sum, mul64_uu, …) | 21.2M | 34.8M | 12.6M | 36.2M |
| accelerator | 0 | 0 | 7.9M | 0.4M |
| fixed: blobs_data + decoded, static tables | 170.2M | 170.2M | 170.2M | 170.2M |
| **Committed cells per shard** | **790.5M** | **801.1M** | **759.9M** | **806.9M** |
| Logical cells per instruction, fixed groups left out | 1,085 | 983 | 958 | 987 |
| Padding, share of committed | 16% | 23% | 22% | 24% |
| zkc trace cells (padded, as zkc counts them) | 267.0M | 254.3M | 247.0M | 255.6M |
| Field-op calls | 0 | 0 | 2,259 | 0 |

The local guests differ from the AWS ones, so the counts differ a little: 29 call shards of 101 here, 32 of 103 on AWS. The zkc trace cells, 247.0M vs 255.6M here, correspond to the zkc team's 242.5M vs 260.7M on AWS.

### What one call costs and saves

A 256-bit call makes these rows (from `field.zkc`; RAM is u32 words, so an aligned `read_64` or `write_64` is 2 `ram` rows):

| Module | Rows per call | Felts per row | Logical cells |
|---|---|---|---|
| field_op | 1 | 558 | 558 |
| field_load | 2 | 301 | 602 |
| native-mulmod_384 | 1 | 1,132 | 1,132 |
| native-hint_field_op_384 | 1 | 88 | 88 |
| process_syscall | 1 | 195 | 195 |
| read_64 | 8 | 105 | 840 |
| write_64 | 4 | 105 | 420 |
| ram | 24 | 101 | 2,424 |
| interpreter + _a + _b (the ECALL) | 1 each | 82 + 307 + 273 | 662 |
| **Total** (plus the ECALL's register accesses) | | | **6,921** |

| | 500k: baseline | 500k: field-op | Change | 2M: baseline | 2M: field-op | Change |
|---|---|---|---|---|---|---|
| Shards | 50 | 24 | −52% | 150 | 101 | −33% |
| Instructions | 24,778,693 | 11,530,969 | −53% | 74,896,679 | 50,481,784 | −33% |
| Field-op calls | 0 | 35,628 | | 0 | 65,524 | |
| Instructions removed per call | | | 372 | | | 373 |
| Instructions removed per ecrecover | | | 697k (1.4 shards) | | | 698k (1.4 shards) |
| Committed cells | 40,597M | 19,671M | −52% | 120,547M | 81,312M | −33% |
| Logical cells | 32,600M | 14,464M | −56% | 96,532M | 61,924M | −36% |
| Committed cells per instruction | 1,638 | 1,706 | +4% | 1,610 | 1,611 | +0% |
| Accelerator modules, committed | 0 | 122.6M (0.62%) | 3,440 per call | 0 | 243.4M (0.30%) | 3,715 per call |

On 500k, committed cells per instruction go up 4% because of shard 0. It costs 1,952M cells in every run, as much as 2.5 other shards, and is 10% of field-op's 24 shards against 5% of the baseline's 50. Leaving shard 0 out, committed cells per instruction are:

| Block | Baseline | Field-op |
|---|---|---|
| 500k | 1,592 | 1,606 (+1%) |
| 2M | 1,594 | 1,588 (−0.4%) |

The 372 instructions per call are an average. Most calls are MULs (about 1,870 per ecrecover). Each ecrecover also makes 3 DIVs and 1 SQRT, and each of those replaces a whole exponentiation in software.

Where the 13.2M instructions went, in logical rows over the whole block:

| Module | Baseline | Field-op | Change | Felts per row | Logical cells | Per call |
|---|---|---|---|---|---|---|
| registers | 90,628,793 | 35,962,671 | −54.7M | 110 | −6,013M | −168,779 |
| interpreter_a | 24,778,693 | 11,530,969 | −13.2M | 307 | −4,067M | −114,153 |
| blobs_data (fixed per shard) | 67,068,000 | 30,149,760 | −36.9M | 60 | −2,215M | −62,173 |
| interpreter_c | 4,641,527 | 597,146 | −4.0M | 378 | −1,529M | −42,909 |
| interpreter_b | 5,104,172 | 947,157 | −4.2M | 273 | −1,135M | −31,853 |
| interpreter | 24,778,693 | 11,530,969 | −13.2M | 82 | −1,086M | −30,490 |
| decoded (fixed per shard) | 14,384,800 | 6,407,040 | −8.0M | 79 | −630M | −17,690 |
| ram | 13,058,625 | 8,190,390 | −4.9M | 101 | −492M | −13,801 |
| signed_sum_of_double_word | 6,585,378 | 3,769,015 | −2.8M | 89 | −251M | −7,035 |
| mul64_uu | 798,425 | 2,765 | −0.8M | 281 | −224M | −6,275 |
| $bit_xoa_u16 | 11,872,754 | 8,968,375 | −2.9M | 67 | −195M | −5,462 |
| read_64 | 3,074,014 | 1,491,146 | −1.6M | 105 | −166M | −4,665 |
| write_64 | 1,788,102 | 1,027,095 | −0.8M | 105 | −80M | −2,243 |
| field_load | 0 | 71,304 | +0.07M | 301 | +21M | +602 |
| native-mulmod_384 | 0 | 35,676 | +0.04M | 1,132 | +40M | +1,134 |

## Proving time follows committed cells

AWS r8a.24xlarge, the 2026-12-04 sequential run (one shard at a time), mean prove time of the middle shards:

| Block | Baseline: all shards | Field-op: with calls | Field-op: no call | Calls / no call |
|---|---|---|---|---|
| 175k | 1.332 s (36) | 1.271 s (7) | 1.395 s (21) | 0.91 |
| 786k | 1.326 s (58) | 1.283 s (10) | 1.355 s (34) | 0.95 |
| 500k | 1.334 s (50) | 1.318 s (13) | 1.368 s (9) | 0.96 |
| 2M | 1.308 s (151) | 1.270 s (32) | 1.324 s (69) | 0.96 |

- The profile predicts 778.5M / 816.7M = 0.95 on 500k and 759.9M / 806.9M = 0.94 on 2M for the same split. AWS measured 0.96 on both. A shard's prove time also has parts that don't scale with cells, which would explain the smaller measured gap.
- The parallel run's prove times depend on which shards overlap, so they aren't used here.
- The AWS guests were built on another host than the local ones (different ELF hashes; 500k has 52 baseline shards there and 50 here), so shard i isn't the same shard in both runs. The comparison is per class.
- A call shard traces slower (500k: 7.57 s vs 7.01 s). That comes mostly from the DIV and SQRT hints, about 0.09 s each.

## The cost model

- **Proving a block** ≈ Σ over shards of committed cells. Per shard, committed cells = Σ over modules of nextPow2(logical rows) × felts per row.
  - A 500k shard is about 170M fixed (blobs_data, decoded, tables), plus about 1,240 committed cells per instruction. The mix moves that by about ±5%.
  - So the number of shards is the first-order metric.
  - A column adds cells in proportion to its module's rows: a 1,000-felt module that is 3k rows tall costs 3M cells, and a 100-felt module at 2^21 rows costs 210M.
- **Width W** (felts per row, all modules) is paid once per proof, whatever its rows:
  - **Opening:** Q × W felts per proof (229 × 8,347 = 1.91M with field-op).
  - **The leaf merge:** its verifier recomputes those openings and the constraints: +22% time, +13% cells, and the largest chip at 87% of 2^22.
  - **Proof size and memory.**

  These costs matter most on blocks that don't use the accelerator: on `stateless_input`, the +36% W is pure cost. The measured time didn't change there: 35 s in both modes, sequentially.
- **An accelerator pays off when** (instructions it removes) × (calls) × ~1,240 cells is much bigger than its own cells per call plus its W cost across every proof and leaf merge. The FA removes ~0.7M instructions per ecrecover and adds 2,189 felts per row.
  - A narrow accelerator called rarely may not pay off.
  - A wide one that is called often (like this one) does.
  - The hard limit is the leaf program's 2^22 rows.

## Can `zkc trace --stats` be used?

For the rows, yes. For the cost, no.

- It gives each module's columns, lines and cells, as zkc sees them (zkc columns × lines).
- It can't see:
  - the prover-ray columns, which are two thirds of committed cells;
  - extension felts;
  - the power-of-two height prover-ray commits.
- zkc's cell count for a shard is about a third of its committed cells (500k: 265.9M zkc vs 787.2M committed), and the ratio per module runs from 1.2× (the hint) to 9.4× (`mulmod_384`). So it ranks modules wrongly. By zkc's count, `field_op` (407 columns) is the widest FA module; committed, `mulmod_384` (1,132 felts) is twice as wide.
- To estimate committed cells from zkc stats, take each module's lines and its felts per row from the columns CSV, and sum nextPow2(lines) × felts. That is the model the test uses, checked against the prover's runtime on the first profiled shard of each trace-only run.

## Files and how to regenerate

Every run of `TestFieldOp_EndToEnd` (`prover-ray/backend/fieldop_e2e_bench_test.go`) writes, next to each `<mode>-<block>.json` record:

- **`<mode>-<block>.columns.csv`:** one row per column of the shard system. Header: `module, column, origin, round, extension, felts, committed_per_proof, evals`.
  - `origin` is one of the kinds above.
  - `felts` is 1 or 6.
  - `evals` counts the Lagrange evaluations on the column.
- **`<mode>-<block>.modules.csv`:** one row per shard × module × origin. Header: `mode, block, shard, field_op_calls, module, zkc_padding, zkc_rows, zkc_cols, rows, origin, columns, felts, committed_cells`.
  - `zkc_rows` are the module's trace rows. They are logical with `zkc_padding = none`, and padded by zkc otherwise.
  - `rows` is the height the proof commits.
- **In the JSON record:** per shard, `committedCells` and the module heights.

Proving runs read the heights from the proof's runtime, at no extra cost. Trace-only runs (`FIELDOP_E2E_TRACE_ONLY=1`) compile the shard system without the PCS and compute the heights from the trace with the model above, checked once against a runtime. They take about 8 s per shard on a laptop, with one worker.

```sh
cd prover-ray/backend
REAL_GUEST_TESTS=1 FIELDOP_E2E_TRACE_ONLY=1 FIELDOP_E2E_UNPADDED=1 FIELDOP_E2E_WORKERS=1 \
  FIELDOP_E2E_BLOCKS=block_amsterdam_51584_500k.ssz,block_amsterdam_52861_2M.ssz \
  FIELDOP_E2E_DIR=$DIR FIELDOP_E2E_ELF_BASELINE=$ELF_NOFA FIELDOP_E2E_ELF_FIELDOP=$ELF_FA \
  go test . -run '^TestFieldOp_EndToEnd$' -v -timeout 0 -count=1
```

- `FIELDOP_E2E_UNPADDED=1` traces without zkc's padding, so `zkc_rows` are logical. The committed sizes don't change.
- `FIELDOP_E2E_SHARDS=0-9,40` profiles only some shards.

The CSVs, records and the Python scripts that made the tables above are in `prover-ray/fieldop-e2e/profile-20261209/` (git-ignored), on the machine that ran them.
