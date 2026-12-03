# Prover modes

Each proof layer has its own mode, set with `prover_mode` in its config section (`[execution]`, `[rollup]`, `[aggregation]`). Every mode except `full` is a dev mode, not for production: the response's `proverVersion` gets the mode as a suffix (for example `0.0.0-riscv-dev-partial`).

The guest is the RISC-V program whose run is proven: the `l2_execution` guest for execution, the rollup guest for rollup and the aggregation guest for aggregation.

| Mode | Runs the guest | Traces the guest | Constraints | Conglomeration | Public inputs | Proof |
|---|---|---|---|---|---|---|
| `dev-mock` | no | no | not checked | none | placeholder | marker bytes |
| `dev-zkvm` | yes | no | not checked | none | real | devmode proof |
| `dev-partial` | yes | yes | checked | mock (checks the shards fit together) | real | devmode proof |
| `dev-full-dummy-wrap` (aggregation only) | yes | yes | proved | real recursion | real | real proof, but a dummy BN254 proof for L1 |
| `full` | yes | yes | proved | real recursion | real | real proof |

## Status per layer

| Mode | Execution | Rollup | Aggregation |
|---|---|---|---|
| `dev-mock` | ready | ready | ready |
| `dev-zkvm` | ready | ready | ready |
| `dev-partial` | ready | ready | ready |
| `dev-full-dummy-wrap` | n/a | n/a | wired |
| `full` | wired | wired | not yet |

"Wired" means the prover returns the proof, checked in tests at small parameters only. It has not been run on a real block, and the guests cannot verify a `full` proof yet.

Each guest verifies the proof type of the layer below: a devmode proof below `dev-zkvm` and `dev-partial`, a real proof below `full`. In `dev-zkvm` and `dev-partial`, the rollup guest verifies the devmode proofs of the l2-execution responses, and the aggregation guest those of the rollup responses. The aggregation proof goes to L1, so in these two modes it is a gnark (BN254 PLONK) proof of the devmode statement; `dev-mock` sends marker bytes.

`full` is not ready on any layer, but the prover still starts in it, as it is being built.

## Modes

### dev-mock

- Runs nothing and returns a placeholder response at once.
- Only the end block number is set.
- Use it to test the request and response flow.

### dev-zkvm

- Runs the guest on the real input, without a trace.
- The public inputs are real: they come from the guest output, as in dev-partial.
- Nothing is checked against the constraints.
- The proof is a devmode proof of the guest output hash, the same format as in dev-partial:
  - the next layer can verify it;
  - but anyone can make one, so it proves nothing;
  - its program VK is zero.
- If a native runner is set, the guest output must also be equal to its output (temporary, see below).

### dev-partial

- Runs the guest and traces it, in pieces called shards when `shard_size` is set. A real block needs it.
- `shard_size` and `shard_workers` are top-level settings, like `gogen`, for every pipeline.
- `shard_workers` sets how many shards are traced and checked at the same time (default: one). Memory measured with 500000 instructions per shard:
  - each shard in progress: about 30 to 35 GiB;
  - plus the trace checkpoints, shared by all the shards: about 85 MB per shard of the block.
  - Measured on r8a.24xlarge with the blocks in `riscv-guests/l2_execution/test/testdata/`: `stateless_input.ssz`, `block_amsterdam_175k.ssz`, `block_amsterdam_786k.ssz`, `block_amsterdam_51584_500k.ssz` and `block_amsterdam_52861_2M.ssz`.
- Checks every shard against every constraint, compiled as in `full` but without the commitment (PCS).
- With shards, the mock conglomeration checks that:
  - the shards agree on the guest output;
  - every shard is there;
  - the message bus balances across the shards.
- The proof is a devmode proof:
  - a real wiop proof that the next layer can verify;
  - but anyone can make one, so it proves nothing;
  - its program VK is zero, as nothing is committed.
- For aggregation, the proof is a gnark (BN254 PLONK) proof of the same statement, in the layout of the gnark Solidity verifier, which L1 reads. Anyone can make one too.
- Needs a lot of memory: more than 50 GB for the small test block.
- If a native runner is set, the guest output must also be equal to its output (temporary, see below).

### dev-full-dummy-wrap (aggregation only)

- The same as `full`: the trace is proved and merged by real recursion.
- But the final gnark BN254 proof sent to L1 is a dummy one: a devmode proof of the guest output hash and the program VK of the root, as in `dev-partial`. It does not verify the root proof.

### full

- The production path.
- Real proofs, merged by real recursion.
- Runs the guest on the same input as `dev-zkvm` and `dev-partial`, and returns the public inputs from its output.
- Needs `shard_size`: without shards the proof is a shard proof, which the next layer cannot verify.
- For execution and rollup, the proof is the proof of the conglomeration root itself, in the image format the guest of the next layer reads. The guests are still built to verify the devmode proof, not this one.
- For aggregation, the proof is a gnark (BN254 PLONK) proof that the root proof verifies, in the layout of the gnark Solidity verifier. It needs `assets_dir`, the folder with the keys of that circuit. This step is tested on a small circuit only: the circuit of a real root is too large for a test, and has not been set up or proved yet.

### Verifier assets

- `prover generate-verifier-assets --config <toml> --target <zig|gnark> --output <dir>` writes what the verifier of a `full` proof needs.
- `--target zig` writes `full_zig.zig`, the system the rollup and aggregation guests are built with to verify the proofs of the layer below. With `--mode dev-partial` it writes the devmode system, `dev-partial_zig.zig`.
- `--target gnark` sets the gnark circuit up and writes its keys and its Solidity verifier: the folder to use as `assets_dir`. It needs the KZG SRS files (`--srs-canonical`, `--srs-lagrange`); `--unsafe-srs` is for dev only.
- The assets follow from the config (`shard_size`): they only match the proofs of a prover with the same config.

### Native runner check

- The native runner runs the same guest code outside the VM.
- Set it with `native_runner_bin` in `[execution]`, as a path or a name found on `PATH`: optional in `dev-zkvm` and `dev-partial`. When it is set in these two modes, the prover does not start if it cannot be run.
- `dev-mock` and `full` ignore it, and `dev-mock` and `dev-zkvm` ignore `shard_size` and `shard_workers`. The prover logs a warning at startup when an ignored setting is set.
- The check will be dropped once the VM passes the RISC-V compliance tests, or before a second guest version goes live.

### gogen

- `gogen` is a top-level setting next to `guests_dir`, on by default, for every pipeline. When the guest runs under zkc Execute, zkc turns the circuit into Go code and builds it with the Go toolchain on `PATH`, instead of interpreting it.
- Used by `dev-zkvm`, `dev-partial` and `full` (`full` is not implemented yet); `dev-mock` ignores it.
- Same output, much faster: a 2M-gas block runs in about 1s instead of 78s.
- The first run in a new container builds the code (a few seconds); later runs reuse the Go build cache in `/tmp/go-build`.
- The prover image includes the Go toolchain. Outside the image, when `gogen` is on, the prover does not start if `go` is not on `PATH`. Set `gogen = false` to use the interpreter.
- The tracing fast pass in `dev-partial` (the checkpoints for the shards) still uses the interpreter.

Sample configs: `prover-ray/config/config-dev-mock.toml`, `config-dev-zkvm.toml`, `config-dev-partial.toml`, `config-full.toml`.
