# The opencode variant's image: the shared Go A2A<->ACP harness with the
# OpenCode backend (this directory) + OpenCode, the agent runtime of
# Open-Inspect, plus the CLIs the agent uses from its shell tool: git, gh,
# ripgrep. There is deliberately no kubectl: the investigator has no cluster
# access. Build from the project root, which holds the Go module and
# the skill: docker buildx build -f opencode/Dockerfile .
# Multi-platform (linux/amd64, linux/arm64): the Go harness is cross-compiled
# on the build host; the runtime stage is built per target platform.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS builder
ARG TARGETARCH

WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY internal ./internal
COPY opencode/*.go ./opencode/
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -o /out/causely-opencode ./opencode

FROM debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0

ARG TARGETARCH
ARG VERSION=0.1.0
# Bump deliberately; every download is verified against a checksum.
ARG GH_VERSION=2.80.0
# OpenCode's standalone release binary (github.com/anomalyco/opencode, the
# repository formerly sst/opencode), pinned by the sha256 GitHub publishes
# for each release asset. 2.x uses the V2 configuration schema the harness
# writes (config.go).
ARG OPENCODE_VERSION=2.3.0
ARG OPENCODE_SHA256_AMD64=fc0f81522aceeabac47693d88389efa2bc517ce74c2c38fd6967819fcc6e4d3b
ARG OPENCODE_SHA256_ARM64=3207fb5cdec448d479242c0f1a14f4f7bdfcad3a79209b5eb8f9003725e93711

RUN apt-get update \
    && apt-get install -y --no-install-recommends bash ca-certificates curl git jq ripgrep \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 65532 kagent \
    && useradd --uid 65532 --gid 65532 --home-dir /data --shell /usr/sbin/nologin kagent \
    && mkdir -p /data/work \
    && chown -R 65532:65532 /data

# gh, checksum-verified, installed off PATH; /usr/local/bin/gh is the wrapper
# that supplies the token (see internal/acpharness/gh-wrapper.sh).
RUN set -eu; \
    cd /tmp; \
    tarball="gh_${GH_VERSION}_linux_${TARGETARCH}.tar.gz"; \
    curl -fsSLO "https://github.com/cli/cli/releases/download/v${GH_VERSION}/${tarball}"; \
    curl -fsSL "https://github.com/cli/cli/releases/download/v${GH_VERSION}/gh_${GH_VERSION}_checksums.txt" | grep " ${tarball}\$" | sha256sum -c -; \
    mkdir -p /opt/gh; \
    tar -xzf "${tarball}" -C /opt/gh --strip-components=1; \
    rm "${tarball}"
COPY --chmod=0755 internal/acpharness/gh-wrapper.sh /usr/local/bin/gh
# git authenticates to GitHub through gh, so the token is only ever read
# from the file by the wrapper, never placed in git config or a remote URL.
RUN git config --system credential.https://github.com.helper '' \
    && git config --system --add credential.https://github.com.helper '!/usr/local/bin/gh auth git-credential' \
    && git config --system init.defaultBranch main

# OpenCode, checksum-verified.
RUN set -eu; \
    case "${TARGETARCH}" in \
      amd64) asset=x64; sum="${OPENCODE_SHA256_AMD64}" ;; \
      arm64) asset=arm64; sum="${OPENCODE_SHA256_ARM64}" ;; \
      *) echo "unsupported architecture ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /tmp/opencode.tar.gz "https://github.com/anomalyco/opencode/releases/download/v${OPENCODE_VERSION}/opencode-linux-${asset}.tar.gz"; \
    echo "${sum}  /tmp/opencode.tar.gz" | sha256sum -c -; \
    mkdir -p /tmp/opencode; \
    tar -xzf /tmp/opencode.tar.gz -C /tmp/opencode; \
    install -m 0755 "$(find /tmp/opencode -type f -name opencode | head -n 1)" /usr/local/bin/opencode; \
    rm -rf /tmp/opencode /tmp/opencode.tar.gz; \
    opencode --version | grep -F "${OPENCODE_VERSION}"

# The investigator has no cluster access: fail the build if a base image or a
# later change brings in a cluster client.
RUN ! command -v kubectl >/dev/null 2>&1 && ! command -v helm >/dev/null 2>&1

COPY skills /opt/causely/skills
COPY --from=builder /out/causely-opencode /usr/local/bin/causely-opencode

ENV HOME=/data \
    PATH=/usr/local/bin:/usr/bin:/bin
WORKDIR /data/work
USER 65532:65532

LABEL org.opencontainers.image.source="https://github.com/causely-oss/background-agents" \
      org.opencontainers.image.description="Causely investigator: OpenCode as a kagent BYO Harness" \
      org.opencontainers.image.version="$VERSION"

ENTRYPOINT ["/usr/local/bin/causely-opencode"]
