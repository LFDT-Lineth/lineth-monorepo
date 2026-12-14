#!/usr/bin/env bash
#
# Build (and optionally publish) a Lineth Docker image with `docker buildx`.
#
# Single source of truth shared by CI (.github/actions/docker-build-publish)
# and local runs (`make docker-build-<image>`), so a local build exercises the
# same buildx invocation as the pipeline.
#
# Every option can be given as a flag or as an environment variable, so the
# GitHub composite action can pass its (multiline) inputs straight through.
#
# `--service KEY` takes the per-image recipe (image name, Dockerfile, context,
# build args, build contexts, Node version, push platforms) from the registry in
# .github/docker-services.json instead of from flags. CI and `make
# docker-build-<service>` both use it, so the recipe lives in exactly one place.
#
# Written for bash 3.2 so it also runs on stock macOS.

set -euo pipefail

die() {
  if [[ "${GITHUB_ACTIONS:-}" == "true" ]]; then
    echo "::error::$*" >&2
  else
    echo "ERROR: $*" >&2
  fi
  exit 1
}

warn() {
  echo "WARNING: $*" >&2
}

usage() {
  cat <<'EOF'
Usage: scripts/docker/build-image.sh --tags TAGS (--service KEY | --image-name NAME --dockerfile PATH) [options]

Required:
  --tags TAGS               Comma-separated tags. The first one is the primary   [env: IMAGE_TAGS]
                            tag: it is the only tag applied to a local (--load)
                            build and the one used by --save-to.
  --image-name NAME         Image repository, e.g. consensys/linea-coordinator   [env: IMAGE_NAME]
  --dockerfile PATH         Path to the Dockerfile                               [env: DOCKERFILE_PATH]
                            (--image-name and --dockerfile are not needed with --service)

Options:
  --service KEY             Take the image name, Dockerfile, context, build args,
                            build contexts, NODE_VERSION build arg (services with
                            "node": true), push platforms and provenance setting
                            from the entry KEY
                            of .github/docker-services.json. Explicit flags win
                            over the entry; --build-arg/--build-context items are
                            added after the entry's. In this mode the image name,
                            Dockerfile and context are read from --image-name /
                            --dockerfile / --context only, never from the
                            IMAGE_NAME / DOCKERFILE_PATH / LINETH_BUILD_CONTEXT_DIR
                            env vars.
                            Needs jq and must run from the repository root.      [env: DOCKER_SERVICE]
  --node-version V          Value of the NODE_VERSION build arg for --service
                            entries that need it (default: contents of .nvmrc)   [env: LINETH_NODE_VERSION]
  --context PATH            Build context directory (default: .)                 [env: LINETH_BUILD_CONTEXT_DIR]
  --build-arg K=V           Repeatable                                           [env: BUILD_ARGS, one per line]
  --build-context NAME=PATH Repeatable named build context                       [env: BUILD_CONTEXTS, one per line]
  --secret SPEC             Repeatable buildx secret                             [env: BUILD_SECRETS, one per line]
                            e.g. id=mysecret,src=/path or id=mysecret,env=VAR
  --platforms LIST          Comma-separated platforms
                            (default: linux/amd64, or linux/amd64,linux/arm64
                            when --push)                                         [env: PLATFORMS]
  --push                    Push all tags instead of loading the primary tag
                            into the local docker image store                    [env: PUSH_IMAGE=true]
  --save-to FILE            After a successful --load build, write the primary
                            image to FILE as a gzipped tarball                   [env: SAVE_TO]
  --registry-cache          Import/export the shared registry build cache
                            (<image>:buildcache-<arch>). Export only happens
                            with --push. Default: on in CI, off locally.         [env: REGISTRY_CACHE=true|false]
  --no-registry-cache       Disable the registry build cache.
  --provenance VALUE        Buildx provenance attestation setting, e.g. false.   [env: PROVENANCE]
  --no-cache                Pass --no-cache to buildx, ignoring all layer cache. [env: NO_CACHE=true]
  --progress MODE           Buildx progress output mode, e.g. plain.             [env: PROGRESS]
  --builder NAME            Use (and create if missing) this buildx builder.     [env: DOCKER_BUILDER]
                            Created with the docker-container driver, which is
                            what CI uses. Leave empty to use the current builder.
  --dry-run                 Print the commands instead of running them.          [env: DRY_RUN=true]
  --no-license-check        Skip the /licenses and license label check, for
                            downstream images that do not ship the Lineth
                            license files.                                       [env: LICENSE_CHECK=false]

VERSION, VCS_REF and BUILD_DATE build args are injected automatically (from the
primary tag, GITHUB_SHA or git HEAD, and the current UTC time) so every image
carries provenance labels. Override with the LINETH_VCS_REF / LINETH_BUILD_DATE
env vars.

The Docker CLI's own variables (DOCKER_CONTEXT, DOCKER_HOST, DOCKER_CONFIG, ...) are
neither read nor changed by this script: they reach `docker` exactly as the caller
set them. That is why the build context has its own LINETH_BUILD_CONTEXT_DIR name.
  -h, --help                Show this help.
EOF
}

