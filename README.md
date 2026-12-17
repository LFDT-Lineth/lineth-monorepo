# Lineth

<a href="https://x.com/LineaBuild">
  <img src="https://img.shields.io/twitter/follow/LineaBuild?style=for-the-badge" alt="X (formerly Twitter) Follow" height="20">
</a>
<a href="https://github.com/LFDT-Lineth/lineth-monorepo/blob/main/LICENSE-APACHE">
  <img src="https://img.shields.io/badge/License-Apache%202.0-blue.svg" alt="Apache 2.0 License" height="20">
</a>
<a href="https://github.com/LFDT-Lineth/lineth-monorepo/blob/main/LICENSE-MIT">
  <img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="MIT License" height="20">
</a>
<a href="https://codecov.io/gh/LFDT-Lineth/lineth-monorepo">
  <img src="https://codecov.io/gh/LFDT-Lineth/lineth-monorepo/graph/badge.svg?token=2TM55P0CGJ" alt="Codecov" height="20">
</a>

This is the principal Lineth repository. It mainly includes the smart contracts covering Lineth's core functions, the prover in charge of generating ZK proofs, the coordinator responsible for multiple orchestrations, and the Postman to execute bridge messages.

It serves developers by making the Lineth stack open source under the [Apache 2.0](LICENSE-APACHE) and the [MIT](LICENSE-MIT) licenses.

## What is Lineth?

