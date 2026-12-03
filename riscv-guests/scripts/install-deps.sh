#!/usr/bin/env bash
# Installs what the native guest build is missing: the Zig in .zigversion (into ~/.local), Nim and
# LLVM (install-constantine-deps), and Go. Run it with `make -C riscv-guests install-deps`, which
# passes the pinned sha256 of each host's Zig tarball.
#
# Env: ZIG_LINUX_X64_SHA256, ZIG_LINUX_ARM64_SHA256, ZIG_MACOS_ARM64_SHA256, ZIG_MACOS_X64_SHA256
set -euo pipefail

DIR="$(cd "$(dirname "$0")/.." && pwd)"
export PATH="$HOME/.local/bin:$PATH"

fail() {
    echo "install-deps.sh: $*" >&2
    exit 1
}

install_zig() {
    local version="$1" host sha
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) host=x86_64-linux sha="${ZIG_LINUX_X64_SHA256:-}" ;;
        Linux-aarch64) host=aarch64-linux sha="${ZIG_LINUX_ARM64_SHA256:-}" ;;
        Darwin-arm64) host=aarch64-macos sha="${ZIG_MACOS_ARM64_SHA256:-}" ;;
        Darwin-x86_64) host=x86_64-macos sha="${ZIG_MACOS_X64_SHA256:-}" ;;
        *) fail "unsupported host for Zig: $(uname -sm)" ;;
    esac
    [ -n "$sha" ] || fail "no pinned sha256 for the $host Zig tarball"

    local name="zig-$host-$version"
    tmp="$(mktemp -d)"
    trap 'rm -rf "$tmp"' EXIT
    curl --fail --location --silent --show-error "https://ziglang.org/download/$version/$name.tar.xz" -o "$tmp/zig.tar.xz"
    local got
    if command -v sha256sum >/dev/null 2>&1; then got="$(sha256sum "$tmp/zig.tar.xz")"; else got="$(shasum -a 256 "$tmp/zig.tar.xz")"; fi
    [ "${got%% *}" = "$sha" ] || fail "sha256 mismatch for $name.tar.xz"

    mkdir -p "$HOME/.local/share" "$HOME/.local/bin"
    rm -rf "${HOME:?}/.local/share/$name"
    tar -xJf "$tmp/zig.tar.xz" -C "$HOME/.local/share"
    ln -sfn "$HOME/.local/share/$name/zig" "$HOME/.local/bin/zig"
    echo "Installed Zig $version: $HOME/.local/bin/zig"
}

zig_version="$(cat "$DIR/.zigversion")"
[ "$(zig version 2>/dev/null || true)" = "$zig_version" ] || install_zig "$zig_version"

# Homebrew's LLVM is keg-only, and the guest build looks for it there.
if ! command -v nim >/dev/null || ! command -v nimble >/dev/null ||
    ! { command -v llvm-ar >/dev/null || [ -x /opt/homebrew/opt/llvm/bin/llvm-ar ]; }; then
    make -C "$DIR" --no-print-directory install-constantine-deps
fi

if ! command -v go >/dev/null; then
    [ "$(uname -s)" = Darwin ] || fail "Go not found: install it from https://go.dev/dl"
    brew install go
fi
