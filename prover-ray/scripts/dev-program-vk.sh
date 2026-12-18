#!/usr/bin/env bash
# Prints the program VKs of guests' dev-zkvm proofs, comma-separated, as L1 allowlists them: each Program ID with its
# 4-byte big-endian limbs reduced modulo KoalaBear (2^31 - 2^24 + 1), as devProgramVK in backend/core.go does.
#
# Usage: scripts/dev-program-vk.sh <program id>...
set -euo pipefail

[ $# -gt 0 ] || { echo "usage: dev-program-vk.sh <program id>..." >&2; exit 1; }

vks=()
for id in "$@"; do
    [[ "$id" =~ ^0x[0-9a-f]{64}$ ]] || { echo "dev-program-vk.sh: Program ID must be 0x + 64 lowercase hex" >&2; exit 1; }
    vk=0x
    for i in 0 1 2 3 4 5 6 7; do
        vk+=$(printf '%08x' $((0x${id:2+8*i:8} % 0x7f000001)))
    done
    vks+=("$vk")
done
(IFS=,; echo "${vks[*]}")
