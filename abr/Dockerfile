# Toolchain and FFmpeg base mirror deploy/tools.env.
ARG GO_IMAGE=golang:1.27.3-trixie@sha256:fbb7ae40b62ff8afe31662df570d39b4f5052ac32b90dae8e60d7657a20a74f4
ARG ABR_IMAGE=bluenviron/mediamtx:1.21.3-ffmpeg@sha256:208e9f1740a09a5ee63b6308e77ce0d54fce0456462f640e6bd9acfc62ebb5a2

FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
WORKDIR /src/sidecar
COPY sidecar/ ./
ARG TARGETOS TARGETARCH TARGETVARIANT
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOTOOLCHAIN=local GOOS=$TARGETOS GOARCH=$TARGETARCH GOARM=${TARGETVARIANT#v} \
    go build -trimpath -ldflags "-s -w" -o /out/mtx-abr ./cmd/mtx-abr \
 && mkdir -p /out/abr

FROM ${ABR_IMAGE}
COPY --from=build /out/mtx-abr /mtx-abr
COPY --from=build --chown=10002:10002 /out/abr /abr
USER 10002:10002
ENTRYPOINT ["/mtx-abr"]
