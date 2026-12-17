#!/usr/bin/env bash
# Prints the program VK of a guest's dev-zkvm proofs, which L1 must allowlist to finalize them: its Program ID with
# each 4-byte big-endian limb reduced modulo KoalaBear (2^31 - 2^24 + 1), as devProgramVK in backend/core.go does.
#
# Usage: scripts/dev-program-vk.sh <program id>
set -euo pipefail

id="${1:?usage: dev-program-vk.sh <program id>}"
[[ "$id" =~ ^0x[0-9a-f]{64}$ ]] || { echo "dev-program-vk.sh: Program ID must be 0x + 64 lowercase hex" >&2; exit 1; }

vk=0x
for i in 0 1 2 3 4 5 6 7; do
    vk+=$(printf '%08x' $((0x${id:2+8*i:8} % 0x7f000001)))
done
echo "$vk"
