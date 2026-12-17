#!/usr/bin/env bash
# Installs what the native guest build is missing: the Zig in .zigversion, Nim with nimble and
# LLVM clang for the freestanding Constantine build, and Go. Zig and Nim go into ~/.local. Steps
# whose tools are already there are skipped; name steps to run only those (CI runs `zig` in
# setup-zig and `constantine` in the setup actions).
#
# Usage: scripts/install-deps.sh [constantine] [zig] [go]   (default: all three)
set -euo pipefail

DIR="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
export PATH="$HOME/.local/bin:$PATH"

# sha256 of zig-<host>-<.zigversion>.tar.xz (minisign-verified); update with .zigversion.
ZIG_LINUX_X64_SHA256=3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a
ZIG_LINUX_ARM64_SHA256=a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795
ZIG_MACOS_ARM64_SHA256=75f1bc7a1e9852f17ec9a0c1895f767c4ec56d46bc8a834920eece1d0359dd8d
ZIG_MACOS_X64_SHA256=9af07b20319fbd0c92ee46ad23e81d6a782b1aaea2cfb8dcbff35f1d2c7ddbb7

NIM_VERSION=2.2.10
CHOOSENIM_VERSION=0.8.16
CHOOSENIM_LINUX_X64_SHA256=1034e03564b3e5b5321646f9ce290cc4d3cdff0cf0e9b523d43f0db8b9a45c74
# The sha256 values of the Nim tarballs are the contents of the published nim-lang.org .sha256 files.
NIM_LINUX_ARM64_SHA256=cd86a6e2bcbf029c4870aa51df5c0169345dbf9959889112fd15d403c13ae33a
NIM_MACOSX_ARM64_SHA256=9a3b012d0680d11d6163dd2f145470b090c1045f5e634f42daf119bea1cb2b5e
NIM_MACOSX_X64_SHA256=35df59b9bbe9f5dfcdf40a82b41037e6ac499e2ec0be6688cd3dd0e55c8bc851

fail() {
    echo "install-deps.sh: $*" >&2
    exit 1
}

sha256() {
    if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

# Downloads a release .tar.xz, checks it against its pinned sha256, unpacks it into <dir> without its
# top folder and links each <bin> (a path inside <dir>) into ~/.local/bin. Returns non-zero on
# failure, so callers can try another source.
install_tarball() {
    local url="$1" sha="$2" dir="$3" got bin
    shift 3
    curl --fail --location --silent --show-error "$url" -o "$TMP/archive.tar.xz" || return 1
    got="$(sha256 "$TMP/archive.tar.xz")"
    if [ "$got" != "$sha" ]; then
        echo "install-deps.sh: sha256 mismatch for ${url##*/}: expected $sha, got $got" >&2
        return 1
    fi
    rm -rf "$dir" && mkdir -p "$dir" "$HOME/.local/bin" || return 1
    tar -xJf "$TMP/archive.tar.xz" --strip-components=1 -C "$dir" || return 1
    for bin in "$@"; do
        ln -sfn "$dir/$bin" "$HOME/.local/bin/${bin##*/}" || return 1
    done
}

install_zig() {
    local version host sha
    version="$(cat "$DIR/.zigversion")"
    [ "$(zig version 2>/dev/null || true)" != "$version" ] || return 0
    case "$(uname -s)-$(uname -m)" in
        Linux-x86_64) host=x86_64-linux sha=$ZIG_LINUX_X64_SHA256 ;;
        Linux-aarch64) host=aarch64-linux sha=$ZIG_LINUX_ARM64_SHA256 ;;
        Darwin-arm64) host=aarch64-macos sha=$ZIG_MACOS_ARM64_SHA256 ;;
        Darwin-x86_64) host=x86_64-macos sha=$ZIG_MACOS_X64_SHA256 ;;
        *) fail "unsupported host for Zig: $(uname -sm)" ;;
    esac
    # Zig asks automated downloads to try its community mirrors in random order, with ziglang.org as
    # the fallback; any copy is accepted only if it matches the pinned sha256.
    local file="zig-$host-$version.tar.xz" base
    for base in $(curl -fsSL https://ziglang.org/download/community-mirrors.txt 2>/dev/null | sort -R) \
        "https://ziglang.org/download/$version"; do
        install_tarball "$base/$file" "$sha" "$HOME/.local/zig-$version" zig && return 0
        echo "install-deps.sh: $base failed, trying the next source" >&2
    done
    fail "could not download $file from any mirror or ziglang.org"
}

