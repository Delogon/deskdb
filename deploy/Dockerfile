# syntax=docker/dockerfile:1

# Global default so both BuildKit multi-arch builds and the legacy Docker
# builder resolve BUILDPLATFORM cleanly.
ARG BUILDPLATFORM=linux/amd64

# Stage 1: build the static React single-page app.
FROM --platform=$BUILDPLATFORM node:26-slim AS web-builder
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
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-builder
WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH=
ARG TARGETARM=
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
    CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${ARCH} GOARM=${TARGETARM} \
    go build -trimpath \
    -ldflags "-s -w -X main.version=${VERSION}" \
    -o /out/deskdb ./cmd/deskdb

# Stage 3: minimal, non-root runtime image with read-only rootfs compatibility.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=go-builder /out/deskdb /deskdb

ENV DESKDB_ADDR=0.0.0.0:8080 \
    DESKDB_DATA_DIR=/data

EXPOSE 8080
VOLUME ["/data"]

USER 65532:65532

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/deskdb", "healthcheck"]

ENTRYPOINT ["/deskdb"]
CMD ["serve"]
