FROM golang:1.25-bookworm AS builder

RUN apt-get update && apt-get install -y --no-install-recommends \
  git \
  build-essential \
  libsqlite3-dev \
  pkg-config \
  && rm -rf /var/lib/apt/lists/*

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY cmd/ ./cmd/
COPY internal/ ./internal/

RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -o oswald ./cmd/oswald
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -o oswald-host ./cmd/oswald-host
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -o oswald-server ./cmd/oswald-server
RUN CGO_ENABLED=1 go build -tags sqlite_fts5 -o oswald-worker ./cmd/oswald-worker

FROM debian:bookworm-slim

LABEL org.opencontainers.image.source="https://github.com/jonahgcarpenter/oswald-ai"

RUN apt-get update && apt-get install -y --no-install-recommends \
  ca-certificates \
  curl \
  git \
  gnupg \
  tzdata \
  libsqlite3-0 \
  sqlite3 \
  libstdc++6 \
  libatomic1 \
  ffmpeg \
  poppler-utils \
  python3 \
  tini \
  xz-utils \
  chromium \
  fonts-liberation \
  fonts-noto-color-emoji \
  && rm -rf /var/lib/apt/lists/*

# Node.js 26 for MCP stdio servers (node/npx). The bookworm archive ships
# Node 18, below what current MCP servers require, so install a pinned
# upstream build into /usr/local — on PATH for the service and the agent
# terminal alike.
ARG NODE_VERSION=26.8.1
RUN arch=$(dpkg --print-architecture) \
  && case "$arch" in amd64) node_arch=x64;; arm64) node_arch=arm64;; *) echo "unsupported architecture $arch for Node install" >&2; exit 1;; esac \
  && tarball="node-v${NODE_VERSION}-linux-${node_arch}.tar.xz" \
  && curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/SHASUMS256.txt" -o /tmp/SHASUMS256.txt \
  && curl -fsSL "https://nodejs.org/dist/v${NODE_VERSION}/${tarball}" -o "/tmp/${tarball}" \
  && grep "${tarball}" /tmp/SHASUMS256.txt | (cd /tmp && sha256sum -c -) \
  && tar -xJf "/tmp/${tarball}" -C /usr/local --strip-components=1 \
  && rm -f "/tmp/${tarball}" /tmp/SHASUMS256.txt \
  && node -v && npm -v && npx -v

# GitHub CLI for agent-assisted repo workflows; auth comes from GH_TOKEN at
# runtime, never from the image.
RUN mkdir -p /usr/share/keyrings \
  && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg | dd of=/usr/share/keyrings/githubcli-archive-keyring.gpg status=none \
  && chmod go+r /usr/share/keyrings/githubcli-archive-keyring.gpg \
  && echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" > /etc/apt/sources.list.d/github-cli.list \
  && apt-get update && apt-get install -y --no-install-recommends gh \
  && rm -rf /var/lib/apt/lists/*

RUN groupadd -g 10000 oswald-group && useradd -u 10000 --gid oswald-group --home-dir /home/oswald --no-create-home oswald

# Home directory for the service user; operator data lives in its .oswald root.
RUN install -d -m 0755 -o oswald -g oswald-group /home/oswald
RUN install -d -m 0700 -o oswald -g oswald-group /home/oswald/.oswald

# Binaries live in /opt/oswald, owned by root and read-only to the service user.
COPY --from=builder /app/oswald /opt/oswald/oswald
COPY --from=builder /app/oswald-host /opt/oswald/oswald-host
COPY --from=builder /app/oswald-server /opt/oswald/oswald-server
COPY --from=builder /app/oswald-worker /opt/oswald/oswald-worker

ENV PATH="/opt/oswald:${PATH}"
ENV HOME=/home/oswald TMPDIR=/tmp

# The control process runs as root only to switch profile workers to their
# allocated UIDs and apply ownership transitions. Drop every other capability:
# CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID, SETUID, FSETID.
WORKDIR /home/oswald

EXPOSE 8000

# tini is PID 1 so orphaned Chromium descendants are reaped; it forwards
# SIGTERM to oswald-server for the normal drain and Kubernetes pod lifecycle.
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["oswald-host"]
