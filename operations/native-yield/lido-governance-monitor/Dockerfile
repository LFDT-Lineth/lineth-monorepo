# kics-scan disable=965a08d7-ef86-4f14-8792-4a3b2098937e
# Apt Get Install Pin Version Not Defined: apt packages are intentionally unpinned.
# They track the node:slim base image; pinning would break the build on base refresh
# for negligible security gain on top of --no-install-recommends.
ARG NODE_VERSION=24.24.0
# Digest of node:${NODE_VERSION}-slim, kept in sync with .nvmrc. If you override
# NODE_VERSION at build time, override NODE_IMAGE_DIGEST to match.
ARG NODE_IMAGE_DIGEST=sha256:115c0283a4266dd3efe6c0cd3841738842d8fd66fb8b4fd2eebbaee2ff7d27b8

FROM node:${NODE_VERSION}-slim@${NODE_IMAGE_DIGEST} AS base

# Fail the build if NODE_VERSION and NODE_IMAGE_DIGEST drift: CI passes
# NODE_VERSION from .nvmrc but not the digest, and with tag@digest only the
# digest selects content — a .nvmrc bump alone would silently build the old
# Node under a new label.
ARG NODE_VERSION
RUN [ "$(node --version)" = "v${NODE_VERSION}" ]

ENV PNPM_HOME="/pnpm"
ENV PATH="$PNPM_HOME:$PATH"

# Temp fix for the corepack issue described in https://github.com/pnpm/pnpm/issues/9029
# Use `npm install` (not the `i` alias): KICS only whitelists the literal word `install`.
# Version pinned to 0.35.0; bump deliberately.
RUN npm install -g corepack@0.35.0

RUN corepack enable

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates bash curl \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

FROM base AS builder

WORKDIR /usr/src/app

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.json ./
COPY patches/ ./patches/
COPY ./operations/native-yield/lido-governance-monitor/package.json ./operations/native-yield/lido-governance-monitor/package.json
COPY ./ts-libs/linea-shared-utils/package.json ./ts-libs/linea-shared-utils/package.json
COPY ./ts-libs/eslint-config/package.json ./ts-libs/eslint-config/package.json

# kics-scan ignore-line
# Versions are pinned by pnpm-lock.yaml (--frozen-lockfile); this is a workspace
# install from the lockfile, not a single-package add. KICS: NPM Install Without Pinned Version.
RUN --mount=type=cache,id=pnpm,target=/pnpm/store pnpm install --frozen-lockfile --prefer-offline --ignore-scripts

COPY ./operations/native-yield/lido-governance-monitor ./operations/native-yield/lido-governance-monitor
COPY ts-libs/linea-shared-utils ./ts-libs/linea-shared-utils
COPY ts-libs/eslint-config ./ts-libs/eslint-config

# Generate Prisma client and build
# DATABASE_URL is required for prisma generate but not used during build
RUN --mount=type=cache,id=pnpm,target=/pnpm/store DATABASE_URL=postgresql://localhost:5432/dummy pnpm --filter @lfdt-lineth/lido-governance-monitor db:generate \
    && pnpm run build \
    && pnpm --config.allow-unused-patches=true --config.block-exotic-subdeps=false deploy --legacy --ignore-scripts --filter=./operations/native-yield/lido-governance-monitor --prod ./prod/operations/native-yield/lido-governance-monitor

FROM node:${NODE_VERSION}-slim@${NODE_IMAGE_DIGEST} AS production

ENV NODE_ENV=production

WORKDIR /usr/src/app

RUN apt-get update \
    && apt-get install -y --no-install-recommends openssl \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

# Runtime files are intentionally root-owned (no --chown=node:node): the node user
# only needs read/execute, and root ownership prevents tampering with code and
# migrations. The writable Prisma cache is chown'd separately below.
# KICS: Chown Flag Exists.
COPY --from=builder /usr/src/app/prod/operations/native-yield/lido-governance-monitor ./operations/native-yield/lido-governance-monitor
COPY LICENSE-APACHE LICENSE-MIT /licenses/

# Copy prompts directory (not included in dist)
COPY --from=builder /usr/src/app/operations/native-yield/lido-governance-monitor/src/prompts ./operations/native-yield/lido-governance-monitor/src/prompts

# Copy prisma migrations for runtime migrate deploy
COPY --from=builder /usr/src/app/operations/native-yield/lido-governance-monitor/prisma ./operations/native-yield/lido-governance-monitor/prisma
COPY --from=builder /usr/src/app/operations/native-yield/lido-governance-monitor/prisma.config.ts ./operations/native-yield/lido-governance-monitor/prisma.config.ts

RUN mkdir -p /home/node/.cache/prisma \
    && chown -R node:node /home/node/.cache

WORKDIR /usr/src/app/operations/native-yield/lido-governance-monitor

# The prisma engines dir must be node-writable: the production init container runs
# `prisma migrate deploy` before app start (see docs/db-migration.md), which extracts
# the schema-engine binary into node_modules on first run. The rest of node_modules
# stays root-owned; only this subdir is delegated to node. KICS "Chown Flag Exists"
# targets the COPY --chown flag, not RUN chown, so this does not re-trigger that rule.
RUN chown -R node:node node_modules/.pnpm/@prisma+engines@*/node_modules/@prisma/engines

# One-shot batch job (run.ts exits after a single run); nothing long-running to probe.
HEALTHCHECK NONE

# Numeric uid:gid — Kubernetes cannot verify runAsNonRoot against a named user.
USER 1000:1000

CMD [ "node", "./dist/run.js" ]

# Build-time metadata as defined at http://label-schema.org
# Values are injected by scripts/docker/build-image.sh.
ARG BUILD_DATE
ARG VCS_REF
ARG VERSION
LABEL org.label-schema.build-date=$BUILD_DATE \
	org.label-schema.name="lido-governance-monitor" \
	org.label-schema.description="Lineth Lido governance monitor" \
	org.label-schema.url="https://consensys.io/" \
	org.label-schema.vcs-ref=$VCS_REF \
	org.label-schema.vcs-url="https://github.com/LFDT-Lineth/lineth-monorepo" \
	org.label-schema.vendor="ConsenSys" \
	org.label-schema.version=$VERSION \
	org.label-schema.schema-version="1.0" \
	org.opencontainers.image.licenses="MIT OR Apache-2.0"
