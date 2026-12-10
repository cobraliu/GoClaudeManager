# GoClaudeManager container image — multi-arch (linux/amd64 + linux/arm64,
# the latter runs natively on Apple-silicon Macs).
#
#   # this machine's arch
#   docker build -t gocm .
#   # run as the same user (name/uid/gid) as the host account, with sudo
#   docker build --build-arg USERNAME=$(id -un) --build-arg USER_UID=$(id -u) \
#                --build-arg USER_GID=$(id -g) -t gocm .
#   # both arches (needs buildx + QEMU binfmt for the arm64 runtime stage)
#   docker buildx build --platform linux/amd64,linux/arm64 -t <repo>/gocm --push .
#   # behind the GFW: pull base images through a mirror, Go modules via goproxy.cn
#   docker build --build-arg REGISTRY=docker.m.daocloud.io \
#                --build-arg APT_MIRROR=mirrors.ustc.edu.cn -t gocm .
#
# Frontend and Go stages run on the BUILD platform (the bundle is arch-neutral,
# Go cross-compiles), so only the final apt/npm stage executes for the target.

ARG REGISTRY=docker.io
ARG NODE_VERSION=22
ARG GO_VERSION=1.25.5
# build = compile the frontend in Docker; prebuilt = use frontend/dist as-is.
ARG FRONTEND=build

# ── 1. frontend bundle ──────────────────────────────────────────────────────
FROM --platform=$BUILDPLATFORM ${REGISTRY}/library/node:${NODE_VERSION}-bookworm-slim AS web-build
ARG NPM_REGISTRY=https://registry.npmmirror.com
# Sub-path deployment: must match ROOT_PATH at runtime (e.g. /gocm/).
ARG VITE_BASE=/
# V8 heap cap for the vite build (peaks ~2 GB RSS uncapped). On small builder
# VMs (e.g. Colima's 2 GB default) pass --build-arg NODE_HEAP_MB=1200.
ARG NODE_HEAP_MB=4096
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
RUN npm config set registry "$NPM_REGISTRY" && npm ci --no-audit --no-fund
COPY frontend/ ./
RUN NODE_OPTIONS="--max-old-space-size=$NODE_HEAP_MB" VITE_BASE="$VITE_BASE" npm run build

# --build-arg FRONTEND=prebuilt: skip the node build and use frontend/dist from
# the build context (run `cd frontend && npm run build` on the host first).
# Handy on low-memory builders; the bundle is arch-neutral.
FROM scratch AS web-prebuilt
COPY frontend/dist/ /src/frontend/dist/

FROM web-${FRONTEND} AS web

# ── 2. Go binaries (cross-compiled, pure Go / no CGO) ───────────────────────
FROM --platform=$BUILDPLATFORM ${REGISTRY}/library/golang:${GO_VERSION}-bookworm AS go
ARG GOPROXY=https://goproxy.cn,direct
ARG TARGETOS TARGETARCH
ENV GOPROXY=$GOPROXY GOSUMDB=off GOFLAGS=-mod=mod CGO_ENABLED=0 GOTOOLCHAIN=local
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ cmd/
COPY internal/ internal/
# Embed the real bundle (internal/web/dist is only a placeholder in git).
COPY --from=web /src/frontend/dist/ internal/web/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    export GOOS=$TARGETOS GOARCH=$TARGETARCH \
 && go build -trimpath -ldflags='-s -w' -o /out/gocm              ./cmd/server \
 && go build -trimpath -ldflags='-s -w' -o /out/proxy             ./cmd/proxy \
 && go build -trimpath -ldflags='-s -w' -o /out/claude-structured ./cmd/claude-structured

# Build outputs only, for hot-deploying into a running container without
# rebuilding the runtime image (see hotdeploy.sh):
#   docker build --target artifacts --output type=local,dest=.hot .
FROM scratch AS artifacts
COPY --from=go /out/ /bin/
COPY --from=web /src/frontend/dist/ /dist/

# ── 3. runtime ──────────────────────────────────────────────────────────────
FROM ${REGISTRY}/library/node:${NODE_VERSION}-bookworm-slim
ARG NPM_REGISTRY=https://registry.npmmirror.com
# Set to 1 to include LibreOffice (Office → PDF previews; adds ~500 MB).
ARG WITH_LIBREOFFICE=0
ARG CLAUDE_CODE_VERSION=latest
# Optional Debian mirror host, e.g. mirrors.ustc.edu.cn (default deb.debian.org).
ARG APT_MIRROR=

