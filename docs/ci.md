# CI Workflow

**Source:** `.github/workflows/main.yml`
**Triggers:** Every pull request (any branch) and every push to `main`.

> **E2E tests require manual approval on PRs.**
> Docker build and E2E will not run automatically on a pull request. A maintainer must approve the `docker-build-and-e2e` GitHub Environment deployment before those stages proceed. If your PR is waiting on E2E results, ask a maintainer to approve it.

---

## Pipeline at a Glance

```
┌──────────────────────────────────┐
│  plan                            │  one job: dispatch auth, PR title lint,
│                                  │  path filters, image tags, e2e + CodeQL
│                                  │  change detection
└──────────────┬───────────────────┘
               │
┌──────────────────────────────────┐
│  code-analysis (CodeQL)          │  languages chosen by plan
└──────────────────────────────────┘

┌──────────────────────────────────┐
│  testing                         │  unit/integration per component
│  (skipped if docs-only change)   │
└──────────────────────────────────┘

┌──────────────────────────────────┐
│  manual-docker-build-and-e2e-    │  manual approval gate (PRs only)
│  tests                           │
└──────────────┬───────────────────┘
               ▼
┌──────────────────────────────────┐
│  docker-build                    │  build images, no push yet
└──────────────┬───────────────────┘
               ▼
┌──────────────────────────────────┐
│  run-e2e-tests                   │  full local stack E2E
└──────────────┬───────────────────┘
               │
       ┌───────┴────────────────────────────────┐
       ▼                                        ▼
┌────────────────────┐              ┌───────────────────────────────┐
│ publish-linea-besu │ (PR only,    │ publish-images-on-main        │
│ after e2e success  │  same-repo)  │ (main only, push_image: true) │
└────────────────────┘              └───────────────────────────────┘

┌──────────────────────────────────┐
│  cleanup-deployments             │  remove GitHub deployment record
└──────────────────────────────────┘

┌──────────────────────────────────┐
│  notify (Slack)                  │  main-branch failures only
└──────────────────────────────────┘
```

---

## Stage-by-Stage Breakdown

### 1. `plan`

**What it does:** One job on a small runner that works out everything the rest of the pipeline needs, so later jobs don't each wait for a runner of their own. Every other job depends on it. Steps, in order:

