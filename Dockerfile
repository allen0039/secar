# syntax=docker/dockerfile:1.7

FROM golang:1.25-alpine AS build

ARG MGB_VERSION=0.3.18

WORKDIR /src

RUN apk add --no-cache ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 go build \
    -trimpath \
    -ldflags="-s -w -X mgb-light/internal/config.buildVersion=${MGB_VERSION}" \
    -o /out/mgbd \
    ./cmd/mgbd

FROM alpine:3.22

ARG MGB_VERSION=0.3.18

LABEL org.opencontainers.image.title="SECAR" \
      org.opencontainers.image.description="Self-hosted media discovery and delivery service" \
      org.opencontainers.image.version="${MGB_VERSION}" \
      org.opencontainers.image.source="https://github.com/allen0039/secar"

# 7zip covers .7z and .rar extraction; libarchive-tools provides bsdtar as a
# second attempt. ZIP is handled in pure Go and needs neither binary.
RUN apk add --no-cache ca-certificates curl tzdata 7zip libarchive-tools \
    && addgroup -S -g 10001 mgb \
    && adduser -S -D -H -u 10001 -G mgb -h /app -s /sbin/nologin mgb \
    && mkdir -p /app /data /data/tmp \
    && chown -R 10001:10001 /app /data

COPY --from=build /out/mgbd /usr/local/bin/mgbd
COPY --chmod=0755 deploy/healthcheck.sh /usr/local/bin/mgb-healthcheck

ENV MGB_LISTEN=0.0.0.0:8080 \
    MGB_DATA_DIR=/data \
    MGB_LOG_LEVEL=info \
    TZ=Asia/Shanghai

VOLUME ["/data"]
EXPOSE 8080

USER 10001:10001

HEALTHCHECK --interval=15s --timeout=5s --start-period=20s --retries=5 \
    CMD ["/usr/local/bin/mgb-healthcheck"]

ENTRYPOINT ["/usr/local/bin/mgbd"]
CMD ["serve"]
