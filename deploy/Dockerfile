# syntax=docker/dockerfile:1

# Global default so both BuildKit multi-arch builds and the legacy Docker
# builder resolve BUILDPLATFORM cleanly.
ARG BUILDPLATFORM=linux/amd64

# Stage 1: build the static React single-page app.
FROM --platform=$BUILDPLATFORM node:26-slim@sha256:0266f6c9d930c7e62881a56f737231ea23fc02b0e96703da0784a09032f71389 AS web-builder
WORKDIR /src

# pnpm comes from deploy/pnpm, whose package-lock.json pins it by hash. Keep its version in step
# with packageManager in package.json. No install scripts run for pnpm itself.
COPY deploy/pnpm/package.json deploy/pnpm/package-lock.json /opt/pnpm/
RUN npm ci --prefix /opt/pnpm --ignore-scripts --no-audit --no-fund \
    && ln -s /opt/pnpm/node_modules/.bin/pnpm /usr/local/bin/pnpm

COPY package.json pnpm-lock.yaml pnpm-workspace.yaml .pnpmfile.cjs tsconfig.base.json ./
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

# Stage 2b (M7-D06): pgvector, built from its release against the PostgreSQL of the image it goes
# into, for search by meaning (docs/OPERATIONS.md, "PostgreSQL extensions"). The pgvector project
# publishes images on Debian only, so on Alpine it is built here. It runs on the target platform
# (QEMU for the foreign architecture in release.yml, like the pgclient stage below), which makes
# amd64, arm64 and armv7 builds all use the same recipe.
#
# Pinned by tag and by commit: the build stops when the tag points at another commit. The commit is
# the first seven characters at least; to pin more, paste the full id. To update: take the new tag
# and its commit from https://github.com/pgvector/pgvector/releases and change both ARGs (the
# minimum version DeskDB accepts is internal/pgext MinVectorVersion, 0.8.0).
#   OPTFLAGS="" keeps the compiler from tuning for the build machine's CPU (-march=native), which
#   would make a binary that fails with "illegal instruction" on another one; with_llvm=no skips
#   the optional JIT bitcode, which needs clang.
# The control file is marked trusted: the owner role (no superuser) can then create the extension,
# which is what makes the all-in-one image and the image of `postgres-pgvector` below need no
# manual step. The container is the single-purpose sandbox of one DeskDB, which is the case for
# which PostgreSQL has trusted extensions; pgvector's install script runs no code of its own.
FROM postgres:19-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f AS pgvector
ARG PGVECTOR_VERSION=0.8.7
ARG PGVECTOR_COMMIT=f37c13f
RUN set -eu; \
    apk add --no-cache --virtual .pgvector-build build-base git; \
    git clone --quiet --branch "v${PGVECTOR_VERSION}" --depth 1 https://github.com/pgvector/pgvector.git /src; \
    cd /src; \
    head="$(git rev-parse HEAD)"; \
    case "$head" in "${PGVECTOR_COMMIT}"*) ;; *) echo "pgvector v${PGVECTOR_VERSION} is commit $head, expected ${PGVECTOR_COMMIT}" >&2; exit 1 ;; esac; \
    make OPTFLAGS="" with_llvm=no; \
    make install DESTDIR=/out with_llvm=no; \
    sed -i 's/^relocatable = true$/relocatable = true\ntrusted = true/' /out/usr/local/share/postgresql/extension/vector.control; \
    grep -q '^trusted = true$' /out/usr/local/share/postgresql/extension/vector.control; \
    test -f /out/usr/local/lib/postgresql/vector.so; \
    install -D -m 0644 LICENSE /out/usr/share/licenses/pgvector/LICENSE

# Stage 2c (target "postgres-pgvector"): the official PostgreSQL 19 Alpine image with pgvector, for
# deploy/compose.yml. Same user (uid 70), same data layout, so an existing database volume works
# unchanged. Build it with `docker build -f deploy/Dockerfile --target postgres-pgvector -t
# deskdb-postgres:19 .` and set `image: deskdb-postgres:19` on the postgres service.
FROM postgres:19-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f AS postgres-pgvector
COPY --from=pgvector /out/ /

