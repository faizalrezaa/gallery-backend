FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download && go mod verify
COPY cmd/ ./cmd/
COPY internal/ ./internal/
# The WebP encoder compiles bundled C sources and links against glibc.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=1 go build -mod=readonly -trimpath -ldflags="-s -w" -o /out/ ./cmd/server ./cmd/healthcheck && \
    install -d -m 0700 /out/data/photos
COPY migrations/ /out/migrations/
RUN chmod 0555 /out/migrations && chmod 0444 /out/migrations/*.sql

FROM gcr.io/distroless/base-nossl-debian13:nonroot@sha256:a6d287ece9070d33e24682f426e24c95f3ee30ca5a5ffc0826d6be87aba0441b
WORKDIR /app
COPY --from=build /out/server /out/healthcheck ./
COPY --from=build /out/migrations/ ./migrations/
COPY --from=build --chown=65532:65532 /out/data/ /data/
ENV APP_ENV=production LISTEN_HOST=0.0.0.0 PORT=8080 \
    MIGRATIONS_PATH=/app/migrations STORAGE_LOCAL_PATH=/data/photos \
    STORAGE_S3_DIRECT_UPLOADS=false
USER 65532:65532
EXPOSE 8080
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=3 CMD ["/app/healthcheck"]
ENTRYPOINT ["/app/server"]
