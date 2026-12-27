# ==========================
# Builder
# ==========================
FROM docker.io/library/golang:1.27.5-alpine3.25@sha256:bb0124fdd77229d64a02467c0767f5b4f5909e3a16698c50044e5c9c972eddc5 AS builder

WORKDIR /app

RUN apk add --no-cache git

COPY go.mod go.sum ./

RUN go mod download

COPY . .

RUN CGO_ENABLED=0 \
    GOOS=linux \
    GOARCH=amd64 \
    go build \
    -trimpath \
    -ldflags="-s -w" \
    -o server \
    ./cmd

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath -ldflags="-s -w" \
    -o reissue-legacy-qr ./cmd/reissue-legacy-qr

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath -ldflags="-s -w" \
    -o reservation-worker ./cmd/worker

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath -ldflags="-s -w" \
    -o email-worker ./cmd/email-worker

# ==========================
# Runtime
# ==========================
FROM docker.io/library/alpine:3.25.1@sha256:4982316723c1242097cdb63f1362899011d8f95168da8a619a774453b7d9e1c1

RUN apk add --no-cache \
    ca-certificates \
    tzdata \
    netcat-openbsd

RUN addgroup -S osmi && adduser -S osmi -G osmi

WORKDIR /app

COPY --from=builder /app/server .
COPY --from=builder /app/reissue-legacy-qr .
COPY --from=builder /app/reservation-worker .
COPY --from=builder /app/email-worker .

USER osmi

EXPOSE 50051

HEALTHCHECK \
    --interval=30s \
    --timeout=5s \
    --start-period=10s \
    --retries=3 \
    CMD nc -z localhost 50051 || exit 1

CMD ["./server"]