nim_version() {
    nim --version 2>/dev/null | sed -n '1s/.*Version \([0-9][0-9.]*\).*/\1/p'
}

# The Constantine build runs nim, nimble, clang, llvm-ar and llvm-nm.
constantine_ready() {
    local tool
    for tool in nim nimble clang llvm-ar llvm-nm; do
        command -v "$tool" >/dev/null || return 1
    done
    [ "$(nim_version)" = "$NIM_VERSION" ]
}

install_nim_tarball() {
    local url="https://nim-lang.org/download/nim-$NIM_VERSION-$1.tar.xz"
    install_tarball "$url" "$2" "$HOME/.local/nim-$NIM_VERSION" bin/nim bin/nimble || fail "could not install $url"
}

install_choosenim_nim() {
    local name="choosenim-${CHOOSENIM_VERSION}_linux_amd64"
    curl --fail --location --silent --show-error \
        "https://github.com/nim-lang/choosenim/releases/download/v$CHOOSENIM_VERSION/$name" -o "$TMP/$name"
    [ "$(sha256 "$TMP/$name")" = "$CHOOSENIM_LINUX_X64_SHA256" ] || fail "sha256 mismatch for $name"
    mkdir -p "$HOME/.local/bin"
    install -m 0755 "$TMP/$name" "$HOME/.local/bin/choosenim"
    "$HOME/.local/bin/choosenim" "$NIM_VERSION" -y --choosenimDir:"$HOME/.choosenim" --nimbleDir:"$HOME/.local"
}

install_constantine() {
    # Homebrew's LLVM is keg-only; the guest build looks for it there too.
    if [ "$(uname -s)" = Darwin ] && command -v brew >/dev/null; then
        PATH="$(brew --prefix llvm)/bin:$PATH"
    fi
    constantine_ready && return 0

    if [ "$(uname -s)" = Darwin ]; then
        command -v brew >/dev/null || fail "Homebrew not found: https://brew.sh"
        brew list llvm >/dev/null 2>&1 || brew install llvm
        case "$(uname -m)" in
            arm64) install_nim_tarball macosx_arm64 "$NIM_MACOSX_ARM64_SHA256" ;;
            x86_64) install_nim_tarball macosx_x64 "$NIM_MACOSX_X64_SHA256" ;;
            *) fail "unsupported architecture for Nim: $(uname -m)" ;;
        esac
    else
        local sudo=""
        command -v sudo >/dev/null && sudo=sudo
        $sudo apt-get update -qq
        $sudo apt-get install -y --no-install-recommends build-essential ca-certificates clang curl git llvm xz-utils
        case "$(uname -m)" in
            x86_64 | amd64) install_choosenim_nim ;;
            aarch64 | arm64) install_nim_tarball linux_arm64 "$NIM_LINUX_ARM64_SHA256" ;;
            *) fail "unsupported architecture for Nim: $(uname -m)" ;;
        esac
    fi
    constantine_ready || fail "need Nim $NIM_VERSION, nimble, clang, llvm-ar and llvm-nm; found Nim $(nim_version)"
}

install_go() {
    command -v go >/dev/null && return 0
    [ "$(uname -s)" = Darwin ] || fail "Go not found: install it from https://go.dev/dl"
    brew install go
}

# constantine first: on Linux its apt install brings the curl and xz-utils the Zig install needs.
[ $# -gt 0 ] || set -- constantine zig go
for step in "$@"; do
    case "$step" in
        zig | constantine | go) "install_$step" ;;
        *) fail "unknown step: $step" ;;
    esac
done