# Stage 3 (target "aio"): app and PostgreSQL 19 in one container, for home labs.
# Build it with `--target aio`. The default target below is the app-only image.
# No RUN instructions here (the pgvector stage above has them), so this stage itself needs no emulation.
FROM postgres:19-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f AS aio
COPY --from=go-builder /out/deskdb /usr/local/bin/deskdb.real
# M7-D06: pgvector (search by meaning). DeskDB creates it in its own schema at the first start.
COPY --from=pgvector /out/ /
# `deskdb` is a small wrapper that gives `docker exec <container> deskdb <cmd>` the secret key
# file, unless the operator set DESKDB_SECRET_KEY (the two settings exclude each other).
COPY --chmod=0755 deploy/aio-deskdb.sh /usr/local/bin/deskdb
COPY --chmod=0755 deploy/aio-entrypoint.sh /usr/local/bin/deskdb-aio
# M5-S12: the archive and restore scripts of point-in-time recovery, at the same path as in compose.
COPY --chmod=0755 deploy/postgres-scripts/ /deskdb/
# One data volume: /data/pg (cluster), /data/files (attachments), /data/secret.key. A new volume
# takes this owner, uid 70, so that the single-user mode (--user 70:70) can start on it; started as
# root, the entrypoint gives /data to root and each user its part.
COPY --from=go-builder --chown=70:70 /out/data /data
# The app's user: uid 65532 in the postgres group (70), which lets it use PostgreSQL's socket and
# the WAL spool. It has no home, no shell and no password.
RUN echo 'deskdb:x:65532:70:deskdb:/nonexistent:/sbin/nologin' >>/etc/passwd

# These are fixed so that `docker exec <container> deskdb setup` sees the same settings as the
# entrypoint. The database URLs are not set here: they carry the passwords of the database roles,
# which the entrypoint creates on first start in /data/roles.env, and the wrapper reads them from
# there. DESKDB_SECRET_KEY_FILE is NOT
# set here: the wrapper defaults it, so that a DESKDB_SECRET_KEY given with -e does not clash.
ENV DESKDB_ENV=production \
    DESKDB_ADDR=0.0.0.0:8080 \
    DESKDB_PROFILE=pi \
    DESKDB_DATA_DIR=/data/files \
    PGDATA=/data/pg

# 8443 is the built-in HTTPS listener (DESKDB_TLS, M5-S16); nothing listens there unless it is on.
EXPOSE 8080
EXPOSE 8443
VOLUME ["/data"]

# No USER: the entrypoint starts as root, prepares /data and runs PostgreSQL as uid 70 and DeskDB
# as uid 65532 (gosu, which the postgres image carries). It needs the capabilities CHOWN,
# DAC_OVERRIDE, FOWNER, KILL, SETGID and SETUID (compose.aio.yml); its children get none. Started
# with --user 70:70 instead, everything runs as that user.

