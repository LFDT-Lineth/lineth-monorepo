#!/usr/bin/env bats

# Tests for ../classify-changes.sh.
#
# The script decides, per component, whether a change runs the tests, builds the image, or both.
# The failure that matters is production code classified as a test (a skipped build), so most of
# these pin which paths count as tests / docs / image recipe and that everything else is production.

bats_require_minimum_version 1.5.0

setup() {
  SCRIPT="$(cd "${BATS_TEST_DIRNAME}/.." && pwd)/classify-changes.sh"
}

# classify <component> <file>...: run the script for one component whose changed files are given.
classify() {
  local component="$1"
  shift
  local var
  var="FILES_$(tr 'a-z-' 'A-Z_' <<< "$component")"
  local json
  json="$(printf '%s\n' "$@" | jq -R . | jq -sc .)"
  env "$var=$json" bash "$SCRIPT" "$component" 2>/dev/null
}

# want <component> <test> <build>: the output of the last `run` has exactly these two flags.
want() {
  [ "$output" = "$(printf '%s-test=%s\n%s-build=%s' "$1" "$2" "$1" "$3")" ]
}

# every_file_is <component> <test> <build> <file>...: each file, alone, yields these flags.
every_file_is() {
  local component="$1" expected_test="$2" expected_build="$3"
  shift 3
  local file
  for file in "$@"; do
    run classify "$component" "$file"
    want "$component" "$expected_test" "$expected_build" || {
      echo "wrong classification for '$file': $output" >&2
      return 1
    }
  done
}

@test "production code runs the tests and builds the image" {
  every_file_is coordinator true true \
    coordinator/app/src/main/kotlin/net/consensys/linea/Foo.kt \
    jvm-libs/generic/json-rpc/src/main/kotlin/Rpc.kt \
    postman/src/services/processors/processor.ts \
    prover/protocol/wizard/compiler.go \
    gradle/libs.versions.toml
}

@test "files that match no rule are production, never tests (fail-safe default)" {
  every_file_is coordinator true true \
    coordinator/app/build.gradle \
    postman/tsconfig.json \
    prover/Makefile \
    prover/config/config.toml \
    rollup_spec/src/rollup_spec/prover_io/foo.py \
    .nvmrc
}

@test "JVM test source sets run the tests only" {
  every_file_is coordinator true false \
    coordinator/app/src/test/kotlin/FooTest.kt \
    coordinator/ethereum/src/testFixtures/kotlin/Fixtures.kt \
    coordinator/ethereum/src/integrationTest/kotlin/BarIT.kt \
    maru/app/src/acceptanceTest/kotlin/AcceptanceTest.kt \
    jvm-libs/generic/json-rpc/src/test/kotlin/RpcTest.kt
}

@test "a directory that merely contains 'test' is not a test source set" {
  every_file_is coordinator true true \
    coordinator/app/src/main/kotlin/testing/Helper.kt \
    coordinator/app/src/mainTest/kotlin/Foo.kt \
    coordinator/latest/Foo.kt
}

@test "TypeScript tests run the tests only" {
  every_file_is postman true false \
    postman/src/services/processors/__tests__/processor.test.ts \
    postman/src/utils/clock.test.ts \
    ts-libs/sdk/src/client.spec.tsx \
    postman/jest.config.ts \
    postman/jest.integration.config.js
}

@test "Go tests and testdata run the tests only" {
  every_file_is prover true false \
    prover/protocol/wizard/compiler_test.go \
    prover/zkevm/testdata/trace.json \
    testdata/blob.json
}

@test "a Go source file whose name only ends in 'test' is production" {
  every_file_is prover true true \
    prover/utils/contest.go \
    prover/utils/latest.go
}

@test "Dockerfile and image-recipe files build the image only" {
  every_file_is coordinator false true \
    coordinator/Dockerfile \
    maru/app/Dockerfile \
    prover/.dockerignore \
    .dockerignore \
    scripts/docker/build-image.sh \
    scripts/docker/images.mk \
    .github/docker-services.json \
    .github/workflows/reusable-docker-service-build.yml \
    .github/workflows/build-and-publish.yml \
    .github/actions/docker-build-publish/action.yml
}

@test "tests of the image-build scripts trigger nothing, though the scripts themselves build" {
  every_file_is coordinator false false \
    scripts/docker/tests/build-image.bats \
    scripts/docker/tests/fixtures/services.json
  every_file_is coordinator false true scripts/docker/build-image.sh
}

