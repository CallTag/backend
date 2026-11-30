# syntax=docker/dockerfile:1

ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-alpine AS builder

WORKDIR /src
RUN apk add --no-cache ca-certificates tzdata

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/calltag-backend . \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/seedstaff ./cmd/seedstaff

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata wget \
 && adduser -D -H -u 10001 calltag

WORKDIR /app
COPY --from=builder /out/calltag-backend /app/calltag-backend
COPY --from=builder /out/seedstaff /app/seedstaff

USER calltag
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
  CMD wget -q -O /dev/null http://127.0.0.1:${PORT:-8080}/healthz || exit 1

ENTRYPOINT ["/app/calltag-backend"]

