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

CI runs this suite on pushes to `main` only, in dev-zkvm with prover-ray built from the commit and the released l2-execution guest pinned by `E2E_GUEST_VERSION` in the root `Makefile`, as in production.
To run against a released guest locally, download it and point `RISCV_GUEST_ARTIFACTS` at the folder:

```bash
GUEST_VERSION=0.1.0 prover-ray/scripts/download-guest.sh tmp/guest-release
LINEA_PROVER_RAY_TAG=local RISCV_PROVER_MODE=dev-zkvm RISCV_GUEST_ARTIFACTS=$PWD/tmp/guest-release make start-env-with-riscv
```