HEALTHCHECK --interval=15s --timeout=3s --start-period=60s --retries=3 \
    CMD ["/usr/local/bin/deskdb", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/deskdb-aio"]

# Stage 4: the PostgreSQL client programs for the app image. Backups run `pg_dump` and
# `pg_restore` (docs/BACKUP.md), so the runtime image carries them. They come from the same
# postgres:19-alpine image the all-in-one image is built on, so their major version equals the
# server's, which pg_dump requires to be at least the server's. The shared libraries are not listed
# by hand: `ldd` names every library the programs load (libpq and its dependencies: OpenSSL,
# Kerberos, LDAP, SASL, zstd, lz4, zlib) and exactly those are copied, at the same paths. The musl
# loader and C library come from the runtime image's own Alpine. libpq's optional OAuth plug-in
# (libpq-oauth.so, loaded only for OAuth logins) is not copied. M5-S12: pg_basebackup,
# pg_verifybackup and pg_waldump take and check the base backups of point-in-time recovery.
#
# The RUN steps run on the target platform, so a multi-arch build needs QEMU (release.yml has it).
# The last lines prove the copy is complete by running both programs in a root that holds nothing
# else but the C library, which is added for that check only and removed again.
FROM postgres:19-alpine@sha256:cac45fb483caee3668946088a1c0532db89d5285c28dbfeac889b4068296e06f AS pgclient
# The Alpine release of this stage and of the runtime stage below must be the same, because the
# libraries are linked against that release's musl. Bump both digests together; this check fails
# the build when they drift apart.
ARG ALPINE_RELEASE=3.24.4
# Take the security fixes the Alpine release has shipped since the digest was pinned, so the
# copied libraries (OpenSSL above all) are current.
RUN apk upgrade --no-cache
RUN set -eu; \
    test "$(cat /etc/alpine-release)" = "$ALPINE_RELEASE" || { echo "postgres:19-alpine is on Alpine $(cat /etc/alpine-release), not $ALPINE_RELEASE: update the alpine image of the runtime stage" >&2; exit 1; }; \
    : > /tmp/libs; \
    for bin in /usr/local/bin/pg_dump /usr/local/bin/pg_restore \
        /usr/local/bin/pg_basebackup /usr/local/bin/pg_verifybackup /usr/local/bin/pg_waldump; do \
        ldd "$bin" > /tmp/ldd.out; \
        ! grep -q 'not found' /tmp/ldd.out || { cat /tmp/ldd.out >&2; exit 1; }; \
        install -D -m 0755 "$bin" "/pgclient$bin"; \
        awk '$2 == "=>" && $3 ~ "^/" { print $3 }' /tmp/ldd.out >> /tmp/libs; \
    done; \
    sort -u -o /tmp/libs /tmp/libs; \
    while read -r lib; do \
        case "$lib" in /lib/ld-musl-*|/lib/libc.musl-*) continue ;; esac; \
        install -D -m 0755 "$lib" "/pgclient$lib"; \
    done < /tmp/libs; \
    echo "libraries copied:"; cat /tmp/libs; \
    mkdir -p /pgclient/lib; \
    cp -L /lib/ld-musl-* /pgclient/lib/; \
    chroot /pgclient /usr/local/bin/pg_dump --version; \
    chroot /pgclient /usr/local/bin/pg_restore --version; \
    chroot /pgclient /usr/local/bin/pg_basebackup --version; \
    chroot /pgclient /usr/local/bin/pg_verifybackup --version; \
    chroot /pgclient /usr/local/bin/pg_waldump --version; \
    rm -r /pgclient/lib; \
    mkdir -p /pgclient/etc; \
    printf 'root:x:0:0:root:/root:/sbin/nologin\ndeskdb:x:65532:65532:deskdb:/nonexistent:/sbin/nologin\n' > /pgclient/etc/passwd; \
    printf 'root:x:0:\ndeskdb:x:65532:\n' > /pgclient/etc/group

# Stage 5 (default target): non-root runtime image with read-only rootfs compatibility.
# Alpine, pinned by digest, in the same release as the postgres:19-alpine image above (the check
# in that stage fails the build when they differ). It is no longer distroless: pg_dump and
# pg_restore need the C library and a few shared libraries. It still runs as 65532, with nothing
# writable but /data. The user entry for 65532 is there because libpq looks the user name up when
# the connection URL names none, as distroless's nonroot user allowed.
FROM alpine:3.24.4@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf AS runtime
# Security fixes released for this Alpine release since the digest was pinned (busybox, OpenSSL).
# The image scan in CI fails on fixable HIGH and CRITICAL findings.
RUN apk upgrade --no-cache
COPY --from=pgclient /pgclient/ /
COPY --from=go-builder /out/deskdb /deskdb
# The data directory must exist and belong to the runtime user: Docker copies the ownership of
# the image's mount point into a new named volume, and a root-owned /data would make /readyz fail.
COPY --from=go-builder --chown=65532:65532 /out/data /data

ENV DESKDB_ADDR=0.0.0.0:8080 \
    DESKDB_DATA_DIR=/data

# 8443 is the built-in HTTPS listener (DESKDB_TLS, M5-S16); nothing listens there unless it is on.
EXPOSE 8080
EXPOSE 8443
VOLUME ["/data"]

USER 65532:65532

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/deskdb", "healthcheck"]

ENTRYPOINT ["/deskdb"]
CMD ["serve"]
