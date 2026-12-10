#!/usr/bin/env bash
# Usage: classify-changes.sh <component>...
#
# Decides, per component, whether a change needs the component's tests, its Docker image (and so
# e2e), or both. It refines the coarse per-component filters of build-components.yml.
#
# Input: for each <component>, the env var FILES_<COMPONENT> (component upper-cased, '-' -> '_',
# e.g. FILES_TRANSACTION_EXCLUSION_API) holds the JSON array of changed files that filter matched,
# i.e. the `<component>_files` output of dorny/paths-filter run with `list-files: json`. One env
# var per component, not one JSON object, because Linux caps a single env var at 128 KiB and a
# mass change (e.g. reformatting prover/) would exceed that.
#
# Output, for $GITHUB_OUTPUT (the reasoning goes to stderr):
#   <component>-test=true|false    run the component's test workflow
#   <component>-build=true|false   build the component's image, which is also what e2e consumes
#
# Each file falls in the first class it matches; a file matching none is production code.
#
#   neutral      docs, tests of the image-build scripts -> neither (those have their own workflow)
#   build-only   Dockerfile, image recipe and scripts   -> build
#   test-only    test sources, CI wiring                -> test
#   production   everything else                        -> test and build
#
# The default is production on purpose: a test file wrongly treated as production costs a few CI
# minutes, whereas production code wrongly treated as a test would skip a build. For the same
# reason a missing or malformed input fails the step instead of reading as "nothing changed".

set -euo pipefail

is_neutral() {
  [[ "$1" =~ \.(md|mdx)$ || "$1" =~ ^docs/ ]] ||
    # Under scripts/docker/, which is image recipe (build-only, below), but they test the script and
    # run in docker-scripts-tests.yml: editing one changes no image and no component's tests.
    [[ "$1" =~ ^scripts/docker/tests/ ]]
}

is_build_only() {
  [[ "$1" =~ (^|/)Dockerfile$ ]] ||
    [[ "$1" =~ (^|/)\.dockerignore$ ]] ||
    [[ "$1" =~ ^scripts/docker/ ]] ||
    [[ "$1" =~ ^\.github/docker-services\.json$ ]] ||
    [[ "$1" =~ ^\.github/workflows/(reusable-docker-service-build|build-and-publish)\.yml$ ]] ||
    [[ "$1" =~ ^\.github/actions/docker-build-publish/ ]]
}

is_test_only() {
  # JVM source sets
  [[ "$1" =~ (^|/)src/(test|testFixtures|integrationTest|acceptanceTest)/ ]] ||
    # TypeScript
    [[ "$1" =~ (^|/)__tests__/ ]] ||
    [[ "$1" =~ \.(test|spec)\.[cm]?[jt]sx?$ ]] ||
    [[ "$1" =~ (^|/)jest[^/]*\.config\.[cm]?[jt]s$ ]] ||
    # Go
    [[ "$1" =~ _test\.go$ ]] ||
    # Test data, any language
    [[ "$1" =~ (^|/)testdata/ ]] ||
    # A component's own workflows (testing, release, config docs) never change its image. The
    # image-build workflows are build-only (above); main.yml and the path filters stay
    # production, so wiring changes still rebuild images whenever the e2e gate is open.
    [[ "$1" =~ ^\.github/workflows/ && ! "$1" =~ ^\.github/workflows/main\.yml$ ]]
}

if [ "$#" -eq 0 ]; then
  echo "usage: $0 <component>..." >&2
  exit 2
fi

for component in "$@"; do
  var="FILES_$(tr 'a-z-' 'A-Z_' <<< "$component")"
  if [ -z "${!var:-}" ]; then
    echo "::error::${var} is empty or unset: no changed-file list for '${component}' (check the filter key and the env in main.yml)." >&2
    exit 1
  fi
  # Not `< <(jq ...)` below: a failing process substitution would not fail the script. Anything
  # but an array of strings is an error (jq's `.[]` alone would also iterate an object's values).
  files="$(jq -r 'if type == "array" and all(.[]; type == "string") then .[] else error("expected a JSON array of file names") end' <<< "${!var}")"

  run_test=false run_build=false test_file="" build_file=""
  while read -r file; do
    [ -n "$file" ] || continue
    if is_neutral "$file"; then
      continue
    elif is_build_only "$file"; then
      run_build=true build_file="${build_file:-$file}"
    elif is_test_only "$file"; then
      run_test=true test_file="${test_file:-$file}"
    else
      run_test=true run_build=true test_file="${test_file:-$file}" build_file="${build_file:-$file}"
    fi
  done <<< "$files"

  # Starts with the component name, never a file name, so a crafted path cannot become a
  # `::workflow-command`.
  echo "${component}: test=${run_test} (${test_file:-no file}), build=${run_build} (${build_file:-no file})" >&2
  echo "${component}-test=${run_test}"
  echo "${component}-build=${run_build}"
done
