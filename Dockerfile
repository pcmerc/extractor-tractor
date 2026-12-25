# Two images come from this file:
#   web     the web application; needs an engine to send songs to
#   engine  the separation engine, with ffmpeg, PyTorch and all models inside
# Both run without root rights and work with a read-only file system.

# What the engine's PyTorch is built for: cpu, which works everywhere, cuda for
# NVIDIA GPUs, rocm for AMD or xpu for Intel. Those three are several GB larger.
ARG TORCH=cpu

FROM --platform=$BUILDPLATFORM golang:1.27-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/extractor-tractor ./cmd/extractor-tractor \
    && scripts/licenses.sh /out/licenses
# New volumes take over the ownership of these folders.
RUN mkdir /out/data /out/token /out/work

FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5 AS web
LABEL org.opencontainers.image.source=https://github.com/pcmerc/extractor-tractor \
      org.opencontainers.image.description="Splits songs into separate instrument tracks: web application"
COPY --from=build /out/extractor-tractor /usr/local/bin/
COPY --from=build /out/licenses /licenses
COPY --from=build --chown=65532:65532 /out/data /data
COPY --from=build --chown=65532:65532 /out/token /token
ENV EXTRACTOR_HOME=/data
USER 65532:65532
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=20s --start-interval=2s CMD ["extractor-tractor", "health"]
ENTRYPOINT ["extractor-tractor"]
CMD ["serve", "-addr=0.0.0.0:8080"]

FROM python:3.13-slim-trixie@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f AS system-cpu
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg && rm -rf /var/lib/apt/lists/*
FROM system-cpu AS system-cuda
FROM system-cpu AS system-rocm

# Intel's build needs the user part of the driver from the system. Debian doesn't have it.
FROM ubuntu:26.04@sha256:a8417def3fc37c2d8cf513fe69ef871d415a45a27847779fae461c5047710edd AS system-xpu
RUN apt-get update && apt-get install -y --no-install-recommends ffmpeg python3-venv libze1 libze-intel-gpu1 \
    && rm -rf /var/lib/apt/lists/*

FROM system-$TORCH AS engine
LABEL org.opencontainers.image.source=https://github.com/pcmerc/extractor-tractor \
      org.opencontainers.image.description="Splits songs into separate instrument tracks: AI engine"
COPY --from=build /out/extractor-tractor /usr/local/bin/
COPY --from=build /out/licenses /licenses
COPY --from=build --chown=65532:65532 /out/token /token
COPY --from=build --chown=65532:65532 /out/work /work
ENV EXTRACTOR_HOME=/opt
ARG TORCH
# Radeon cards and Ryzen processors. Each chip adds up to half a GB.
ARG AMD_CHIPS=gfx1030,gfx1100,gfx1101,gfx1102,gfx1103,gfx1150,gfx1151,gfx1200,gfx1201,gfx1250
RUN case "$TORCH" in \
        cuda) set -- -gpu nvidia ;; \
        rocm) set -- -gpu amd -amd-chips "$AMD_CHIPS" ;; \
        xpu) set -- -gpu intel ;; \
        *) set -- -gpu none ;; \
    esac; extractor-tractor setup -models all "$@"
USER 65532:65532
EXPOSE 9443
HEALTHCHECK --interval=30s --timeout=6s --start-period=30s --start-interval=2s CMD ["extractor-tractor", "health", "http://127.0.0.1:9443/healthz"]
ENTRYPOINT ["extractor-tractor"]
CMD ["engine", "-addr=0.0.0.0:9443", "-token-file=/token/engine", "-work-dir=/work"]
