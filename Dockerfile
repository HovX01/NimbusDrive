# syntax=docker/dockerfile:1
FROM golang:1.27-alpine AS build
WORKDIR /src
RUN apk add --no-cache git ca-certificates
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /nimbus ./cmd/nimbus

FROM node:24-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY web/ .
RUN npm run build

FROM alpine:3.25 AS runtime
RUN apk upgrade --no-cache \
  && apk add --no-cache 'busybox>=1.38.0-r13' ca-certificates wget ffmpeg python3 py3-pip \
  && python3 -m pip install --no-cache-dir --break-system-packages --upgrade yt-dlp
WORKDIR /app
COPY --from=build /nimbus /app/nimbus
COPY --from=web /web/dist /app/web
COPY docs /app/docs
ENV DATA_DIR=/data
ENV WEB_DIR=/app/web
ENV PORT=8080
EXPOSE 8080 9091 9092
HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${PORT}/health" >/dev/null || exit 1
VOLUME ["/data"]
ENTRYPOINT ["/app/nimbus"]
