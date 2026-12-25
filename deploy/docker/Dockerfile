# syntax=docker/dockerfile:1.7
# Multi-stage production Dockerfile supporting all 9 Grain services:
#   docker build -f deploy/docker/Dockerfile --build-arg SERVICE=game -t grain-game:latest .
# Supported SERVICE values: auth | gate | game | world | housing | social | match | trade | admin

ARG GO_VERSION=1.27
ARG NODE_VERSION=22

# Stage 1: Build embedded Vue 3 Admin SPA (only populated when SERVICE=admin, skipped cheaply otherwise).
FROM node:${NODE_VERSION}-alpine AS ui-builder
ARG SERVICE=game
WORKDIR /src
COPY web/admin/package.json web/admin/package-lock.json ./web/admin/
COPY apps/admin/internal/ui/dist ./apps/admin/internal/ui/dist
RUN if [ "${SERVICE}" = "admin" ]; then \
      cd /src/web/admin && npm ci; \
    fi
COPY web/admin ./web/admin
RUN if [ "${SERVICE}" = "admin" ]; then \
      cd /src/web/admin && npm run build; \
    fi

# Stage 2: Build stripped static Go binary for the selected service.
FROM golang:${GO_VERSION}-alpine AS go-builder
ARG SERVICE=game
ARG VERSION=0.0.1
ARG COMMIT_SHA=unknown
ARG BUILD_TIME=unknown
WORKDIR /src
RUN apk add --no-cache ca-certificates tzdata
COPY go.mod go.sum ./
RUN go mod download
COPY apps ./apps
COPY proto ./proto
COPY version ./version
COPY --from=ui-builder /src/apps/admin/internal/ui/dist ./apps/admin/internal/ui/dist
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X 'grain_game/version.BuildTime=${BUILD_TIME}' -X 'grain_game/version.CommitID=${COMMIT_SHA}'" \
    -o /out/service "./apps/${SERVICE}/cmd"

# Stage 3: Minimal non-root runtime image with CA certificates, timezone data, configs, and Excel tables.
FROM alpine:3.21 AS runtime
ARG SERVICE=game
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -g 10001 -S grain \
 && adduser -u 10001 -S -G grain -H grain

WORKDIR /app
COPY --from=go-builder /out/service /app/service
COPY config/base.toml config/release.toml /app/config/
COPY table /app/table

RUN mkdir -p /app/logs /tmp/grain && chown -R grain:grain /app /tmp/grain
USER 10001:10001

ENV GRAIN_SERVICE=${SERVICE} \
    GRAIN_LOG_OUTPUT=stdout \
    GRAIN_LOG_FORMAT=json \
    GRAIN_TABLE_DIR=/app/table \
    GRAIN_METRICS_ADDR=:9090 \
    GRAIN_SHUTDOWN_TIMEOUT=30s

EXPOSE 9090
ENTRYPOINT ["/app/service", "-c", "/app/config/base.toml", "-c", "/app/config/release.toml"]