1. **Dispatch authorisation** (`workflow_dispatch` only) - fails unless the triggering actor has `write`, `maintain` or `admin` permission. Runs before checkout.
2. **PR title lint** (PRs only) - the title must follow Conventional Commits with a scope, because in a squash merge it becomes the commit message on `main`. A failure here stops the whole pipeline.
3. **Path filters** - `dorny/paths-filter` produces the following. The per-component filters live in `.github/path-filters/build-components.yml`; a new component also needs a matching output on `plan` in `main.yml`.
   - **Per-component flags** (`prover-ray`, `sdk`, `smart-contracts`, `tracer`, `linea-sequencer-plugin`, `linea-besu`, `linea-besu-package`, `tracer-constraints`, `rollup-spec`, `staterecovery`) - `true` when any file belonging to that component changed. `sdk` mirrors the standalone `sdk-testing` triggers and is used to avoid duplicate sdk-viem tests in Postman CI.
   - **Test and image-build flags** for the components `docker-build` builds (`coordinator`, `maru`, `transaction-exclusion-api`, `postman`, `prover`, `native-yield-automation-service`, `lido-governance-monitor`): `<component>-test` (run its tests) and `<component>-build` (build its image). The coarse filter matches everything relevant to the component, then `classify-changes.sh` sorts those files into test-only, image-only and production changes; see [Tests and image builds are triggered separately](#tests-and-image-builds-are-triggered-separately).
   - **`has-changes-requiring-build`** - `false` when every changed file is on the exclusion list (`*.md`, `*.mdx`, `docs/**`, `contracts/token-generation-event/**`, `codeql.yml`), meaning the PR contains nothing that requires compilation or testing. `true` as soon as any changed file falls outside that list.
   - **`has-changes-requiring-linea-besu-package-build`** - `true` when the sequencer plugin, tracer, tracer-constraints, linea-besu, or linea-besu-package changed.
4. **besuCommit check** - `besu-commit-changed` is `true` when `besuCommit` in `gradle/libs.versions.toml` changed; it gates `prepare-linea-besu-maven`.
5. **Image tags** (`.github/actions/compute-version-tags`) - `commit_tag` (short SHA of the PR head or pushed commit) and `develop_tag`.
6. **E2E change detection** (`.github/actions/e2e-detect-changes`) - a stricter path filter plus `make e2e-ci-detect-changes`, which ignores test and doc files. Outputs `has-changes-requiring-e2e-testing` (zkEVM stack) and `has-changes-requiring-riscv-e2e-testing`. A change to the image recipe (`docker-infra`: `.github/docker-services.json`, the image-build workflows and action, `scripts/docker/`) also sets `has-changes-requiring-e2e-testing`, so `docker-build` and e2e run for it.
7. **CodeQL languages** (`.github/actions/codeql-languages`) - which languages `code-analysis` should scan.

Draft PRs skip `plan`, and therefore the whole pipeline.

**New contributor tip:** If your PR only touches markdown or docs, testing, docker-build and E2E are skipped. This is intentional.

---

### 2. `code-analysis` (codeql.yml)

Runs CodeQL static analysis for the languages whose files changed, as computed by `plan`: Go, JavaScript/TypeScript, Python and GitHub Actions, plus Java/Kotlin on pushes to `main` only. The weekly scheduled run and manual runs of `codeql.yml` analyze every language and detect changes themselves.

---

### 3. `testing` (testing.yml)

**Condition:** `has-changes-requiring-build == 'true'`.

Fans out to a set of per-component test workflows in parallel. Each receives a boolean flag from `plan` (the `<component>-test` flag for components with a Docker image) and skips itself if its tests do not need to run:

| Job | Workflow |
|-----|----------|
| coordinator | `coordinator-testing.yml` |
| prover | `prover-testing.yml` |
| postman | `postman-testing.yml` |
| smart-contracts | `run-smc-tests.yml` |
| transaction-exclusion-api | `transaction-exclusion-api-testing.yml` |
| linea-sequencer | `lineth-sequencer-plugin-testing.yml` |
| tracer-constraints | `tracer-constraints-check-compilation.yml` |
| native-yield-automation-service | `native-yield-automation-service-testing.yml` |
| lido-governance-monitor | `lido-governance-monitor-testing.yml` |
| maru | `maru-testing.yml` |
| staterecovery | disabled (pending fixes) |

Each JVM test job (`coordinator`, `linea-sequencer`, `maru`, `staterecovery`, `transaction-exclusion-api`) ends with [`upload-jvm-coverage`](../.github/actions/upload-jvm-coverage/action.yml). It builds the job's Jacoco XML report with `./gradlew jacocoBuiltClassesReport`, which maps the job's execution data onto the classes the job built and compiles nothing, then uploads it to Codecov under the job's flag, and as the artifact `jacoco-report-<flag>` for fork PRs. In `codecov.yml` each of these flags covers the component's directory and `jvm-libs/`, so a flag's numbers mix both; the Codecov components of the same names, plus `jvm-libs`, report each directory on its own from the merged coverage of all uploads. JaCoCo instruments the tests only with `-PjacocoCoverage=true` (off by default), so these jobs set `ORG_GRADLE_PROJECT_jacocoCoverage: 'true'`.

When the postman job runs, `postman-testing.yml` uploads Jest LCOV for `ts-libs/linea-native-libs/` and `postman/` (artifact `ts-coverage-*` for forks). It also runs and uploads sdk-viem coverage unless standalone `sdk-testing` is covering the same change; direct Postman release calls retain the sdk-viem test gate. Staging uses a non-hidden `ci-ts-coverage/` directory because `upload-artifact@v4` excludes hidden paths by default.

The native-yield job uploads LCOV for `ts-libs/linea-shared-utils/` and `native-yield-automation-service`. The Lido job uploads its own LCOV and runs/uploads shared-utils coverage only when native-yield is not already doing so; Lido still builds shared-utils locally as a compile dependency. The standalone `sdk-testing` workflow uploads `sdk-core`, `sdk-viem`, and `sdk-ethers` LCOV and an `sdk-ts-coverage-*` artifact. Tracer unit tests (`reusable-tracer-unit-tests.yml`, via `tracer-gradle-tests.yml` / release workflow) upload Jacoco XML under the `tracer` flag (separate from the JVM test job flags). [`.github/workflows/codecov-external-pr.yml`](../.github/workflows/codecov-external-pr.yml) listens for `main` and `sdk-testing` completion to re-upload fork PR coverage, skipping conditionally absent duplicate reports.

---

### 4. `manual-docker-build-and-e2e-tests` (gate step)

**On PRs only:** This job targets the `docker-build-and-e2e` GitHub Environment, which has a required reviewer configured. A maintainer must manually approve this step before Docker images are built and E2E tests run. This prevents untrusted or expensive workflows from running automatically on every PR commit.

**On `main`:** No environment is set, so this step is a no-op pass-through.

---

### 5. `docker-build` (build-and-publish.yml)

**Condition:** `has-changes-requiring-e2e-testing == 'true'` (gate step must have passed).

Builds the Docker image of each component whose `<component>-build` flag is set (production code or Dockerfile / image-recipe changes, not test-only changes). Also builds the `linea-besu-package` if `has-changes-requiring-linea-besu-package-build` is true. At this stage, images are **not pushed** to the registry (`push_image` defaults to `false`).

---

### 6. `run-e2e-tests` (reuse-run-e2e-tests.yml)

Starts the full local Lineth stack (L1 + L2 + coordinator + prover + postman + ...) using the images from step 5 and runs the protocol E2E test suite. Dumps logs on completion.

When `has-changes-requiring-e2e-testing == 'false'`, this job still runs but passes immediately - this keeps required status checks green on every PR.

---

### 7. Publish (branch-dependent)

| Condition | Job | What happens |
|-----------|-----|--------------|
| PR + same-repo + E2E passed | `publish-linea-besu-after-run-tests-success` | Publishes linea-besu artifacts |
| Push to `main` + testing passed + E2E passed | `publish-images-after-run-tests-success-on-main` | Re-runs `build-and-publish.yml` with `push_image: true`, tagging all images with `commit_tag` and `develop_tag` in the registry |

Images are **never pushed** from fork PRs or from PRs where tests did not pass.

---

### 8. `cleanup-deployments`

Removes the `docker-build-and-e2e` deployment record from GitHub's Deployments UI after the run completes (success or failure). Runs for all non-fork PRs.

---

### 9. `notify`

Sends a Slack alert to the engineering alerts channel if any job in the pipeline failed, but only on `main`. PRs do not generate Slack alerts.

---

## Key Patterns to Understand

### Path filtering drives everything

The path filters in `plan` are the most important step in the pipeline. It determines what runs, what is skipped, and which images get built. Because each component's filter also watches the workflow files that test it (`.github/workflows/coordinator-*.yml`, etc.), changing a workflow file itself re-triggers the relevant test jobs. Filters that watch `main.yml` also watch `.github/path-filters/build-components.yml`, so editing a filter re-runs the tests it affects.

Every `dorny/paths-filter` filter used by this pipeline lives in `.github/path-filters/`:

| File | Used by | Decides |
|---|---|---|
| `build-components.yml` | `plan` | which component tests and images run |
| `build-required.yml` | `plan` | whether anything beyond docs changed (`has-changes-requiring-build`) |
| `e2e.yml` | `.github/actions/e2e-detect-changes` | whether the zkEVM and RISC-V e2e stacks run |
| `codeql-languages.yml` | `.github/actions/codeql-languages` | which languages CodeQL scans |
| `changelog.yml` | `component-changelog-update.yml` | which component changelogs are regenerated on `main` |

Filters in a workflow's `on: paths:` trigger can't be moved there, because GitHub evaluates them before any job starts.

### Tests and image builds are triggered separately

Running a component's tests and building its Docker image (which e2e then uses) are different jobs, so a change should not always trigger both. For the components `docker-build` builds, `plan` runs [`.github/path-filters/classify-changes.sh`](../.github/path-filters/classify-changes.sh) on the files each coarse filter in `build-components.yml` matched. Each file falls in the first class it matches:

| Class | Files | Runs |
|---|---|---|
| docs | `*.md`, `*.mdx`, `docs/**`, and `scripts/docker/tests/**` (tests of the image-build script, which have their own workflow) | nothing |
| image recipe | `Dockerfile`, `.dockerignore`, `scripts/docker/**`, `.github/docker-services.json`, `build-and-publish.yml`, `reusable-docker-service-build.yml`, `.github/actions/docker-build-publish/**` | image build (and opens the e2e gate) |
| tests | `src/test`, `src/testFixtures`, `src/integrationTest`, `src/acceptanceTest`, `__tests__`, `*.test.ts`, `*.spec.ts`, `jest*.config.*`, `*_test.go`, `testdata/`, and a component's own workflows (every workflow but `main.yml`) | its tests |
| production | everything else, including `main.yml` and the path filters | tests and image build |

The default is production: a test file wrongly treated as production costs a few CI minutes, but production code wrongly treated as a test would skip a build. `<component>-build` only takes effect when `has-changes-requiring-e2e-testing` is true, because `docker-build` sits behind that gate.

To add a component, list its paths in `build-components.yml` (with `- *docker_infra` if it has an image), then add its `FILES_<COMPONENT>` env var, its name in the arguments, and its `-test` / `-build` outputs to the `classify` step and `plan` outputs in `main.yml`. The rules are unit-tested by [`classify-changes.bats`](../.github/path-filters/tests/classify-changes.bats), which `change-detection-tests.yml` runs whenever the script, its tests or the filters change.

### Docs-only changes are nearly free

A PR that only touches `*.md`, `docs/**`, or `contracts/token-generation-event/**` sets `has-changes-requiring-build=false`. This skips testing, docker-build, and E2E. Only CodeQL runs.

### Images are reused across runs

The `check-and-tag-images` step checks the registry before building. If a commit's image already exists (e.g., from a previous run), the build is skipped and the existing image is used for E2E. This makes re-runs cheap.

### E2E is gated twice

1. **Path gate** - only coordinator or jvm-libs production source changes trigger E2E.
2. **Manual approval gate** - on PRs, a maintainer must approve before docker-build and E2E proceed.

### Images are never pushed on PRs

Docker images are built during PR CI so they can be used for E2E, but they are only pushed to the registry when a merge to `main` passes both testing and E2E.

### Concurrency policy

- On PRs: runs are cancelled in-progress when a new commit is pushed (saves runner cost).
- On `main`: runs are never cancelled; all runs complete in order.

### When a job fails

Use **Re-run failed jobs**, not **Re-run all jobs**. GitHub re-runs the failed jobs and the jobs that depend on them, and keeps every result that already passed. Re-running all jobs repeats `plan`, CodeQL and every passing test on fresh runners.

The Jacoco coverage report only runs when every JVM test job that ran passed, so it is skipped after a test failure and runs again when the failed tests are re-run.

These failures are not caused by your change. Re-run the failed jobs:

| Log shows | Cause |
|---|---|
| `The runner has received a shutdown signal` | The self-hosted runner was stopped mid-job. |
| `Execution failed for task ':spotlessInternalRegisterDependencies'` / `Cannot fingerprint input property 'steps'` | An intermittent Spotless plugin error during Gradle setup. |

If a test fails, passes on re-run, and you didn't change it, report it as flaky.

---

## Reusable Workflow Naming Conventions

| Prefix | Pattern | Purpose |
|--------|---------|---------|
| `reuse-` | `reuse-*.yml` | Called only from `main.yml` or other orchestrators; not triggered directly |
| `<component>-testing` | e.g. `coordinator-testing.yml` | Component-specific test suite, called by `testing.yml` |
| `<component>-*.yml` | various | Other per-component workflows (releases, etc.) |
| `build-and-publish.yml` | - | Docker build and optional push, parameterized by changed flags |
