# syntax=docker/dockerfile:1

# Build stages run on the build host and cross-compile to the target platform,
# so an arm64 host does not produce an amd64 binary (or vice versa).

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine AS builder
WORKDIR /build

# Copy the workspace too: while v2 is unreleased, go.work and .deps supply the
# local modules. After release, a plain go.mod build works without them.
COPY . .

ARG TARGETOS
ARG TARGETARCH

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /build/server ./cmd/api

FROM gcr.io/distroless/static-debian13:nonroot

COPY --from=builder /build/server /server

EXPOSE 8080

USER nonroot:nonroot

ENTRYPOINT ["/server"]