Lineth is a enterprise-ready layer 2 network scaling Ethereum. It's secured with a zero-knowledge rollup, built on lattice-based cryptography, and powered by [Consensys](https://consensys.io) and [the Linea Consortium](https://consortium.linea.build/). It's the technology powering the [Linea Mainnet](https://linea.build).

Lineth is compatible with the execution clients [Besu](https://github.com/besu-eth/besu/) or [Geth](https://github.com/ethereum/go-ethereum). To run a full node, an execution client is paired with the consensus client [Maru](./maru/).

## Get started

If you already have an understanding of the tech stack, use our [Get Started](docs/get-started.md) guide.

For developers looking to build services locally (such as, the coordinator), see our detailed [Local Development Guide](docs/local-development-guide.md).

## Lineth community calls

Find the details to join the monthly Lineth community call in the [Lineth calendar](https://zoom-lfx.platform.linuxfoundation.org/meetings/lineth?view=week).

## Agent Documentation

For AI coding agents and developer tools:

- Canonical instructions: [AGENTS.md](AGENTS.md)
- Claude Code entry point: [CLAUDE.md](CLAUDE.md)
- GitHub Copilot entry point: [.github/copilot-instructions.md](.github/copilot-instructions.md)
- Cursor documentation index: [.cursor/rules/documentation.mdc](.cursor/rules/documentation.mdc)
- Cursor review/rule set: [.cursor/BUGBOT.md](.cursor/BUGBOT.md)

## Release workflows

Releases are driven by GitHub Actions workflows under `.github/workflows`. There are two flavors: **per-component releases** and **milestone releases**.

### Release tag and version

Release tag of each component is in the format of `releases/[component]/v[semver]` and the semver version is computed from the relevant Git history commit messages [using Conventional Commits format](#commit-message-format) by using [git-cliff](https://github.com/orhun/git-cliff)

### Preview a component's changelog and next version locally

The workflows do **not** keep a per-component `cliff.toml`. A single [`cliff.template.toml`](cliff.template.toml) is rendered at run time by substituting the component's conventional-commit scopes into its `@@SCOPES@@` placeholder, then git-cliff is run with that component's `--include-path` filter. A commit therefore counts only when it is **both** in-scope **and** touches a component path (scope-and-path gating).

Each component's scopes and include-path are declared in exactly one place — [`scripts/components.sh`](.github/actions/run-git-cliff-commands/scripts/components.sh) — and every workflow/action looks them up from there by `component-name`, rather than hardcoding them. To add a component or change its scopes/paths, edit `components.sh` only.

You can reproduce exactly what a workflow computes using the dry-run targets in the [`run-git-cliff-commands`](.github/actions/run-git-cliff-commands/action.yml) action's `Makefile` — these drive the very same scripts CI runs, so the rendering, scope injection, and gating all match. Prerequisites: install git-cliff (`brew install git-cliff` or `cargo install git-cliff`), have GNU `make`, and fetch tags (`git fetch --tags`). Run everything **from the repo root**:

```bash
MK=.github/actions/run-git-cliff-commands/Makefile

# Preview the NEXT bumped version + tag for a component
# (prints tag=/version=/changed=; logs "nothing to bump" if no release is due).
# SCOPES/INCLUDE_PATH default to COMPONENT's entry in scripts/components.sh.
make -f "$MK" version-dry-run COMPONENT=coordinator

# Preview the component's changelog for the next release.
make -f "$MK" changelog-dry-run COMPONENT=coordinator

# Preview the CHANGELOG.md exactly as a release would rewrite it — WITHOUT
# writing the file or touching the remote.
make -f "$MK" prepend-dry-run COMPONENT=coordinator
```

Pass `SCOPES`/`INCLUDE_PATH` explicitly to preview a value *before* committing it to `components.sh` (`INCLUDE_PATH` is one path per line, so for several paths use a multi-line value — bash/zsh `$'a\nb'` or a real newline-quoted string both work):

```bash
make -f "$MK" changelog-dry-run \
  COMPONENT=linea-besu-package \
  SCOPES='linea-besu|tracer|sequencer|deps|misc' \
  INCLUDE_PATH=$'tracer/**\ntracer-constraints/**\nlinea-besu/plugins/linea-sequencer/**\nlinea-besu/besu/**\nlinea-besu/package/**\ngradle/libs.versions.toml'
```

`COMPONENT` is also the release tag-pattern component. The directory holding each component's `CHANGELOG.md` (`FOLDER_NAME`) is resolved from `component_folder()` in `components.sh` like the scopes/include-paths — pass `FOLDER_NAME=<dir>` to `prepend-dry-run` only to override it (e.g. `riscv-guests/<guest_dir>`).

Notes:

- The dry-run targets are read-only: they never modify tracked files or the git remote. `prepend-dry-run` renders on a throwaway copy of `CHANGELOG.md` and prints the result to stdout; the real file is left untouched.
- Run `make -f "$MK" component-info COMPONENT=<name>` to print a component's resolved `scopes`/`include_path` without running git-cliff.
- If a component has no qualifying commits, git-cliff reports "There is nothing to bump" and `changed=false` — meaning no release would be cut. This is the scope-and-path gating in action: a commit counts only when it is **both** in-scope **and** touches a component path.
- The changelog/prepend previews render under the computed next-version header by default (`GENERATE_WITH_NEXT_TAG=true`); pass `GENERATE_WITH_NEXT_TAG=false` to preview under an `[unreleased]` header instead.
- The Makefile runs the same scripts (and the same `components.sh` lookup) the workflows use, so the local result matches CI. Run `make -f "$MK" help` to list every target.

### Update `[Unreleased]` changelogs locally

[`update-unreleased-changelogs.sh`](.github/actions/run-git-cliff-commands/scripts/update-unreleased-changelogs.sh) is the script the `component-changelog-update` workflow runs on every push to `main`: it regenerates the `[Unreleased]` section of each component's `CHANGELOG.md`, processing components in parallel. Run the same update locally via the Makefile (same prerequisites as above; from the repo root):

```bash
# Selected components (comma-separated):
make -f "$MK" update-unreleased-changelogs COMPONENTS=coordinator,maru,postman

# All components (the default when COMPONENTS is omitted):
make -f "$MK" update-unreleased-changelogs
```

Notes:

- Unlike the `*-dry-run` targets this **writes** the `CHANGELOG.md` files (it never commits or pushes) — review with `git diff` afterwards. To preview a rewrite without touching files, use `prepend-dry-run` per component.
- Parallelism is capped by `MAX_PARALLEL` (default 4); per-component logs go to `${RUNNER_TEMP:-${TMPDIR:-/tmp}}/changelog-gen.<component>.log`.
- A component with no release-relevant commits since its last tag is left untouched.

### Per-component release

Each component has its own release workflow. Run the one that matches the component you want to ship:

| Component        | Workflow                                         | Release tag pattern              |
| ---------------- | ------------------------------------------------ | -------------------------------- |
| linea-besu       | [.github/workflows/lineth-besu-release.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/lineth-besu-release.yml)       | `releases/linea-besu-package/v[semver]` |
| coordinator      | [.github/workflows/coordinator-release.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/coordinator-release.yml)      | `releases/coordinator/v[semver]`        |
| maru             | [.github/workflows/maru-release-manual.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/maru-release-manual.yml)      | `releases/maru/v[semver]`        |
| postman          | [.github/workflows/postman-release.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/postman-release.yml)          | `releases/postman/v[semver]`            |
| prover           | [.github/workflows/prover-release.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/prover-release.yml)           | `releases/prover/v[semver]`             |
| tx-exclusion-api | [.github/workflows/tx-exclusion-api-release.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/tx-exclusion-api-release.yml) | `releases/tx-exclusion-api/v[semver]`   |

Notes:

- **Branches.** A per-component release can be cut from either `main` or a feature branch (e.g. for a hot-fix release).
- **Feature-branch restriction.** When the workflow is run from a feature branch, `release_tag_suffix` is **required** (e.g. producing `releases/coordinator/v1.2.3-hotfix`). Without a suffix the new tag could collide with tags produced from other branches.
- **Docker image suffix.** `image_tag_suffix` is **optional**.
- **GitHub Release page.** Each successful run publishes a GitHub Release containing the updated component `CHANGELOG.md` and the docker image pull instructions.

### Milestone release

Milestone releases bundle every component into a single Lineth release.

- **Workflow:** [.github/workflows/lineth-milestone-release-with-dry-run.yml](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/lineth-milestone-release-with-dry-run.yml)
- **Release tag pattern:** `releases/linea/v[semver]`
- **Branch:** can only be run from `main`.

#### Unified-cut behavior

For each component, the milestone workflow decides between two paths based on whether the component's release version has bumped at the milestone commit:

- **Bumped → release the component.** A new per-component release is cut as part of the milestone (new tag, docker image, GitHub Release page).
- **Not bumped → do nothing.** No new component release is cut. The existing docker image associated with the component's latest release tag will be shown on the milestone release page.

The milestone GitHub Release page aggregates the `CHANGELOG` entries from every component (newly released or carried over) and lists their docker image pull instructions.

#### Dry-run on a temporary branch before releasing on main

The milestone workflow defaults to running a **dry run on a temporary branch forked from the latest `main`** before touching `main` itself. This catches issues (e.g. failing e2e, docker push permission gaps, changelog generation errors) without leaving any artifacts on `main`. The job graph is:

1. **`create-temp-branch-and-dispatch-release`** — forks a new branch `ci/milestone-dry-run-<timestamp>` from `origin/main` and dispatches the `lineth-milestone-release.yml` workflow against it. All artifacts (i.e. tags and GitHub releases) produced in the dispatched run will be thrown away later in later workflow.
2. **`manual-run-release-on-main`** — guarded by the `run-release-on-main` GitHub Environment, this job blocks on **manual approval** in the GitHub UI. Reviewers should:
   - Open the dispatched milestone run (URL is printed in the kickoff job's summary) and confirm every job (build, e2e, per-component gh-release, milestone gh-release) succeeded against the temp branch.
   - Spot-check the draft GitHub Releases that the dry run produced (they are clearly suffixed with `-dry-run-<timestamp>`).
   - Approve the environment gate to proceed with the real release on `main`, or reject to abort.
3. **`dry-run-release-cleanup`** — runs after the manual gate is approved. It waits for the dispatched dry-run to reach a terminal state and then removes every artifact the dry run created:
   - **GitHub releases + git tags** — enumerates tags reachable from the temp branch but not from `origin/main` and removed all of them with their associated releases.
   - **Temp branch** — `git push origin --delete ci/milestone-dry-run-<timestamp>`.
   - **Please note that no images will be pushed to Docker Hub during dry run release.**
4. **`milestone-release-on-main`** — only runs after the manual gate is approved. Calls `lineth-milestone-release.yml` against `main`.

## Looking for the Lineth code?

Lineth's stack is made up of multiple repositories. These include:

- This repo, [lineth-monorepo](https://github.com/LFDT-Lineth/lineth-monorepo): The main repository for the Lineth stack & Linea network
> Also maintains a set of Linea-Besu plugins for the sequencer and RPC nodes.
- [linea-besu](./linea-besu/): Besu build configured for Linea (now in-tree; previously `Consensys/linea-besu-upstream`)
- [tracer](./tracer/): Linea-Besu plugin which produces the traces that the constraint system applies and that serve as inputs to the prover (now in-tree; previously `Consensys/linea-tracer`)
- [tracer-constraints](./tracer-constraints/): Implementation of the constraint system from the specification (now in-tree; previously `Consensys/linea-constraints`)
- [maru](./maru/): Consensus client for the Linea sequencer (now in-tree; previously `Consensys/maru`)
- [linea-specification](https://github.com/Consensys/linea-specification): Specification of the constraint system defining Linea's zkEVM

Linea abstracts away the complexity of this technical architecture to allow developers to:

- [Bridge tokens](https://docs.linea.build/developers/guides/bridge)
- [Deploy a contract](https://docs.linea.build/developers/quickstart/deploy-smart-contract)
- [Run a node](https://docs.linea.build/developers/guides/run-a-node)

... and more.

## How to contribute

Contributions are welcome!

### Guidelines for non-code and other trivial contributions

Please keep in mind that we do not accept non-code contributions like fixing comments, typos or some other trivial fixes. Although we appreciate the extra help, managing lots of these small contributions is unfeasible, and puts extra pressure in our continuous delivery systems (running all tests, etc). Feel free to open an issue pointing to any of those errors, and we will batch them into a single change.

1. [Create an issue](https://github.com/LFDT-Lineth/lineth-monorepo/issues)
> If the proposed update is non-trivial, also tag us for discussion.
2. Submit the update as a pull request from your [fork of this repo](https://github.com/LFDT-Lineth/lineth-monorepo/fork), and tag us for review.
> Include the issue number in the pull request description and (optionally) in the branch name.

Consider starting with a ["good first issue"](https://github.com/LFDT-Lineth/lineth-monorepo/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### Commit message format

All commits must follow the [Conventional Commits](https://www.conventionalcommits.org) format, enforced locally by a Husky [commit-msg](.husky/commit-msg) hook:

```
<type>(<scope>): <short description>

[optional body]

[optional footer: Closes #<issue>, BREAKING CHANGE: ...]
```

**Allowed types:** `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `chore`, `ci`, `revert`, `build`

**Required scope** (one or multiple of):

| Scope | Area |
|---|---|
| `coordinator` | Coordinator service |
| `maru` | Maru consensus client |
| `prover` | Prover |
| `prover-ray` | Prover Ray (RISC-V) |
| `postman` | Message bridging and executor |
| `tx-exclusion-api` | Transaction exclusion API |
| `linea-besu` | Linea-Besu package & plugins |
| `tracer` | Tracer |
| `sequencer` | Sequencer |
| `state-recovery` | State recovery |
| `contracts` | Smart contracts |
| `sdk-core` / `sdk-ethers` / `sdk-viem` | SDKs |
| `jvm-libs` | JVM shared libraries |
| `blob-libs` | Blob libraries |
| `e2e` | End-to-end tests |
| `ci` | CI/CD workflows |
| `docker` | Docker / compose |
| `deps` | Dependency updates |
| `misc` | For anything that does not have impact on deliverable, e.g docs, configs, AI agents, etc |

**Examples:**
```
feat(coordinator): add retry logic for L1 message sending

Retries up to 3 times on transient network errors before failing.

Closes #456
```

```
chore(coordinator,sequencer,tracer,tx-exclusion-api): update to java 25
```

To write a single-line breaking change commit from the terminal:
```bash
git commit -m 'feat(coordinator)!: breaking changes'
```

To write a multi-line commit from the terminal:
```bash
git commit -m $'feat(coordinator): add retry logic\n\nRetries up to 3 times on transient network errors.\n\nCloses issue# 123'
```

To bypass the commit-msg hook: (USE WITH CAUTION)
```bash
git commit -m 'Just some trivial changes could find proper prefix and irrelevant to version change' --no-verify
```

Before contributing, ensure you're familiar with:

- Our [contribution guide](docs/contribute.md)
- Our [code of conduct](docs/code-of-conduct.md)
- The [Besu contribution guide](https://wiki.hyperledger.org/display/BESU/Coding+Conventions), for Besu:Linea related contributions
- Our [security policy](docs/security.md)

### PR title

**PR titles must follow the same [Conventional Commits](https://www.conventionalcommits.org) format as commit messages** (see [Commit message format](#commit-message-format) above for the allowed `<type>(<scope>): <short description>` shape, types, and scopes).

This matters because PRs are **squash-merged** into `main`: GitHub uses the PR title as the single resulting commit message on `main`. Our release tooling — [git-cliff](https://github.com/orhun/git-cliff), which drives automated version bumps and `CHANGELOG.md` generation in the [release workflows](#release-workflows) — parses those commit messages to decide the next semver bump and to categorize entries in the changelog. A non-conforming PR title turns into a non-conforming commit on `main`, which means:

- **No automatic version bump** for the affected component (git-cliff will skip it).
- **Missing or miscategorized changelog entry** on the next release.

Examples of good PR titles:

```
feat(coordinator): add retry logic for L1 message sending
fix(prover): correct integer overflow in trace builder
chore(linea-besu,sequencer): bump dependency versions
feat(coordinator)!: rename public API method (BREAKING CHANGE)
```

Please note that the lineth-monorepo GitHub [CI](https://github.com/LFDT-Lineth/lineth-monorepo/actions/workflows/main.yml) will lint the PR title when new commits pushed to the PR branch, and the whole CI will fail if the PR title doesn't conform.

### Useful links

- [Linea docs](https://docs.linea.build) managed from a [public repo](https://github.com/Consensys/doc.linea)
- [Linea blog](https://linea.mirror.xyz)
- [Support](https://support.linea.build)
- [X](https://x.com/LineaBuild)

