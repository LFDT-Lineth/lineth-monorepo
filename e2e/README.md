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
- `LOCAL_L2_RPC_URL`: optional local L2 RPC override.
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

The stack runs prover-ray in dev-zkvm: it builds the l2-execution, rollup and rollup-aggregation (finalization) guests from the checkout and executes them, and the coordinator uses the native DA codec.
The guests are built natively, so this needs Zig, Nim, clang and Go; the stack installs what is missing (`make -C riscv-guests install-deps`; on Linux, Nim and LLVM come from `sudo apt-get` and Go must already be installed).
Set `LINETH_RISCV_PROVER_MODE=dev-mock` on `make start-env-with-riscv` for placeholder proofs, with no guest build; the coordinator still uses the native DA codec. L1 does not finalize placeholder proofs, so the e2e suite needs dev-zkvm.

To run released guests instead, download them and pass their folders:

```bash
gh release download releases/riscv-rollup/v0.1.0-rc1 --pattern 'rollup-v*.elf' --dir tmp/rollup-guest
LINETH_RISCV_ROLLUP_GUEST_ARTIFACTS=$PWD/tmp/rollup-guest make start-env-with-riscv
```

`LINETH_RISCV_L2_EXECUTION_GUEST_ARTIFACTS` and `LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS` do the same for the l2-execution and rollup-aggregation guests.

To run prover-ray from the checkout, build its image and set `LINETH_PROVER_RAY_TAG`:

```bash
make -C prover-ray docker-build IMAGE_TAG=local
LINETH_PROVER_RAY_TAG=local make start-env-with-riscv
```

CI runs this suite on pull requests and pushes to `main` that change what it covers, in dev-zkvm with prover-ray and the guests built from the commit.
Each guest ELF is cached by its inputs (`riscv-guests/`, plus `verifier-ray/` and its generated devmode system for the rollup and rollup-aggregation guests), so commits that leave a guest alone reuse the last build.

### zkEVM to RISC-V migration

```bash
make start-env-with-riscv-migration
pnpm -F e2e run test:riscv-migration:local
```

The stack starts as zkEVM on LinethRollup V8, with prover-ray in dev-zkvm next to the zkEVM prover.
The coordinator switches to RISC-V at a cutover ten minutes after it starts.

The run has three steps:

1. `test:local`, on zkEVM. Start it as soon as the stack is up: L1 finalization pauses from the cutover until the upgrade, so the specs must finish before the cutover.
2. The migration test. It waits for L1 to finalize the last pre-RISC-V block, upgrades the proxy to V9 with `reinitializeLineaRollupV10`, sets the verifier and the guests' program keys as the security council, and checks that the first RISC-V blocks finalize.
3. `test:riscv:local`, on the upgraded stack.

A stack migrates once, so start a fresh one for each run.
`make start-env-with-riscv-migration` takes the same guest variables as `make start-env-with-riscv`, and needs prover-ray in dev-zkvm, the default.

CI runs it on demand only, before releases: dispatch the "Reusable: Run E2E Tests" workflow with the `riscv-migration` stack.
