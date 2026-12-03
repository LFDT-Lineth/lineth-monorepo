#!/usr/bin/env bash
# Installs what the native guest build is missing: the Zig in .zigversion (into ~/.local), Nim and
# LLVM (install-constantine-deps), and Go. Steps whose tools are already there are skipped; name
# steps to run only those. Run it with `make -C riscv-guests install-deps [STEPS=...]`, which puts
# ~/.local/bin on PATH and passes the pinned sha256 of each host's Zig tarball.
#
# Usage: scripts/install-deps.sh [zig] [constantine] [go]   (default: all three)
# Env:   ZIG_LINUX_X64_SHA256, ZIG_LINUX_ARM64_SHA256, ZIG_MACOS_ARM64_SHA256, ZIG_MACOS_X64_SHA256
set -euo pipefail

DIR="$(cd "$(dirname "$0")/.." && pwd)"
fail() {
    echo "install-deps.sh: $*" >&2
    exit 1
}

install_zig() {
    local version host sha
    version="$(cat "$DIR/.zigversion")"
    [ "$(zig version 2>/dev/null || true)" != "$version" ] || return 0
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) host=x86_64-linux sha="${ZIG_LINUX_X64_SHA256:-}" ;;
        Linux-aarch64) host=aarch64-linux sha="${ZIG_LINUX_ARM64_SHA256:-}" ;;
        Darwin-arm64) host=aarch64-macos sha="${ZIG_MACOS_ARM64_SHA256:-}" ;;
        Darwin-x86_64) host=x86_64-macos sha="${ZIG_MACOS_X64_SHA256:-}" ;;
        *) fail "unsupported host for Zig: $(uname -sm)" ;;
    esac
    [ -n "$sha" ] || fail "no pinned sha256 for the $host Zig tarball (run make -C riscv-guests install-deps)"
    "$DIR/scripts/install-pinned-toolchain.sh" \
        "https://ziglang.org/download/$version/zig-$host-$version.tar.xz" "$sha" "$HOME/.local/zig-$version" zig
}

install_constantine() {
    make -C "$DIR" --no-print-directory check-constantine-deps 2>/dev/null ||
        make -C "$DIR" --no-print-directory install-constantine-deps
}

install_go() {
    command -v go >/dev/null && return 0
    [ "$(uname -s)" = Darwin ] || fail "Go not found: install it from https://go.dev/dl"
    brew install go
}

[ $# -gt 0 ] || set -- zig constantine go
for step in "$@"; do
    case "$step" in
        zig | constantine | go) "install_$step" ;;
        *) fail "unknown step: $step" ;;
    esac
done