IMAGE_NAME="${IMAGE_NAME:-}"
IMAGE_TAGS="${IMAGE_TAGS:-}"
DOCKERFILE_PATH="${DOCKERFILE_PATH:-}"
# Not named DOCKER_CONTEXT: that is the Docker CLI's (and buildx's) context-name variable, so reading
# it here would take a user's `export DOCKER_CONTEXT=colima` for a path, and assigning it would hand
# the build path to the `docker buildx` child as a context name (an inherited variable stays exported).
LINETH_BUILD_CONTEXT_DIR="${LINETH_BUILD_CONTEXT_DIR:-.}"
PLATFORMS="${PLATFORMS:-}"
PUSH_IMAGE="${PUSH_IMAGE:-false}"
SAVE_TO="${SAVE_TO:-}"
DOCKER_BUILDER="${DOCKER_BUILDER:-}"
DRY_RUN="${DRY_RUN:-false}"
NO_CACHE="${NO_CACHE:-false}"
LICENSE_CHECK="${LICENSE_CHECK:-true}"
PROGRESS="${PROGRESS:-}"
PROVENANCE="${PROVENANCE:-}"
# Registry cache defaults on in CI (where it is populated and warm) and off
# locally, so a local build needs neither network nor registry credentials.
REGISTRY_CACHE="${REGISTRY_CACHE:-${GITHUB_ACTIONS:-false}}"

# Service registry (see --service). DOCKER_SERVICES_FILE exists so tests can point at a fixture.
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../.." && pwd)"
DOCKER_SERVICE="${DOCKER_SERVICE:-}"
DOCKER_SERVICES_FILE="${DOCKER_SERVICES_FILE:-${REPO_ROOT}/.github/docker-services.json}"
LINETH_NODE_VERSION="${LINETH_NODE_VERSION:-}"
# What was given as a flag, as opposed to inherited from the environment: with --service only
# these may override the registry entry (see resolve_service).
OPT_IMAGE_NAME=""
OPT_DOCKERFILE_PATH=""
OPT_BUILD_CONTEXT_DIR=""

BUILD_ARG_ITEMS=()
BUILD_CONTEXT_ITEMS=()
SECRET_ITEMS=()

