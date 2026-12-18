# Build the embedded web SPA with Bun, then compile the Go binaries.
FROM oven/bun:1.4.5 AS web

WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN mkdir -p /src/internal/webui && bun run build

FROM golang:1.27.5 AS build

WORKDIR /src
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=web /src/internal/webui/dist ./internal/webui/dist

RUN go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/corvod ./cmd/corvod && \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/corvo ./cmd/corvo && \
    go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/corvo-mcp ./cmd/corvo-mcp && \
    mkdir -p /out/backups && chmod 0700 /out/backups

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/corvod /usr/local/bin/corvod
COPY --from=build /out/corvo /usr/local/bin/corvo
COPY --from=build /out/corvo-mcp /usr/local/bin/corvo-mcp
# Persistent backup destination owned by the distroless nonroot UID (65532).
COPY --from=build --chown=65532:65532 /out/backups/ /backups/

ENV CORVO_URL=http://127.0.0.1:8080
USER nonroot:nonroot
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
  CMD ["/usr/local/bin/corvo", "ready"]

ENTRYPOINT ["/usr/local/bin/corvod"]
