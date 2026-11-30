#!/usr/bin/env bash
# Downloads a pinned guest ELF from its GitHub release into a folder, for stage-guest.sh.
# Needs gh, authenticated through GH_TOKEN in CI.
#
# Usage: scripts/download-guest.sh <out dir>
# Env:   GUEST_VERSION (required, e.g. 0.1.0), GUEST (default l2-execution),
#        GH_REPO (default LFDT-Lineth/lineth-monorepo)
set -euo pipefail

OUT="${1:?usage: download-guest.sh <out dir>}"
GUEST_VERSION="${GUEST_VERSION:?GUEST_VERSION must pin the guest release, e.g. 0.1.0}"
GUEST="${GUEST:-l2-execution}"
export GH_REPO="${GH_REPO:-LFDT-Lineth/lineth-monorepo}"
tag="releases/riscv-$GUEST/v${GUEST_VERSION#v}"

mkdir -p "$OUT"
gh release download "$tag" --pattern "$GUEST-v*.elf" --dir "$OUT" --clobber
echo "Downloaded $GUEST guest from $GH_REPO release $tag" >&2