# Trim leading/trailing whitespace.
trim() {
  local s="$1"
  s="${s#"${s%%[![:space:]]*}"}"
  s="${s%"${s##*[![:space:]]}"}"
  printf '%s' "$s"
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --image-name) IMAGE_NAME="$2"; OPT_IMAGE_NAME="$2"; shift 2 ;;
    --tags) IMAGE_TAGS="${IMAGE_TAGS:+${IMAGE_TAGS},}$2"; shift 2 ;;
    --dockerfile) DOCKERFILE_PATH="$2"; OPT_DOCKERFILE_PATH="$2"; shift 2 ;;
    --context) LINETH_BUILD_CONTEXT_DIR="$2"; OPT_BUILD_CONTEXT_DIR="$2"; shift 2 ;;
    --service) DOCKER_SERVICE="$2"; shift 2 ;;
    --node-version) LINETH_NODE_VERSION="$2"; shift 2 ;;
    --build-arg) BUILD_ARG_ITEMS+=("$2"); shift 2 ;;
    --build-context) BUILD_CONTEXT_ITEMS+=("$2"); shift 2 ;;
    --secret) SECRET_ITEMS+=("$2"); shift 2 ;;
    --platforms) PLATFORMS="$2"; shift 2 ;;
    --push) PUSH_IMAGE=true; shift ;;
    --save-to) SAVE_TO="$2"; shift 2 ;;
    --provenance) PROVENANCE="$2"; shift 2 ;;
    --no-cache) NO_CACHE=true; shift ;;
    --progress) PROGRESS="$2"; shift 2 ;;
    --registry-cache) REGISTRY_CACHE=true; shift ;;
    --no-registry-cache) REGISTRY_CACHE=false; shift ;;
    --builder) DOCKER_BUILDER="$2"; shift 2 ;;
    --dry-run) DRY_RUN=true; shift ;;
    --no-license-check) LICENSE_CHECK=false; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown argument: $1" ;;
  esac
done

# Append each non-empty, trimmed line of a multiline env var to an array.
collect_lines() {
  local target="$1" value="$2" line
  [[ -n "$value" ]] || return 0
  while IFS= read -r line; do
    line="$(trim "$line")"
    [[ -n "$line" ]] || continue
    eval "${target}+=(\"\$line\")"
  done <<< "$value"
}

# --- service registry -------------------------------------------------------
# One field of the --service entry, as raw jq output (empty when absent). Called as
# `x="$(service_field ...)"` so that a failure aborts the script under `set -e`.
service_field() {
  local out
  out="$(jq -r --arg k "$DOCKER_SERVICE" ".[\$k] | $1" "$DOCKER_SERVICES_FILE")" \
    || die "cannot read '$1' of service '${DOCKER_SERVICE}' in ${DOCKER_SERVICES_FILE}"
  printf '%s' "$out"
}

