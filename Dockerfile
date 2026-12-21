# syntax=docker/dockerfile:1

ARG GO_VERSION=1.25

FROM golang:${GO_VERSION}-bookworm AS builder

# sqlite-vec-go-bindings/cgo includes <sqlite3.h> at compile time.
RUN apt-get update \
    && apt-get install -y --no-install-recommends libsqlite3-dev \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /src

# Download dependencies first for better layer caching.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown

RUN CGO_ENABLED=1 \
    go build \
      -tags sqlite_fts5 \
      -trimpath \
      -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE}" \
      -o /out/folio \
      ./cmd/folio

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 65532 --system folio \
    && useradd --uid 65532 --gid 65532 --system --create-home --home-dir /home/folio --shell /bin/sh folio \
    && mkdir -p /data /etc/folio \
    && chown -R 65532:65532 /data /etc/folio /home/folio

COPY --from=builder /out/folio /usr/local/bin/folio

LABEL org.opencontainers.image.title="Folio" \
      org.opencontainers.image.description="Portable cross-LLM Project memory MCP server built on Cortex" \
      org.opencontainers.image.source="https://github.com/petal-labs/folio" \
      org.opencontainers.image.licenses="MIT"

ENV HOME=/home/folio \
    FOLIO_DATA_DIR=/data

USER 65532:65532
WORKDIR /home/folio

EXPOSE 9820

ENTRYPOINT ["/usr/local/bin/folio"]
CMD ["serve", "--host", "0.0.0.0", "--port", "9820"]