@test "docs trigger nothing" {
  every_file_is coordinator false false \
    coordinator/README.md \
    coordinator/docs/design.md \
    docs/ci.md \
    scripts/docker/README.md \
    CHANGELOG.md \
    docs/getting-started/guide.mdx
}

@test "a component's own workflows run the tests only" {
  every_file_is maru true false \
    .github/workflows/maru-testing.yml \
    .github/workflows/maru-chaos-testing.yml \
    .github/workflows/maru-release.yml \
    .github/workflows/maru-config-docs.yml
}

@test "main.yml and the path filters stay production" {
  every_file_is coordinator true true \
    .github/workflows/main.yml \
    .github/path-filters/build-components.yml
}

@test "a test change plus a Dockerfile change runs both" {
  run classify coordinator coordinator/app/src/test/kotlin/FooTest.kt coordinator/Dockerfile
  want coordinator true true
}

@test "docs next to a test change do not turn the build on" {
  run classify coordinator coordinator/app/src/test/kotlin/FooTest.kt coordinator/README.md
  want coordinator true false
}

@test "docs next to a Dockerfile change do not turn the tests on" {
  run classify coordinator coordinator/Dockerfile coordinator/README.md
  want coordinator false true
}

@test "one production file among many tests turns the build on" {
  run classify coordinator \
    coordinator/app/src/test/kotlin/ATest.kt \
    coordinator/app/src/test/kotlin/BTest.kt \
    coordinator/app/src/main/kotlin/C.kt \
    coordinator/app/src/test/kotlin/DTest.kt
  want coordinator true true
}

@test "no changed files runs nothing" {
  FILES_COORDINATOR='[]' run --separate-stderr bash "$SCRIPT" coordinator
  [ "$status" -eq 0 ]
  want coordinator false false
}

@test "components are classified independently from their own lists" {
  FILES_COORDINATOR='["coordinator/app/src/test/kotlin/FooTest.kt"]' \
  FILES_MARU='["maru/app/Dockerfile"]' \
  FILES_POSTMAN='["postman/src/a.ts"]' \
  run --separate-stderr bash "$SCRIPT" coordinator maru postman
  [ "$status" -eq 0 ]
  [ "$output" = "$(printf '%s\n' \
    coordinator-test=true coordinator-build=false \
    maru-test=false maru-build=true \
    postman-test=true postman-build=true)" ]
}

@test "a dashed component name reads its upper-cased, underscored env var" {
  FILES_TRANSACTION_EXCLUSION_API='["transaction-exclusion-api/app/src/main/kotlin/A.kt"]' \
  run --separate-stderr bash "$SCRIPT" transaction-exclusion-api
  [ "$status" -eq 0 ]
  want transaction-exclusion-api true true
}

@test "the docker-infra pseudo-component only ever builds" {
  every_file_is docker-infra false true \
    scripts/docker/images.mk \
    .github/docker-services.json \
    .dockerignore
  every_file_is docker-infra false false scripts/docker/README.md
}

@test "a missing file list fails instead of reading as 'nothing changed'" {
  run env -u FILES_COORDINATOR bash "$SCRIPT" coordinator
  [ "$status" -ne 0 ]
  [[ "$output" == *"FILES_COORDINATOR is empty or unset"* ]]
}

@test "an empty file list fails (a mistyped filter key looks like this)" {
  FILES_COORDINATOR='' run bash "$SCRIPT" coordinator
  [ "$status" -ne 0 ]
}

@test "malformed input fails instead of reading as 'nothing changed'" {
  FILES_COORDINATOR='not json' run bash "$SCRIPT" coordinator
  [ "$status" -ne 0 ]
  FILES_COORDINATOR='{"a":1}' run bash "$SCRIPT" coordinator
  [ "$status" -ne 0 ]
  FILES_COORDINATOR='[1,2]' run bash "$SCRIPT" coordinator
  [ "$status" -ne 0 ]
}

@test "calling it without a component is a usage error" {
  run bash "$SCRIPT"
  [ "$status" -eq 2 ]
}

@test "a crafted file name cannot start a workflow command in the log" {
  # stderr is the step log, where a line starting with '::' is run as a workflow command.
  FILES_COORDINATOR='["::stop-commands::x","::error::boom"]' \
  run bash -c "bash '$SCRIPT' coordinator 2>&1 >/dev/null"
  [ "$status" -eq 0 ]
  [ -n "$output" ]
  ! grep -q '^::' <<< "$output"
}
