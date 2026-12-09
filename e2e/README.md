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
Set `LINETH_RISCV_PROVER_MODE=dev-mock` on both commands for placeholder proofs, with no guest build.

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

CI runs this suite on pushes to `main` only, in dev-zkvm with prover-ray and the guests built from the commit.
Each guest ELF is cached by its inputs (`riscv-guests/`, plus `verifier-ray/` and its generated devmode system for the rollup and rollup-aggregation guests), so commits that leave a guest alone reuse the last build.

### Pre-RISC-V to RISC-V transition

```bash
make start-env-with-riscv-transition
pnpm -F e2e run test:riscv-transition:local
```

The zkEVM stack produces Osaka blocks, proven by prover-v3 and finalized on L1, until the cutover (`LINETH_RISCV_CUTOVER_TIMESTAMP`, by default `LINETH_RISCV_CUTOVER_DELAY_SECONDS=200` after start), then Amsterdam blocks proven by prover-ray in dev-mock.
The coordinator's RISC-V stages start once L1 finalizes the last pre-RISC-V block.
The suite waits for the cutover, then checks that the last pre-RISC-V block is finalized on L1 and that prover-ray proves the blocks, rollups and aggregations from the cutover block.
It needs a coordinator and a prover-ray with the RISC-V rollup aggregation stage; to run them from the checkout, build their images and set `LINETH_COORDINATOR_TAG` and `LINETH_PROVER_RAY_TAG`.
CI runs this suite on pushes to `main` that change either stack, as a check that is not required, with prover-ray built from the commit and the other images from the commit's image build or `develop`.
It can also be dispatched from "Reusable: Run E2E Tests" with `stack: riscv-transition`; images that run does not build come from `develop`.
