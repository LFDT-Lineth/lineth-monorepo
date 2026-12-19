#!/usr/bin/env bash
# Checks out the besu-shomei-plugin repository at the pinned commit, like
# linea-besu/besu/scripts/checkout-and-resolve-version.sh does for Besu.
#
# Inputs (environment): PLUGIN_DIR, PLUGIN_REPO, PLUGIN_COMMIT
# Output: the checked-out commit on stdout
#
# Every git command below runs inside PLUGIN_DIR. If that directory is not a clone of PLUGIN_REPO
# (missing, pre-created empty, or a leftover of something else) it is re-created, and the script
# aborts rather than let git resolve to an enclosing repository such as this monorepo.
set -euo pipefail

: "${PLUGIN_DIR:?PLUGIN_DIR is required}"
: "${PLUGIN_REPO:?PLUGIN_REPO is required}"
: "${PLUGIN_COMMIT:?PLUGIN_COMMIT is required}"

is_clone_of_repo() {
  # a real clone has a .git/HEAD file, resolves to PLUGIN_DIR itself and tracks PLUGIN_REPO
  [ -f "$1/.git/HEAD" ] || return 1
  local top
  top="$(git -C "$1" rev-parse --show-toplevel 2>/dev/null)" || return 1
  [ "$(cd "$top" && pwd -P)" = "$(cd "$1" && pwd -P)" ] || return 1
  [ "$(git -C "$1" remote get-url origin 2>/dev/null)" = "$PLUGIN_REPO" ] || return 1
}

if ! is_clone_of_repo "$PLUGIN_DIR"; then
  if [ -e "$PLUGIN_DIR" ]; then
    echo "$PLUGIN_DIR is not a clone of $PLUGIN_REPO -- removing it before cloning" >&2
    rm -rf "$PLUGIN_DIR"
  fi
  mkdir -p "$(dirname "$PLUGIN_DIR")"
  echo "Cloning $PLUGIN_REPO into $PLUGIN_DIR" >&2
  git clone --quiet --filter=tree:0 --no-checkout "$PLUGIN_REPO" "$PLUGIN_DIR"
  is_clone_of_repo "$PLUGIN_DIR" || { echo "clone of $PLUGIN_REPO into $PLUGIN_DIR failed verification" >&2; exit 1; }
fi

cd "$PLUGIN_DIR"
if ! git cat-file -e "${PLUGIN_COMMIT}^{commit}" 2>/dev/null; then
  # a reachable commit can be fetched by its id; fall back to the whole remote otherwise
  git fetch --quiet origin "$PLUGIN_COMMIT" || git fetch --quiet origin
fi
git -c advice.detachedHead=false checkout --quiet --force "$PLUGIN_COMMIT"
git rev-parse HEAD