# Fill the recipe from the registry entry. Per field: explicit flag > registry entry > default.
# Image name, Dockerfile and context ignore IMAGE_NAME / DOCKERFILE_PATH / LINETH_BUILD_CONTEXT_DIR
# from the environment here, so a stray generic name such as IMAGE_NAME cannot silently retarget a
# registry entry. Callers that want to override the entry pass flags. (DOCKER_CONTEXT, the Docker
# CLI's context name that Colima, OrbStack and Rancher Desktop users export, is never read at all.)
resolve_service() {
  command -v jq >/dev/null 2>&1 \
    || die "--service needs jq (macOS: brew install jq; Debian/Ubuntu: apt-get install jq)"
  [[ -f "$DOCKER_SERVICES_FILE" ]] || die "service registry not found: ${DOCKER_SERVICES_FILE}"

  local known has image dockerfile context platforms provenance node_flag node_version args contexts
  known="$(jq -r 'keys | join(", ")' "$DOCKER_SERVICES_FILE")" \
    || die "cannot parse the service registry ${DOCKER_SERVICES_FILE}"
  has="$(jq -r --arg k "$DOCKER_SERVICE" 'has($k)' "$DOCKER_SERVICES_FILE")" \
    || die "cannot parse the service registry ${DOCKER_SERVICES_FILE}"
  [[ "$has" == "true" ]] || die "unknown service '${DOCKER_SERVICE}'. Known services: ${known}"

  image="$(service_field '.image_name // ""')"
  dockerfile="$(service_field '.dockerfile_path // ""')"
  context="$(service_field '.docker_context // ""')"
  platforms="$(service_field '(.push_platforms // []) | join(",")')"
  # Not `.provenance // ""`: jq's `//` treats a boolean false as absent, and false is the useful value.
  provenance="$(service_field 'if has("provenance") and .provenance != null then (.provenance | tostring) else "" end')"
  node_flag="$(service_field '.node // false')"
  args="$(service_field '(.build_args // [])[]')"
  contexts="$(service_field '(.build_contexts // [])[]')"

  IMAGE_NAME="${OPT_IMAGE_NAME:-$image}"
  DOCKERFILE_PATH="${OPT_DOCKERFILE_PATH:-$dockerfile}"
  LINETH_BUILD_CONTEXT_DIR="${OPT_BUILD_CONTEXT_DIR:-${context:-.}}"

  # Only a push builds for the entry's platforms; a local build keeps the single-platform default.
  if [[ -z "$PLATFORMS" && "$PUSH_IMAGE" == "true" && -n "$platforms" ]]; then
    PLATFORMS="$platforms"
  fi

  # An explicit --provenance / PROVENANCE wins over the entry's. (An `if`, not `[[ ]] && ...`: as the
  # last statement of a function that would return 1 and abort the script under `set -e`.)
  if [[ -z "$PROVENANCE" && -n "$provenance" ]]; then
    PROVENANCE="$provenance"
  fi

  # The registry's build args and contexts come first and the caller's after, so that a caller
  # --build-arg of the same name still wins (buildx takes the last occurrence).
  local svc_args=() svc_contexts=()
  collect_lines svc_args "$args"
  collect_lines svc_contexts "$contexts"
  if [[ "$node_flag" == "true" ]]; then
    node_version="$LINETH_NODE_VERSION"
    if [[ -z "$node_version" ]]; then
      [[ -f "${REPO_ROOT}/.nvmrc" ]] || die "service '${DOCKER_SERVICE}' needs a Node.js version but ${REPO_ROOT}/.nvmrc is missing"
      node_version="$(tr -d '[:space:]' < "${REPO_ROOT}/.nvmrc")"
    fi
    [[ -n "$node_version" ]] || die "service '${DOCKER_SERVICE}' needs a Node.js version but .nvmrc is empty"
    svc_args+=("NODE_VERSION=${node_version}")
  fi
  BUILD_ARG_ITEMS=(${svc_args[@]+"${svc_args[@]}"} ${BUILD_ARG_ITEMS[@]+"${BUILD_ARG_ITEMS[@]}"})
  BUILD_CONTEXT_ITEMS=(${svc_contexts[@]+"${svc_contexts[@]}"} ${BUILD_CONTEXT_ITEMS[@]+"${BUILD_CONTEXT_ITEMS[@]}"})
}

if [[ -n "$DOCKER_SERVICE" ]]; then
  resolve_service
fi

[[ -n "$IMAGE_NAME" ]] || { usage >&2; die "--image-name is required (or --service)"; }
[[ -n "$DOCKERFILE_PATH" ]] || { usage >&2; die "--dockerfile is required (or --service)"; }
# Missing inputs are fatal for a real build, but only a warning under --dry-run:
# a dry run is for showing the command, which is useful before the artefacts the
# build context depends on have been assembled.
require_path() {
  # `test` is used rather than `[[ ]]` because the -f/-d operator is dynamic here.
  local kind="$1" flag="$2" path="$3"
  if test -"$flag" "$path"; then
    return 0
  fi
  if [[ "$DRY_RUN" == "true" ]]; then
    warn "${kind} not found: ${path}"
  else
    die "${kind} not found: ${path}"
  fi
}

require_path "Dockerfile" f "$DOCKERFILE_PATH"
require_path "build context" d "$LINETH_BUILD_CONTEXT_DIR"

collect_lines BUILD_ARG_ITEMS "${BUILD_ARGS:-}"
collect_lines BUILD_CONTEXT_ITEMS "${BUILD_CONTEXTS:-}"
collect_lines SECRET_ITEMS "${BUILD_SECRETS:-}"

# --- tags -------------------------------------------------------------------
# Split on commas, trim, drop empties, de-duplicate while keeping the first
# occurrence order. The first surviving entry is the primary tag.
TAGS=()
add_tag() {
  local candidate="$1" existing
  for existing in ${TAGS[@]+"${TAGS[@]}"}; do
    [[ "$existing" == "$candidate" ]] && return 0
  done
  TAGS+=("$candidate")
}

