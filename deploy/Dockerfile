# syntax=docker/dockerfile:1

# Global default so both BuildKit multi-arch builds and the legacy Docker
# builder resolve BUILDPLATFORM cleanly.
ARG BUILDPLATFORM=linux/amd64

# Stage 1: build the static React single-page app.
FROM --platform=$BUILDPLATFORM node:26-slim@sha256:0266f6c9d930c7e62881a56f737231ea23fc02b0e96703da0784a09032f71389 AS web-builder
WORKDIR /src

RUN npm install -g pnpm@12.16.1

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml tsconfig.base.json ./
COPY packages/grid/package.json packages/grid/tsconfig.json ./packages/grid/
COPY web/package.json web/tsconfig.json ./web/
RUN pnpm install --frozen-lockfile --ignore-scripts

COPY api/openapi.json ./api/openapi.json
COPY openapi-ts.config.ts ./
COPY packages/grid ./packages/grid
COPY web ./web
RUN pnpm gen:api && pnpm -r build

# Stage 2: compile the static Go server with the built web app embedded.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS go-builder
WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH=
ARG TARGETVARIANT=
ARG VERSION=0.0.0-dev

COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
COPY --from=web-builder /src/web/dist ./internal/webui/dist
COPY scripts/compress-web.sh /tmp/compress-web.sh
RUN sh /tmp/compress-web.sh ./internal/webui/dist

RUN ARCH="${TARGETARCH:-$(go env GOARCH)}" && \
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${ARCH} GOARM=${TARGETVARIANT#v} \
    go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/deskdb ./cmd/deskdb && \
    mkdir -p /out/data

# Stage 3 (target "aio"): app and PostgreSQL 19 in one container, for home labs.
# Build it with `--target aio`. The default target below is the app-only image.
# No RUN instructions here, so a multi-arch build needs no emulation.
FROM postgres:19-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f AS aio
COPY --from=go-builder /out/deskdb /usr/local/bin/deskdb.real
# `deskdb` is a small wrapper that gives `docker exec <container> deskdb <cmd>` the secret key
# file, unless the operator set DESKDB_SECRET_KEY (the two settings exclude each other).
COPY --chmod=0755 deploy/aio-deskdb.sh /usr/local/bin/deskdb
COPY --chmod=0755 deploy/aio-entrypoint.sh /usr/local/bin/deskdb-aio
# One data volume: /data/pg (cluster), /data/files (attachments), /data/secret.key.
COPY --from=go-builder --chown=70:70 /out/data /data

# These are fixed so that `docker exec <container> deskdb setup` sees the same settings as the
# entrypoint. The database URL points at the private Unix socket. DESKDB_SECRET_KEY_FILE is NOT
# set here: the wrapper defaults it, so that a DESKDB_SECRET_KEY given with -e does not clash.
ENV DESKDB_ENV=production \
    DESKDB_ADDR=0.0.0.0:8080 \
    DESKDB_PROFILE=pi \
    DESKDB_DATA_DIR=/data/files \
    DESKDB_DATABASE_URL="postgres://deskdb@/deskdb?host=/run/postgresql&sslmode=disable" \
    PGDATA=/data/pg

EXPOSE 8080
VOLUME ["/data"]

# 70 is the postgres user of the official image; PostgreSQL refuses to run as root.
USER 70:70

HEALTHCHECK --interval=15s --timeout=3s --start-period=60s --retries=3 \
    CMD ["/usr/local/bin/deskdb", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/deskdb-aio"]

# Stage 4 (default target): minimal, non-root runtime image with read-only rootfs compatibility.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime
COPY --from=go-builder /out/deskdb /deskdb
# The data directory must exist and belong to the runtime user: Docker copies the ownership of
# the image's mount point into a new named volume, and a root-owned /data would make /readyz fail.
COPY --from=go-builder --chown=65532:65532 /out/data /data

ENV DESKDB_ADDR=0.0.0.0:8080 \
    DESKDB_DATA_DIR=/data

EXPOSE 8080
VOLUME ["/data"]

USER 65532:65532

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/deskdb", "healthcheck"]

ENTRYPOINT ["/deskdb"]
CMD ["serve"]
