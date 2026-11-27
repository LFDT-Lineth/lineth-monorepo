# verifier-ray

`verifier-ray` is the Zig verifier package for Ray proofs. It reimplements the verifier-visible pieces of `prover-ray` with a small runtime.

The Zig library under `src/` is independent from `prover-ray` at runtime. Go tests and fixture generation may import `prover-ray` to produce compatibility data.

## Documentation

- `docs/global-constraint.md` explains how the vanishing polynomial/global constraint check is asserted.

## Testdata Generation

The end-to-end fixtures are checked into git:

```text
testdata/generated/verify.zig
```

The devmode system and its proof image, and the proof image of one
`verify.zig` case (`image_case_index`, read by `test/proof_image_test.zig`),
are generated, not committed (see `.gitignore`):

```text
testdata/generated/devmode_system.zig
testdata/devmode_proof_image.bin
testdata/fixture_proof_image.bin
```

verifier-ray verifies the roots of the proving pipeline (the devmode system
now, the recursion root next), never an R5 shard proof, so it does not
generate the RISC-V system.

The generators are in:

```text
cmd/generate-testdata/            verify.zig and fixture_proof_image.bin
codegen/generate-devmode-system/  devmode_system.zig and devmode_proof_image.bin
```

Regenerate all generated Zig fixtures from local prover-ray references with:

```bash
make generate-testdata
```

## Zig Tests

Run the Zig test suite with:

```bash
make test-zig
```

Run the Go tests (`codegen`, and `abicheck`, which checks `src/proof_abi.zig`
against the prover-ray encoder) with:

```bash
make test-go
```

Run both with:

```bash
make test
```

## Building Programs

Build the native debug executable:

```bash
make build
```

Build the native optimized executable:

```bash
make build-release
```

Build the Lineth R5 zkVM executable:

```bash
make build-r5
```

The native and R5 executable targets currently run the smoke-test entry point in `src/main.zig`, which verifies a proof of the devmode system. The binary smoke-test input is:

```text
testdata/devmode_proof_image.bin
```

## Running Example Programs

Run the native executable against the generated honest devmode proof image (`make generate-testdata` produces it; `make run` generates it if missing):

```bash
make run
```

Run the negative embedded-fixture check:

```bash
make run-failing
make run-failing-expected
```

`run-failing` is expected to exit non-zero. `run-failing-expected` wraps it and succeeds only when the failure happens.

Run through `zkc` against the generated honest devmode proof image, or trace that run and print its statistics:

```bash
make zkc-verify
make zkc-trace
```

Run the negative embedded-fixture check:

```bash
make zkc-verify-failing
make zkc-verify-failing-expected
```

`zkc-verify-failing` is expected to exit non-zero. `zkc-verify-failing-expected` wraps it and succeeds only when the failure happens.

## Formatting

Run all formatting checks with:

```bash
make fmt
```

Or run them by area:

```bash
make fmt-zig
make fmt-go
```
