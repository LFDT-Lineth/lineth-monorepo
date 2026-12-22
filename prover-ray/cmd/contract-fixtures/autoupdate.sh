#!/bin/sh
# Regenerates the RISC-V rollup contract test fixtures and the dev verifier
# from the current prover-ray code (issue #4830). Run from prover-ray/.
# Counterpart of the legacy
# prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh.
# The outputs are not committed (see .gitignore): run this before the
# contract tests that read them.
#
# The aggregation guest is built from this checkout, unless
# LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS names a directory holding a
# built rollup-aggregation-v<program id>.elf (CI restores one from its cache).
set -eu

OUT=../contracts/test/hardhat/_testData/riscv
VERIFIER_DIR=../contracts/src/_testing/unit/verifiers

GUEST_DIR=$(mktemp -d)
trap 'rm -r "$GUEST_DIR"' EXIT
GUEST=rollup-aggregation ./scripts/stage-guest.sh "$GUEST_DIR" ${LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS:+"$LINETH_RISCV_ROLLUP_AGGREGATION_GUEST_ARTIFACTS"}

mkdir -p "$OUT"
# Remove only what this tool writes, so a deleted or renamed scenario leaves
# no fixtures, nor an empty directory the contract test would take for one.
find "$OUT" -name '*.json' -delete
find "$OUT" -mindepth 1 -type d -empty -delete

go run ./cmd/contract-fixtures -guest-dir "$GUEST_DIR" -out "$OUT" -verifier-dir "$VERIFIER_DIR" \
	./cmd/contract-fixtures/scenarios/*.json
