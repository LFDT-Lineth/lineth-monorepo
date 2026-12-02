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

dev-zkvm builds the l2-execution and rollup guests from the checkout, and the coordinator then uses the native DA codec.
The rollup guest is built natively, so it needs Zig, Nim, clang and Go (see `make -C riscv-guests install-constantine-deps`).
To run released guests instead, download them and pass their folders:

```bash
gh release download releases/riscv-rollup/v0.1.0-rc1 --pattern 'rollup-v*.elf' --dir tmp/rollup-guest
LINEA_PROVER_RAY_TAG=local RISCV_PROVER_MODE=dev-zkvm RISCV_ROLLUP_GUEST_ARTIFACTS=$PWD/tmp/rollup-guest make start-env-with-riscv
```

`RISCV_L2_EXECUTION_GUEST_ARTIFACTS` does the same for the l2-execution guest.

On Apple Silicon, build prover-ray natively and add `LINEA_PROVER_RAY_PLATFORM=linux/arm64`.

CI runs this suite on pushes to `main` only, in dev-zkvm with prover-ray and the guests built from the commit.
Each guest ELF is cached by its inputs (`riscv-guests/`, plus `verifier-ray/` and its generated devmode system for the rollup guest), so commits that leave a guest alone reuse the last build.
