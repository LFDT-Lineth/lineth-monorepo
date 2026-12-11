#!/bin/sh
# Regenerates the RISC-V rollup contract test fixtures from the current
# prover-ray code. Run from prover-ray/. Counterpart of the legacy
# prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh.
set -eu

OUT=../contracts/test/hardhat/_testData/riscv

mkdir -p "$OUT"
# Remove only what this tool writes, so stale scenarios do not linger.
find "$OUT" -name '*.json' -delete
find "$OUT" -name 'TestPlonkVerifierRiscVDev.sol' -delete

go run ./cmd/contract-fixtures -out "$OUT" ./cmd/contract-fixtures/scenarios/*.json