# tmux runs the sessions; git for diffs/changes; ssh for the Remote file
# browser; iproute2 (ss) for per-process network stats and restart.sh's port
# handling.
RUN if [ -n "$APT_MIRROR" ]; then sed -i "s#deb.debian.org#$APT_MIRROR#g" /etc/apt/sources.list.d/debian.sources; fi \
 && apt-get update \
 && apt-get install -y --no-install-recommends \
      tmux git openssh-client ca-certificates curl procps iproute2 less tini locales sudo \
      $( [ "$WITH_LIBREOFFICE" = 1 ] && echo libreoffice-impress libreoffice-writer libreoffice-calc fonts-noto-cjk ) \
 && sed -i 's/^# *\(en_US.UTF-8\)/\1/' /etc/locale.gen && locale-gen \
 && rm -rf /var/lib/apt/lists/*

# Claude Code CLI (the tool the sessions run).
RUN npm config set registry "$NPM_REGISTRY" \
 && npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
 && npm cache clean --force

# Runtime user = the host user, so files in bind mounts keep the right owner.
# Required build args (docker-compose.yml passes them from .env):
#   --build-arg USERNAME=$(id -un) --build-arg USER_UID=$(id -u) --build-arg USER_GID=$(id -g)
# The user gets passwordless sudo. The base image's unused "node" user
# (uid/gid 1000) is removed so it can't collide; if the gid already exists
# (e.g. macOS staff=20 is "dialout" in Debian) that group is reused.
ARG USERNAME
ARG USER_UID
ARG USER_GID
RUN set -e \
 && if [ -z "$USERNAME" ] || [ -z "$USER_UID" ] || [ -z "$USER_GID" ]; then \
      echo "build args USERNAME, USER_UID, USER_GID are required" >&2; exit 1; fi \
 && { userdel -r node 2>/dev/null || true; } && { groupdel node 2>/dev/null || true; } \
 && group="$(getent group "$USER_GID" | cut -d: -f1)" \
 && if [ -z "$group" ]; then groupadd -g "$USER_GID" "$USERNAME" && group="$USERNAME"; fi \
 && useradd -m -d "/home/$USERNAME" -s /bin/bash -u "$USER_UID" -g "$group" "$USERNAME" \
 && echo "$USERNAME ALL=(ALL) NOPASSWD:ALL" > "/etc/sudoers.d/$USERNAME" \
 && chmod 0440 "/etc/sudoers.d/$USERNAME" \
 && visudo -cf "/etc/sudoers.d/$USERNAME"

# Layout mirrors a checkout so restart.sh runs unchanged (ROOT=/app):
#   /app/bin/*  /app/frontend/dist  /app/data (db)  /app/run (logs/pids)
# Deployment specifics (PROXY_UPSTREAM, ports, HOME, mounts) are NOT baked in:
# pass them at run time — see docker-compose.yml.
ENV HOME=/home/${USERNAME} \
    USER=${USERNAME} \
    LANG=en_US.UTF-8 LC_ALL=en_US.UTF-8 \
    WEB_PORT=19099 \
    LEGACY_DB=

COPY --from=go /out/ /app/bin/
COPY --from=web /src/frontend/dist/ /app/frontend/dist/
COPY restart.sh docker-entrypoint.sh /app/
RUN chmod 755 /app/restart.sh /app/docker-entrypoint.sh \
 && mkdir -p /app/data /app/run /workspace "/home/$USERNAME/.ssh" \
 && chown -R "$USER_UID:$USER_GID" /app /workspace "/home/$USERNAME" \
 && chmod 700 "/home/$USERNAME/.ssh"

USER ${USERNAME}
WORKDIR /app
# No VOLUME here: mounts are declared by the deployment (docker-compose.yml),
# so no stray anonymous volumes. /app/data must be persisted by the deployment.
EXPOSE 19099

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD curl -fsS --noproxy '*' "http://127.0.0.1:${WEB_PORT}/health" >/dev/null || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/app/docker-entrypoint.sh"]
