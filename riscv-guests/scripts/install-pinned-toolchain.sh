#!/usr/bin/env bash
# Installs a toolchain (Zig, Nim) from its release .tar.xz, pinned by sha256: downloads it, checks
# the sha256, unpacks it into <dir> without its top folder, and links each <bin> (a path inside
# <dir>) into ~/.local/bin.
#
# Usage: scripts/install-pinned-toolchain.sh <url> <sha256> <dir> <bin>...
set -euo pipefail

url="$1" sha="$2" dir="$3"
shift 3
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

curl --fail --location --silent --show-error "$url" -o "$tmp/archive.tar.xz"
if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "$tmp/archive.tar.xz")"
else
    got="$(shasum -a 256 "$tmp/archive.tar.xz")"
fi
got="${got%% *}"
[ "$got" = "$sha" ] || { echo "sha256 mismatch for ${url##*/}: expected $sha, got $got" >&2; exit 1; }

rm -rf "$dir"
mkdir -p "$dir" "$HOME/.local/bin"
tar -xJf "$tmp/archive.tar.xz" --strip-components=1 -C "$dir"
for bin in "$@"; do ln -sfn "$dir/$bin" "$HOME/.local/bin/${bin##*/}"; done
