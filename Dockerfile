# syntax=docker/dockerfile:1.7

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=none
ARG DATE=unknown

WORKDIR /src

COPY go.mod ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" \
    -o /out/lexmark-airprint-bridge \
    ./cmd/bridge

FROM gcr.io/distroless/static-debian12:nonroot AS runtime

LABEL org.opencontainers.image.title="lexmark-airprint-bridge" \
      org.opencontainers.image.description="Pure-Go AirPrint bridge for Lexmark CX517de and compatible network printers" \
      org.opencontainers.image.licenses="MIT"

WORKDIR /app

COPY --from=builder /out/lexmark-airprint-bridge /app/lexmark-airprint-bridge

VOLUME ["/data"]

# Default ports (with network_mode: host, mDNS uses UDP 5353 directly)
# 8631 = IPP/AirPrint server (non-root friendly)
# 8080 = Web UI, REST API, /healthz, /readyz, /metrics
EXPOSE 8631 8080

ENV DATA_DIR=/data \
    IPP_PORT=8631 \
    HTTP_PORT=8080 \
    LOG_FORMAT=json \
    LOG_LEVEL=info

USER nonroot:nonroot

ENTRYPOINT ["/app/lexmark-airprint-bridge"]
