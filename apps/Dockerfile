# The image of one building block, from the root of the repository:
#
#   docker build -f apps/Dockerfile --build-arg BLOCK=sample -t nexus-sample .

FROM golang:1.26-alpine AS build
ENV GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=linux
ARG BLOCK
WORKDIR /src
COPY backend/ backend/
COPY apps/${BLOCK}/ apps/${BLOCK}/
RUN cd "apps/${BLOCK}" && go build -trimpath -ldflags="-w -s" -o /out/block .

FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata && addgroup -S app && adduser -S -G app app
ENV TZ=UTC PORT=8080
COPY --from=build /out/block /app/block
USER app
EXPOSE 8080
HEALTHCHECK --interval=10s --timeout=5s --retries=5 CMD wget -qO- http://127.0.0.1:8080/ready >/dev/null || exit 1
ENTRYPOINT ["/app/block"]
