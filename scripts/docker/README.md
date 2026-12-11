# Docker image builds

The Docker images published by CI are built by a single script,
[`build-image.sh`](./build-image.sh), which is called from two places:

| Caller | Entry point |
|--------|-------------|
| CI | [`.github/actions/docker-build-publish/action.yml`](../../.github/actions/docker-build-publish/action.yml), used by [`.github/workflows/reusable-docker-service-build.yml`](../../.github/workflows/reusable-docker-service-build.yml) (one entry per image in [`.github/docker-services.json`](../../.github/docker-services.json)) |
| Local | `make docker-build-<image>` ([`images.mk`](./images.mk), included from the root `Makefile`) |
| Package-local | `make -C maru docker-build-local-image` and `make -C linea-besu/package build-image`, which delegate here so their documented flags (`BESU_PACKAGE_TAG`, `PLATFORM`, …) keep working |

Both paths produce the same `docker buildx build` command line, and both take the
per-image recipe from the same place (the [service registry](#service-registry)), so a
local build reproduces what the pipeline does instead of approximating it.

## Service registry

How each image is built (Dockerfile, context, build args, build contexts, Node version,
push platforms) is written once, in [`.github/docker-services.json`](../../.github/docker-services.json),
and applied by `build-image.sh --service <key>`. CI reaches it through the `service` input of the
composite action, `make docker-build-<key>` calls it directly.

| Field | Read by | Meaning |
|-------|---------|---------|
| `image_name` | `build-image.sh` | Image repository (the workflow's `image_name` input overrides it) |
| `dockerfile_path`, `docker_context` | `build-image.sh` | Dockerfile and build context, relative to the repository root |
| `build_args` | `build-image.sh` | One `KEY=VALUE` per item |
| `build_contexts` | `build-image.sh` | One `NAME=PATH` per item |
| `node` | `build-image.sh` | `true` adds the `NODE_VERSION` build arg, from `.nvmrc` (override: `make … NODE_VERSION=…` or `--node-version`) |
| `push_platforms` | `build-image.sh` | Platforms when pushing; a local build stays `linux/amd64` |
| `provenance` | `build-image.sh` | Optional buildx `--provenance` value (`false`, `mode=max`, …); an explicit `--provenance` wins |
| `gradle_project` | workflow, `images.mk` | Gradle project whose `:app:installDist` runs before the image build (`""` = no pre-build) |
| `dockerhub_oidc_var`, `qemu`, `save_artifact`, `artifact_name` | workflow only | Docker Hub login, QEMU setup, artifact upload |

Entries for images that have their own workflow (`alltools` in `all-tools.yml`, `linea-besu-package` in
`reusable-lineth-besu-package-build-test-push.yml` and `lineth-besu-package-build-and-upload.yml`) carry only the
recipe fields: those workflows call the composite action with `service: <key>` and keep their own triggers, tags,
login and release steps. `reusable-docker-service-build.yml` rejects an entry without `dockerhub_oidc_var`.

Explicit flags override the entry, and `--build-arg` / `--build-context` items are added after
the entry's (buildx takes the last `--build-arg` of a name). In this mode the image name,
Dockerfile and context are read from `--image-name` / `--dockerfile` / `--context` only, never
from the `IMAGE_NAME` / `DOCKERFILE_PATH` / `LINETH_BUILD_CONTEXT_DIR` environment variables.
`--service` needs `jq` and must run from the repository root, which is where `make` and the
workflows run it.

The Docker CLI's own variables (`DOCKER_CONTEXT`, `DOCKER_HOST`, `DOCKER_CONFIG`, ...) are neither
read nor changed by the script: they reach `docker` exactly as you set them, so an exported
`DOCKER_CONTEXT=colima` (Colima, OrbStack and Rancher Desktop users) keeps selecting your daemon.
That is why the build context directory has its own name, `LINETH_BUILD_CONTEXT_DIR`, rather than
`DOCKER_CONTEXT`; the `docker_context` field of the registry and the action input keep their names.

## Local usage

```bash
make docker-build-list                                # available targets (shell completion works too: make docker-build-<TAB>)
make docker-build-coordinator                         # -> consensys/linea-coordinator:local
make docker-build-coordinator DOCKER_IMAGE_TAG=mytag
make docker-build-prover DRY_RUN=true                 # print the buildx command, build nothing
make docker-build-maru SKIP_PREBUILD=true             # reuse the gradle dist from a previous run
make docker-build-all
```

Each `docker-build-<image>` target is one entry of the [service registry](#service-registry):
the same Dockerfile, context, build args and named build contexts CI uses, and the same
pre-build step (`./gradlew <gradle_project>:app:installDist` where the entry has a
`gradle_project`). `make docker-build-list` lists the entries.

### linea-besu-package

`make docker-build-linea-besu-package` is the slowest target by a wide margin: its
pre-build chain compiles Besu from source and builds the tracer and sequencer
plugins, so expect `docker-build-all` to take a long time because of it. It runs
the same chain as CI's
`.github/actions/linea-besu-package/build-plugins-and-assemble`
(`build-besu` → `build-tracer-and-sequencer` → `clean` → `assemble` in
`linea-besu/package/Makefile`) and produces `consensys/linea-besu-package:local`,
the tag `docker/compose-*.yml` expects via `LINETH_BESU_PACKAGE_TAG`.

Once assembled, iterate on the image alone with `SKIP_PREBUILD=true`. The image is the
`linea-besu-package` registry entry, with one deliberate deviation from CI: the target
overrides the entry's build context (CI's `linea-besu/package/linea-besu`) with
`linea-besu/package/tmp` (identical image — the Dockerfile only does
`COPY besu /opt/besu/` — but all generated files stay inside `tmp/`, which
`make -C linea-besu/package clean` removes). `make -C linea-besu/package build-image` is
a package-local wrapper that runs the same `--service linea-besu-package` build from the repo
root, with the same context override, and keeps its own `BESU_PACKAGE_TAG` / `PLATFORM` variables.

### Variables

| Variable | Default | Meaning |
|----------|---------|---------|
| `DOCKER_IMAGE_TAG` | `local` | Tag applied to the built image |
| `DOCKER_BUILDER` | `lineth-local` | Buildx builder to use; created on demand with the `docker-container` driver, matching CI. Set to empty to use your current builder |
| `PLATFORMS` | *(empty)* | Comma-separated platforms; empty means `linux/amd64`, as in the CI test build |
| `REGISTRY_CACHE` | `false` | `true` imports `<image>:buildcache-amd64` from Docker Hub like CI does. Off by default so local builds need no network or credentials |
| `DRY_RUN` | `false` | `true` prints the commands instead of running them, and skips the pre-build step. A missing Dockerfile or build context is a warning rather than an error, so you can inspect the command before anything is assembled |
| `SKIP_PREBUILD` | `false` | `true` skips the gradle/dist step |
| `NODE_VERSION` | from `.nvmrc` | Passed to the images whose registry entry has `"node": true`; CI reads the same `.nvmrc` |
| `NODE_IMAGE_DIGEST` | pinned in each Dockerfile | Digest of the node base image (`node:${NODE_VERSION}-slim`; postman uses `-trixie-slim`). When overriding `NODE_VERSION`, override this too — the digest, not the tag, decides what actually gets built |
| `LINETH_VCS_REF` | `GITHUB_SHA`, else `git rev-parse HEAD` | `VCS_REF` build arg for every image |
| `LINETH_BUILD_DATE` | now, UTC (RFC 3339) | `BUILD_DATE` build arg for every image |

### Simulating a multi-arch publish build

```bash
make docker-build-coordinator PLATFORMS=linux/amd64,linux/arm64
```

A multi-platform build cannot be loaded into the local image store, so the result
stays in the build cache — enough to verify that the image builds for `arm64`.
The script warns about this. QEMU must be available (Docker Desktop ships it;
on Linux run `docker run --privileged --rm tonistiigi/binfmt --install arm64`).

## Behaviour reproduced from CI

* **Tags** — `--tags` takes a comma-separated list. Entries are trimmed,
  de-duplicated (first occurrence wins) and an empty result is a hard error. The
  first entry is the *primary* tag: it is the only one applied to a local
  (`--load`) build and the one `--save-to` exports.
* **Push vs local** — without `--push` the build targets `linux/amd64`, tags the
  primary tag only and `--load`s it. With `--push` it targets
  `linux/amd64,linux/arm64` (unless `--platforms` says otherwise) and pushes
  every tag.
* **Cache** — registry cache at `<image>:buildcache-amd64` / `-arm64`; imported
  on both paths and exported (`mode=max`) only when pushing. Disabled for runs
  without registry credentials: fork pull requests and dependabot.
* **Metadata** — `VERSION` (primary tag), `VCS_REF` (`GITHUB_SHA`, else git
  `HEAD`) and `BUILD_DATE` (RFC 3339, UTC) are injected as build args on every
  build. Each first-party Dockerfile declares those three `ARG`s and turns them
  into `org.label-schema.*` labels, so images are traceable to a commit. A
  caller-supplied `--build-arg` of the same name still wins; `LINETH_VCS_REF` and
  `LINETH_BUILD_DATE` override the defaults.
* **Licenses** — a locally loaded image must carry the
  `org.opencontainers.image.licenses` label and `/licenses/LICENSE-APACHE` and
  `/licenses/LICENSE-MIT`, otherwise the build fails. Downstream images that do
  not ship them pass `--no-license-check` (`LICENSE_CHECK=false`).
* **Artifacts** — `--save-to FILE` runs `docker save … | gzip` on the primary
  image, which CI uploads as a workflow artifact.

The GitHub-specific parts stay in the composite action: QEMU/buildx setup,
appending `develop_tag` on `main`, credential-less run detection and artifact
upload.

## Adding an image

1. Add an entry to [`.github/docker-services.json`](../../.github/docker-services.json)
   (every field in the table above). `make docker-build-<key>` and `docker-build-all` work
   immediately. For shell completion, also add `docker-build-<key>` to `DOCKER_SERVICE_TARGETS` in
   [`images.mk`](./images.mk): zsh reads the Makefile as text, so the names must be written out
   literally. If you forget, nothing breaks and `make docker-build-list` / `docker-build-all` warn.
   The key must not be `all` or `list`, which are explicit make targets.
2. Build it from CI. Either add the key to the parts of
   [`reusable-docker-service-build.yml`](../../.github/workflows/reusable-docker-service-build.yml)
   that GitHub resolves before checkout (the `runs-on` and `environment` maps, and the
   `workflow_dispatch` options if the image can be built by hand), give the entry the CI-only fields
   (`dockerhub_oidc_var`, `qemu`, `save_artifact`, `artifact_name`) and add a job that calls it in the
   orchestrating workflows; or, for an image with its own workflow like `alltools`, call
   `./.github/actions/docker-build-publish` there with `service: <key>` and add the registry file to
   that workflow's `paths` triggers and filters, so a recipe change rebuilds the image.
3. In the Dockerfile, copy `LICENSE-APACHE` and `LICENSE-MIT` to `/licenses/`
   and set the `org.opencontainers.image.licenses` label.

An image that needs more than the registry gives (like `linea-besu-package`, which assembles its
build context locally first) can add an explicit `docker-build-<key>` target to
[`images.mk`](./images.mk) that runs its pre-build and then calls `$(DOCKER_BUILD) --service <key>`,
overriding only what differs from CI with flags.

## Prover-ray

Run **Prover Ray Release** to publish `consensys/lineth-prover-ray` through the
shared component release workflow and create a draft release with pull commands.
Pin the full published tag in local setup. The Docker image targets Linux AMD64.

```bash
make docker-build-prover-ray
./prover-ray/scripts/docker-smoke.sh consensys/lineth-prover-ray:local
```

The image holds only the Go prover. Guest ELFs are released
separately (see `riscv-guests/README.md`) and mounted in the guests folder at run
time; one prover-ray version can serve several guests. Without a second argument
the smoke test builds the guest natively from `riscv-guests` at the same commit
(`make -C riscv-guests install-deps` installs the toolchain), as the release gate does.

Mount a config at `CONFIG_FILE` with the stack's shared queue paths and select
`execution.prover_mode = "dev-mock"` or `"dev-zkvm"`, as in
`prover-ray/config/config-dev-zkvm.toml`.
