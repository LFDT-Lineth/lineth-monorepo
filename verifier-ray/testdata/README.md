# verifier-ray testdata

Fixtures in this directory are exported from local `prover-ray` references and consumed by verifier-ray tests. Keep files small and deterministic.

The committed end-to-end fixtures live in:

```text
testdata/generated/verify.zig
```

`cmd/generate-testdata` writes them, together with the proof image of one of
their cases (generated, not committed), read by `test/proof_image_test.zig`:

```text
testdata/fixture_proof_image.bin
```

The image is the honest proof of the first case that populates every path the
test mutates; `verify.zig` records it as `image_case_index`. `make test`
rebuilds a missing or stale image with `-image-only`, which refuses to write it
unless the committed `verify.zig` is exactly what the generator produces now.

The real proof image used by the native and R5 smoke tests is generated (not
committed) by `codegen/generate-devmode-system`, alongside the system it
proves:

```text
testdata/generated/devmode_system.zig
testdata/devmode_proof_image.bin
```

Refresh all generated fixtures from `verifier-ray/` with:

```bash
make generate-testdata
```
