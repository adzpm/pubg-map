FROM node:26.15.1-alpine AS build

WORKDIR /app

COPY web/package.json web/package-lock.json ./

RUN npm ci

COPY web/index.html web/vite.config.js ./
COPY web/src ./src
COPY web/seo ./seo

# only the small public files go into the build: the 12k-tile tree must not be
# duplicated into dist by vite; tiles are copied straight into the runtime image
COPY web/public/favicon.svg ./public/
COPY web/public/og ./public/og

RUN npm run build

# The static file server: the standard library only, built on the build
# machine's platform and cross-compiled for the target one, so the arm64 image
# needs no emulation for this stage.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.25 AS server
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/pubg-map ./cmd/pubg-map

# The runtime image is distroless: the static binary and the site, no shell, no
# package manager, nothing that needs OS upgrades. Pinned by digest (the
# multi-arch index of the tag) so the image Release pushes is built on the base
# its scan job scanned, even if the tag moves in between; the digest is bumped
# with the dependency updates.
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5

LABEL org.opencontainers.image.title="pubg-map" \
      org.opencontainers.image.description="Interactive PUBG maps — static Vue 3 + Leaflet SPA served by a small Go static file server" \
      org.opencontainers.image.source="https://github.com/adzpm/pubg-map"

COPY --from=server /out/pubg-map /usr/local/bin/pubg-map
COPY --from=build /app/dist /app/web
COPY web/public/assets/tiles /app/web/assets/tiles

ENV LISTEN=:8080 \
    HEALTH_LISTEN=:8081 \
    WEB_DIR=/app/web
# the image's nonroot user; nothing in the image is written to
USER 65532:65532
EXPOSE 8080 8081

# Asks /healthz on the main port (LISTEN), behind the connection cap: Docker
# only reports the status and restarts nothing on it, so it says whether the
# site answers. The chart's liveness probe uses HEALTH_LISTEN instead.
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 CMD ["pubg-map", "healthcheck"]
ENTRYPOINT ["pubg-map"]
