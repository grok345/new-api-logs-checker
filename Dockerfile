# syntax=docker/dockerfile:1
# Multi-arch friendly: the front-end and Go stages run on the build machine's
# platform and cross-compile (pure Go, no CGO), so arm64 images build fast.

# ---- front-end ----
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json web/.npmrc ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN mkdir -p ../internal/webui/dist && npm run build

# ---- back-end ----
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/webui/dist ./internal/webui/dist
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/checker ./cmd/checker

# ---- runtime: Alpine with bash for `docker exec -it new-api-logs-checker bash` ----
# The server itself runs as the unprivileged user "checker" (uid 65532); the
# entrypoint fixes the ownership of /data and /config and drops privileges.
# /config: settings.json, auth.json, secret.key (back this up)
# /data:   the local SQLite database (live data, no need to back up)
FROM alpine:3.22
RUN apk add --no-cache bash ca-certificates tzdata curl sqlite su-exec \
 && addgroup -S -g 65532 checker \
 && adduser -S -D -H -u 65532 -G checker -h /data -s /bin/bash checker \
 && mkdir -p /data /config \
 && chown checker:checker /data /config
COPY --from=build /out/checker /usr/local/bin/checker
COPY --chmod=0755 deploy/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ENV DATA_DIR=/data CONFIG_DIR=/config LISTEN_ADDR=:8090
WORKDIR /data
VOLUME ["/data", "/config"]
EXPOSE 8090
HEALTHCHECK --interval=60s --timeout=5s --retries=3 CMD ["/usr/local/bin/checker", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/docker-entrypoint.sh"]
