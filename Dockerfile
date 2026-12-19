# syntax=docker/dockerfile:1.7

ARG GO_VERSION=1.25
ARG DEBIAN_VERSION=trixie

# ---- build the supervisor (always on the build host's arch; cross-compiled) ----
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION}-${DEBIAN_VERSION} AS build
ARG TARGETOS TARGETARCH TARGETVARIANT
ARG VERSION=dev
ARG COMMIT=none
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/root/.cache/go-build \
    GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} CGO_ENABLED=0 \
    go build -trimpath \
      -ldflags "-s -w \
        -X github.com/xerobi/time/internal/version.Version=${VERSION} \
        -X github.com/xerobi/time/internal/version.Commit=${COMMIT}" \
      -o /out/timed ./cmd/timed

# ---- runtime: Debian's chrony (built with NTS, seccomp filter, privilege drop) ----
FROM debian:${DEBIAN_VERSION}-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends chrony ca-certificates tini \
 && rm -rf /var/lib/apt/lists/* /etc/chrony/chrony.conf /etc/chrony/conf.d /etc/chrony/sources.d \
 && install -d -m 0750 -o _chrony -g _chrony /var/lib/chrony

COPY --from=build /out/timed /usr/local/bin/timed

ARG VERSION=dev
LABEL org.opencontainers.image.title="xerobi/time" \
      org.opencontainers.image.description="NTP + NTS (RFC 8915) server on chrony with multi-node NTS key sharing" \
      org.opencontainers.image.source="https://github.com/xerobi/time" \
      org.opencontainers.image.url="https://github.com/xerobi/time" \
      org.opencontainers.image.documentation="https://github.com/xerobi/time#readme" \
      org.opencontainers.image.licenses="MIT" \
      org.opencontainers.image.vendor="Xerobi Labs" \
      org.opencontainers.image.version="${VERSION}"

# NTP (UDP) and NTS key establishment (TCP/TLS 1.3).
EXPOSE 123/udp 4460/tcp
# NTS cookie keys and clock drift survive restarts and upgrades.
VOLUME ["/var/lib/chrony"]

# The supervisor starts as root only to bind port 123, then chronyd drops to the
# unprivileged _chrony user. Run with --cap-drop ALL and add back what README lists.
STOPSIGNAL SIGTERM
HEALTHCHECK --interval=30s --timeout=6s --start-period=90s --retries=3 CMD ["timed", "healthcheck"]
# tini is PID 1: it reaps the short-lived helper processes chronyd leaves behind on restart.
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/timed"]
CMD ["run"]
