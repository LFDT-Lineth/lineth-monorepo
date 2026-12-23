# Prover modes

Each proof layer has its own mode, set with `prover_mode` in its config section (`[execution]`, `[rollup]`, `[aggregation]`). Every mode except `full` is a dev mode, not for production: the response's `proverVersion` gets the mode as a suffix (for example `0.0.0-riscv-dev-partial`).

The guest is the RISC-V program whose run is proven: the `l2_execution` guest for execution, the rollup guest for rollup and the aggregation guest for aggregation.

| Mode | Runs the guest | Traces the guest | Constraints | Conglomeration | Output | Proof |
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
| `dev-full-dummy-wrap` | n/a | n/a | not yet |
| `full` | not yet | not yet | not yet |

Each guest verifies the proof type of the layer below: a devmode proof below `dev-zkvm` and `dev-partial`, a real proof below `full`. In `dev-zkvm` and `dev-partial`, the rollup guest verifies the devmode proofs of the l2-execution responses, and the aggregation guest those of the rollup responses. The aggregation proof goes to L1, so in these two modes it is a gnark (BN254 PLONK) proof of the devmode statement; `dev-mock` sends marker bytes.

In all three dev modes, the aggregation response's `verifierHash` is `keccak256("IntegrationTestTrueVerifier")`, the verifier hash under which the local deployments register their L1 verifier.

`full` is not ready on any layer, but the prover still starts in it, as it is being built.

## Modes

### dev-mock

- Runs nothing and returns a placeholder response at once.
- The response's `guestOutput` is `0x`. The aggregation response has placeholder public inputs with only the end block number set, from the request's `metadata.endBlockNumber`.
- Use it to test the request and response flow.

### dev-zkvm

- Runs the guest on the real input, without a trace.
- The guest output is real, as in dev-partial: the response carries it as `guestOutput`, and the aggregation response also carries the public inputs decoded from it.
- Nothing is checked against the constraints.
- The proof is a devmode proof of the guest output hash, the same format as in dev-partial:
  - the next layer can verify it;
  - but anyone can make one, so it proves nothing;
  - its program VK is derived from the guest's Program ID, as in dev-partial.

### dev-partial

- Runs the guest and traces it in pieces called shards; the shard sizes come from the compiled-in `dev-partial` profile (matching `full`).
- `shard_workers` is a top-level setting, like `gogen`, for every pipeline.
- `dev-mock` and `dev-zkvm` ignore `shard_workers`. The prover logs a warning at startup when an ignored setting is set.
- `shard_workers` sets how many shards are traced and checked at the same time (default: one). Memory measured with 500000 instructions per shard:
  - each shard in progress: about 30 to 35 GiB;
  - plus the trace checkpoints, shared by all the shards: about 85 MB per shard of the block.
  - Measured on r8a.24xlarge with `stateless_input.ssz` in `riscv-guests/l2_execution/test/testdata/` and `block_amsterdam_200k.ssz`, `block_amsterdam_330k.ssz`, `block_amsterdam_51584_280k.ssz` and `block_amsterdam_52861_2M.ssz` in `riscv-guests/l2_execution/test/testdata/devnet7/`.
- Checks every shard against every constraint, compiled as in `full` but without the commitment (PCS).
- With shards, the mock conglomeration checks that:
  - the shards agree on the guest output;
  - every shard is there;
  - the message bus balances across the shards.
- The proof is a devmode proof:
  - a real wiop proof that the next layer can verify;
  - but anyone can make one, so it proves nothing;
  - nothing is committed, so it has no real program VK: it reports one derived from the guest's Program ID, each
    4-byte big-endian limb reduced modulo KoalaBear, so L1 can allow it as a program key.
- For aggregation, the proof is a gnark (BN254 PLONK) proof of the same statement, in the layout of the gnark Solidity verifier, which L1 reads. Anyone can make one too.
- Needs a lot of memory: more than 50 GB for the small test block.

### dev-full-dummy-wrap (aggregation only)

- The same as `full`.
- But the final gnark BN254 proof sent to L1 is a dummy one.

### full

- The production path.
- Real proofs, merged by real recursion.

### gogen

- `gogen` is a top-level setting next to `guests_dir`, on by default, for every pipeline. When the guest runs under zkc Execute, zkc turns the circuit into Go code and builds it with the Go toolchain on `PATH`, instead of interpreting it.
- Used by `dev-zkvm`, `dev-partial` and `full` (`full` is not implemented yet); `dev-mock` ignores it.
- Same output, much faster: a 2M-gas block runs in about 1s instead of 78s.
- The first run in a new container builds the code (a few seconds); later runs reuse the Go build cache in `/tmp/go-build`.
- The prover image includes the Go toolchain. Outside the image, when `gogen` is on, the prover does not start if `go` is not on `PATH`. Set `gogen = false` to use the interpreter.
- The tracing fast pass in `dev-partial` (the checkpoints for the shards) also uses gogen. Tracing each shard still uses the interpreter.
- A job builds each gogen binary once and removes it when it ends.

Sample configs: `prover-ray/config/config-dev-mock.toml`, `config-dev-zkvm.toml`, `config-dev-partial.toml`.
