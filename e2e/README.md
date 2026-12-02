# End to end tests

## Prerequisites

1. Install dependencies from the **repo root**:

```bash
pnpm install
```

2. Build workspace dependencies from the **repo root**:

```bash
pnpm run --filter="e2e..." build
```

3. Spin up the local environment from the **repo root**:

```bash
make start-env-with-tracing-v2-ci
```

4. For remote environments (devnet / sepolia), copy `.env.template` to `.env` and fill in the required values.

### Environment variables

`e2e/.env.template`:

```bash
# Optional: override default genesis file paths (local only)
# LOCAL_L1_GENESIS=
# LOCAL_L2_GENESIS=
# LOCAL_L2_RPC_URL=

# Optional: log level (defaults to "info")
# LOG_LEVEL=
```

Variable meanings:

- `LOCAL_L1_GENESIS`: optional absolute/relative path override for local L1 genesis file.
- `LOCAL_L2_GENESIS`: optional absolute/relative path override for local L2 genesis file.
- `LOCAL_L2_RPC_URL`: optional local L2 RPC override (`test:riscv:local` uses the sequencer).
- `LOG_LEVEL`: optional logger level (for example `debug`, `info`, `warn`, `error`).

## Run tests

### Local

Run these commands from the monorepo root.

| Command                                                       | Description                                                      |
|---------------------------------------------------------------|------------------------------------------------------------------|
| `pnpm -F e2e run test:local`                                 | All tests (excludes liveness, then runs liveness)     |
| `pnpm -F e2e run test:local:run "<file.spec.ts>"`            | Run one test suite                                               |
| `pnpm -F e2e run test:local:run "<file.spec.ts>" -t "<test name>"` | Run one test                                              |
| `pnpm -F e2e run test:liveness:local`                        | Sequencer liveness tests                                         |
| `pnpm -F e2e run test:sendbundle:local`                      | sendBundle RPC tests                                             |

If you are already inside `e2e/`, remove `-F e2e` and run the same scripts directly with `pnpm run`.

Examples:

```bash
# Run one test suite (all tests in opcodes.spec.ts)
pnpm -F e2e run test:local:run "opcodes.spec.ts"

# Run one test
pnpm -F e2e run test:local:run "opcodes.spec.ts" -t "Should be able to execute all opcodes"
```

### RISC-V

```bash
make start-env-with-riscv
pnpm -F e2e run test:riscv:local
```

Set `RISCV_PROVER_MODE=dev-zkvm` on both commands to execute the guest instead of returning placeholder proofs.
dev-zkvm needs a prover-ray image built from the current checkout, as CI does:

```bash
make -C prover-ray docker-build IMAGE_TAG=local
LINEA_PROVER_RAY_TAG=local RISCV_PROVER_MODE=dev-zkvm make start-env-with-riscv
```

`RISCV_PROVER_MODE=dev-zkvm-rollup` also runs the rollup guest, and the coordinator then uses the native DA codec.
The Docker guest build cannot build the rollup guest, so build both guests first and pass their folder:

```bash
make -C verifier-ray generate-devmode-system # the rollup guest compiles this generated file
make -C riscv-guests release-asset GUEST=l2-execution RELEASE_VERSION=0.0.0-dev RELEASE_DIR=$PWD/tmp/guests
make -C riscv-guests release-asset GUEST=rollup RELEASE_VERSION=0.0.0-dev RELEASE_DIR=$PWD/tmp/guests
LINEA_PROVER_RAY_TAG=local RISCV_PROVER_MODE=dev-zkvm-rollup RISCV_GUEST_ARTIFACTS=$PWD/tmp/guests make start-env-with-riscv
```

On Apple Silicon, build prover-ray natively and add `LINEA_PROVER_RAY_PLATFORM=linux/arm64`.

CI runs this suite on pushes to `main` only, in dev-zkvm with prover-ray and the guest built from the commit.
The guest ELF is cached by the `riscv-guests/` tree hash, so commits that leave the guest alone reuse the last build.
