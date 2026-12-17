#!/usr/bin/env bats

# Tests for ../build-image.sh: the build context option, and that the Docker CLI's own
# DOCKER_CONTEXT variable passes through untouched.
#
# DOCKER_CONTEXT is the Docker CLI's (and buildx's) context-name variable. The script used to reuse
# that name for its build-context directory. A caller's `export DOCKER_CONTEXT=colima` was then read
# as a path, and the path was written back into the variable, which stays exported, so `docker
# buildx` received e.g. DOCKER_CONTEXT=maru/app and failed with `no builder "maru/app" found`.
#
# A stub `docker` stands in for the real one: it only reports what the script hands it.

bats_require_minimum_version 1.5.0

setup() {
  SCRIPT="$(cd "${BATS_TEST_DIRNAME}/.." && pwd)/build-image.sh"
  WORK="${BATS_TEST_TMPDIR}"
  mkdir -p "${WORK}/bin" "${WORK}/ctx" "${WORK}/other"
  printf 'FROM scratch\n' > "${WORK}/Dockerfile"
  cat > "${WORK}/services.json" <<'EOF'
{ "svc": { "image_name": "example/svc", "dockerfile_path": "Dockerfile", "docker_context": "ctx" } }
EOF
  cat > "${WORK}/bin/docker" <<'EOF'
#!/usr/bin/env bash
if [[ "${1:-}" == "buildx" && "${2:-}" == "build" ]]; then
  echo "STUB context-arg=${!#}"
  echo "STUB DOCKER_CONTEXT=${DOCKER_CONTEXT-<unset>}"
fi
EOF
  chmod +x "${WORK}/bin/docker"

  cd "${WORK}"
  export PATH="${WORK}/bin:${PATH}"
  export DOCKER_SERVICES_FILE="${WORK}/services.json"
  export LINETH_VCS_REF=test LINETH_BUILD_DATE=2026-01-01T00:00:00Z
  # Each test sets what it needs; nothing leaks in from the developer's shell.
  unset DOCKER_CONTEXT LINETH_BUILD_CONTEXT_DIR
}

# build <script args...>: run the script against the stub docker, which must succeed.
build() {
  run bash "${SCRIPT}" --tags t --no-license-check "$@"
  [ "${status}" -eq 0 ] || {
    echo "build failed (status ${status}): ${output}" >&2
    return 1
  }
}

# The context directory the script gave `docker buildx build`, and the DOCKER_CONTEXT it ran with.
context_arg() { grep -F 'STUB context-arg=' <<< "${output}" | head -n1 | sed 's/^STUB context-arg=//'; }
child_docker_context() { grep -F 'STUB DOCKER_CONTEXT=' <<< "${output}" | head -n1 | sed 's/^STUB DOCKER_CONTEXT=//'; }

@test "a caller's DOCKER_CONTEXT reaches docker untouched in --service mode" {
  DOCKER_CONTEXT=colima build --service svc
  [ "$(child_docker_context)" = "colima" ]
  [ "$(context_arg)" = "ctx" ]
}

@test "a caller's DOCKER_CONTEXT reaches docker untouched in generic mode" {
  DOCKER_CONTEXT=colima build --image-name example/x --dockerfile Dockerfile --context other
  [ "$(child_docker_context)" = "colima" ]
  [ "$(context_arg)" = "other" ]
}

@test "an empty DOCKER_CONTEXT stays empty (the composite action always defines the variable)" {
  DOCKER_CONTEXT= build --service svc
  [ "$(child_docker_context)" = "" ]
  grep -qxF 'STUB DOCKER_CONTEXT=' <<< "${output}"
}

@test "the script does not introduce DOCKER_CONTEXT when the caller has none" {
  build --service svc
  [ "$(child_docker_context)" = "<unset>" ]
  build --image-name example/x --dockerfile Dockerfile --context other
  [ "$(child_docker_context)" = "<unset>" ]
}

@test "DOCKER_CONTEXT is never taken as the build context" {
  # 'other' exists as a directory: it would be a valid build context if it were read.
  DOCKER_CONTEXT=other build --image-name example/x --dockerfile Dockerfile
  [ "$(context_arg)" = "." ]
}

@test "the build context defaults to '.' in generic mode" {
  build --image-name example/x --dockerfile Dockerfile
  [ "$(context_arg)" = "." ]
}

@test "LINETH_BUILD_CONTEXT_DIR sets the build context in generic mode" {
  LINETH_BUILD_CONTEXT_DIR=other build --image-name example/x --dockerfile Dockerfile
  [ "$(context_arg)" = "other" ]
}

@test "--context beats LINETH_BUILD_CONTEXT_DIR" {
  LINETH_BUILD_CONTEXT_DIR=other build --image-name example/x --dockerfile Dockerfile --context ctx
  [ "$(context_arg)" = "ctx" ]
}

@test "--service takes the context from the registry entry and ignores LINETH_BUILD_CONTEXT_DIR" {
  LINETH_BUILD_CONTEXT_DIR=other build --service svc
  [ "$(context_arg)" = "ctx" ]
}

@test "--context overrides the registry entry in --service mode" {
  build --service svc --context other
  [ "$(context_arg)" = "other" ]
}

@test "a missing build context directory fails before docker runs" {
  run bash "${SCRIPT}" --tags t --no-license-check --image-name example/x --dockerfile Dockerfile --context nope
  [ "${status}" -ne 0 ]
  [[ "${output}" == *"build context not found: nope"* ]]
  [[ "${output}" != *"STUB"* ]]
}