if [[ -n "$IMAGE_TAGS" ]]; then
  IFS=',' read -ra PARSED_TAGS <<< "$IMAGE_TAGS"
  for raw_tag in ${PARSED_TAGS[@]+"${PARSED_TAGS[@]}"}; do
    trimmed="$(trim "$raw_tag")"
    [[ -n "$trimmed" ]] && add_tag "$trimmed"
  done
fi

if [[ ${#TAGS[@]} -eq 0 ]]; then
  die "no image tags resolved from --tags/IMAGE_TAGS — in CI this usually means the upstream version-tag job was cancelled or failed. Failing early to avoid an invalid Docker tag."
fi

PRIMARY_IMAGE="${IMAGE_NAME}:${TAGS[0]}"

# --- image metadata ---------------------------------------------------------
# Every first-party Dockerfile declares these ARGs and turns them into
# org.label-schema.* labels. Injecting them here is what keeps published images
# traceable to a commit without each workflow repeating the same three lines.
# They are emitted before any caller-supplied --build-arg, so a caller can still
# override them (buildx takes the last occurrence).
VCS_REF="${LINETH_VCS_REF:-${GITHUB_SHA:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}}"
BUILD_DATE="${LINETH_BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}"
METADATA_ARGS=(
  "VERSION=${TAGS[0]}"
  "VCS_REF=${VCS_REF}"
  "BUILD_DATE=${BUILD_DATE}"
)

# --- platforms --------------------------------------------------------------
if [[ -z "$PLATFORMS" ]]; then
  if [[ "$PUSH_IMAGE" == "true" ]]; then
    PLATFORMS="linux/amd64,linux/arm64"
  else
    PLATFORMS="linux/amd64"
  fi
fi
IFS=',' read -ra PLATFORM_LIST <<< "$PLATFORMS"

# --- builder ----------------------------------------------------------------
# CI provisions the builder with docker/setup-buildx-action. Locally we create
# an equivalent docker-container builder on demand: the default `docker` driver
# supports neither multi-platform builds nor registry cache import/export.
if [[ -n "$DOCKER_BUILDER" ]]; then
  if ! docker buildx inspect "$DOCKER_BUILDER" >/dev/null 2>&1; then
    if [[ "$DRY_RUN" == "true" ]]; then
      echo "Would create buildx builder '${DOCKER_BUILDER}' (driver: docker-container)"
    else
      echo "Creating buildx builder '${DOCKER_BUILDER}' (driver: docker-container)"
      docker buildx create --name "$DOCKER_BUILDER" --driver docker-container >/dev/null
    fi
  fi
fi

# --- assemble the buildx command -------------------------------------------
BUILD_CMD=(docker buildx build)
[[ -n "$DOCKER_BUILDER" ]] && BUILD_CMD+=(--builder "$DOCKER_BUILDER")
BUILD_CMD+=(--file "$DOCKERFILE_PATH" --platform "$PLATFORMS")
[[ -n "$PROVENANCE" ]] && BUILD_CMD+=(--provenance "$PROVENANCE")
[[ "$NO_CACHE" == "true" ]] && BUILD_CMD+=(--no-cache)
[[ -n "$PROGRESS" ]] && BUILD_CMD+=(--progress "$PROGRESS")

for item in ${METADATA_ARGS[@]+"${METADATA_ARGS[@]}"}; do
  BUILD_CMD+=(--build-arg "$item")
done
for item in ${BUILD_ARG_ITEMS[@]+"${BUILD_ARG_ITEMS[@]}"}; do
  BUILD_CMD+=(--build-arg "$item")
done
for item in ${BUILD_CONTEXT_ITEMS[@]+"${BUILD_CONTEXT_ITEMS[@]}"}; do
  BUILD_CMD+=(--build-context "$item")
done
for item in ${SECRET_ITEMS[@]+"${SECRET_ITEMS[@]}"}; do
  BUILD_CMD+=(--secret "$item")
done

if [[ "$PUSH_IMAGE" == "true" ]]; then
  # Every tag is published.
  for tag in ${TAGS[@]+"${TAGS[@]}"}; do
    BUILD_CMD+=(--tag "${IMAGE_NAME}:${tag}")
  done
  BUILD_CMD+=(--push)
  if [[ "$REGISTRY_CACHE" == "true" ]]; then
    BUILD_CMD+=(
      --cache-from "type=registry,ref=${IMAGE_NAME}:buildcache-amd64,platform=linux/amd64"
      --cache-from "type=registry,ref=${IMAGE_NAME}:buildcache-arm64,platform=linux/arm64"
      --cache-to "type=registry,ref=${IMAGE_NAME}:buildcache-amd64,mode=max,platform=linux/amd64"
      --cache-to "type=registry,ref=${IMAGE_NAME}:buildcache-arm64,mode=max,platform=linux/arm64"
    )
  fi
else
  # Local build: only the primary tag, and only imported into the docker image
  # store when a single platform is requested (`--load` cannot handle a
  # multi-platform manifest).
  BUILD_CMD+=(--tag "$PRIMARY_IMAGE")
  if [[ ${#PLATFORM_LIST[@]} -eq 1 ]]; then
    BUILD_CMD+=(--load)
  else
    warn "building ${#PLATFORM_LIST[@]} platforms without --push: the result stays in the build cache and is not loaded into 'docker images'."
  fi
  if [[ "$REGISTRY_CACHE" == "true" ]]; then
    BUILD_CMD+=(--cache-from "type=registry,ref=${IMAGE_NAME}:buildcache-amd64")
  fi
fi

BUILD_CMD+=("$LINETH_BUILD_CONTEXT_DIR")

if [[ -n "$SAVE_TO" && "$PUSH_IMAGE" == "true" ]]; then
  # A pushed image is never loaded into the local image store, so there is
  # nothing for `docker save` to read. Skip it rather than fail the build.
  warn "--save-to is ignored for pushed images: nothing is loaded locally to save. Skipping."
  SAVE_TO=""
fi

print_cmd() {
  local part out=""
  for part in "$@"; do
    out+=" $(printf '%q' "$part")"
  done
  echo "+${out}"
}

echo "Image:     ${PRIMARY_IMAGE}"
[[ -z "$DOCKER_SERVICE" ]] || echo "Service:   ${DOCKER_SERVICE}"
echo "Tags:      ${TAGS[*]}"
echo "Platforms: ${PLATFORMS}"
echo "Mode:      $([[ "$PUSH_IMAGE" == "true" ]] && echo push || echo local)"
print_cmd "${BUILD_CMD[@]}"

if [[ "$DRY_RUN" == "true" ]]; then
  if [[ -n "$SAVE_TO" ]]; then
    print_cmd docker save "$PRIMARY_IMAGE" "|" gzip ">" "$SAVE_TO"
  fi
  exit 0
fi

"${BUILD_CMD[@]}"

# Every image must ship the license files in /licenses and declare its license.
# Checked on locally loaded images only: a pushed image is not in the local store.
if [[ "$LICENSE_CHECK" == "true" && "$PUSH_IMAGE" != "true" && ${#PLATFORM_LIST[@]} -eq 1 ]]; then
  label="$(docker image inspect --format '{{ index .Config.Labels "org.opencontainers.image.licenses" }}' "$PRIMARY_IMAGE")"
  [[ -n "$label" ]] || die "${PRIMARY_IMAGE}: missing org.opencontainers.image.licenses label"
  container="$(docker create "$PRIMARY_IMAGE" true)"
  for license in LICENSE-APACHE LICENSE-MIT; do
    if ! docker cp "${container}:/licenses/${license}" - >/dev/null 2>&1; then
      docker rm "$container" >/dev/null
      die "${PRIMARY_IMAGE}: missing /licenses/${license}"
    fi
  done
  docker rm "$container" >/dev/null
  echo "Licenses:  ${label} (/licenses)"
fi

if [[ -n "$SAVE_TO" ]]; then
  echo "Saving ${PRIMARY_IMAGE} to ${SAVE_TO}"
  docker save "$PRIMARY_IMAGE" | gzip > "$SAVE_TO"
fi
