# One image for a deployment: the Go API, which also serves the React shell
# (WEB_DIR), and the commands an operator runs beside it.
#
#   docker build --build-arg VERSION=1.197.0 -t nexus-govstack .
#
# The production host has Docker and nothing else, so migrate and bootstrap
# are in the image: `docker compose run --rm backend /app/bootstrap -email …`.

FROM node:24-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.26-alpine AS api
# go.mod names a patch toolchain; let the image fetch it rather than refuse.
ENV GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=linux
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
# The version manifests are checked against (config.PlatformVersion). It must
# be semver; the default is the one the source carries.
ARG VERSION=
RUN set -eu; \
    ld="-w -s"; \
    if [ -n "$VERSION" ]; then ld="$ld -X github.com/gerege-systems/nexus-govstack/backend/internal/platform/config.PlatformVersion=$VERSION"; fi; \
    go build -trimpath -ldflags="$ld" -o /out/api ./cmd/api; \
    for c in migrate bootstrap oidc-signing-key; do go build -trimpath -ldflags="-w -s" -o /out/$c ./cmd/$c; done

FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S app && adduser -S -G app app \
 && mkdir -p /var/lib/nexus && chown app:app /var/lib/nexus
ENV TZ=UTC \
    PORT=8080 \
    WEB_DIR=/app/web \
    MIGRATIONS_DIR=/app/db/migrations \
    APP_CATALOG_PATH=/app/catalog/apps.json \
    CATALOG_CACHE_PATH=/var/lib/nexus/catalog.cache.json
WORKDIR /app
COPY --from=api /out/ /app/
COPY backend/db/migrations/ /app/db/migrations/
COPY catalog/ /app/catalog/
COPY --from=web /web/dist/ /app/web/
USER app
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=5s --retries=5 CMD wget -qO- http://127.0.0.1:8080/health >/dev/null || exit 1
CMD ["/app/api"]
