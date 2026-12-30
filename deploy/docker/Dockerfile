# The explorer (`workbench serve`) with the tools it runs: ffmpeg, ffprobe,
# blackbox_decode, and an embedded minimal Ductile queue (internal loopback only).
# Build from the repository root:
#
#   docker build -f deploy/docker/Dockerfile -t fpv-workbench .
#
# The image holds no config, data or secrets. They are mounted when it runs
# (deploy/docker/compose.yaml, docs/unraid.md).

# The Go version is go.mod's. A newer go.mod fails this build until it is raised.
FROM golang:1.26.12-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
ARG VERSION=container-dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/workbench ./cmd/workbench

# Minimal embedded Ductile v1.1.0 binary (pure Go, CGO_ENABLED=0).
FROM golang:1.26.12-trixie AS ductile
ARG DUCTILE_COMMIT=706aaa4d7f6251124be1fbb2c647277d7d4f0546
WORKDIR /src/ductile
RUN git init -q .     && git fetch -q --depth 1 https://github.com/mattjoyce/ductile.git "$DUCTILE_COMMIT"     && git checkout -q FETCH_HEAD     && test "$(git rev-parse HEAD)" = "$DUCTILE_COMMIT"     && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=v1.1.0" -o /out/ductile ./cmd/ductile

# Betaflight's blackbox-tools at the commit the Mac and the ThinkPad use
# (docs/ARCHITECTURE.md, "Tool versions"). A blackbox cache key holds a digest of
# this binary, so it is built to come out the same every time: its build date is
# the commit's (SOURCE_DATE_EPOCH), and it is compiled in a fixed folder.
FROM debian:trixie-slim AS decoder
ARG BLACKBOX_COMMIT=49e18cac31e657f9bdb1ecccc32bd401803f66f6
RUN apt-get update     && apt-get install -y --no-install-recommends ca-certificates gcc git libc6-dev make
WORKDIR /src/blackbox-tools
RUN git init -q .     && git fetch -q --depth 1 https://github.com/betaflight/blackbox-tools "$BLACKBOX_COMMIT"     && git checkout -q FETCH_HEAD     && test "$(git rev-parse HEAD)" = "$BLACKBOX_COMMIT"     && SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)" make obj/blackbox_decode     && mkdir /out     && cp obj/blackbox_decode LICENSE /out/     && git archive --format=tar.gz -o /out/source.tar.gz HEAD LICENSE Makefile src

FROM debian:trixie-slim
LABEL org.opencontainers.image.source="https://github.com/mattjoyce/fpv-workbench"       org.opencontainers.image.description="fpv-workbench explorer, Cleaner Studio, and embedded Ductile queue"
RUN apt-get update     && apt-get install -y --no-install-recommends ca-certificates ffmpeg     && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/workbench /usr/local/bin/workbench
COPY --from=ductile /out/ductile /usr/local/bin/ductile
COPY --from=decoder /out/blackbox_decode /usr/local/bin/blackbox_decode
COPY deploy/docker/ductile /etc/ductile
COPY deploy/docker/entrypoint.sh /usr/local/bin/workbench-entrypoint.sh
RUN chmod 0755 /usr/local/bin/workbench-entrypoint.sh /etc/ductile/plugins/workbench/run.sh
# The decoder is GPL-3.0, so its licence and source travel with the binary.
COPY --from=decoder /out/LICENSE /out/source.tar.gz /usr/share/doc/blackbox-tools/
COPY LICENSE NOTICE /usr/share/doc/fpv-workbench/
# So `docker exec <container> workbench extract <session>` needs no --config.
ENV FPV_WORKBENCH_CONFIG=/config/config.yaml HOME=/tmp
# 99:100 is Unraid's nobody:users, which owns what the shares' users write.
USER 99:100
EXPOSE 8810
ENTRYPOINT ["/usr/local/bin/workbench-entrypoint.sh"]
CMD ["serve"]
