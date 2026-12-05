# syntax=docker/dockerfile:1

# ---- Stage 1: build ----
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder

WORKDIR /src

# BuildKit injects the target platform during multi-platform builds. The
# defaults keep a plain `docker build` working on the native platform.
ARG TARGETOS=linux
ARG TARGETARCH=amd64

# CGO off -> fully static binary that runs on an empty base image.
ENV CGO_ENABLED=0

# Copy dependency manifests first so this layer is cached until go.mod/go.sum
# change. Source edits then only invalidate the build step, not the download.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# GOOS/GOARCH           target the requested platform, not the build machine
# -trimpath             remove local filesystem paths from the binary
# -buildvcs=false       do not stamp VCS info (the build context has no .git)
# -s -w                 strip symbol table and DWARF debug info
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
      -trimpath \
      -buildvcs=false \
      -ldflags="-s -w" \
      -o /out/server \
      ./cmd/server

# ---- Stage 2: runtime ----
# distroless/static: glibc-free, ships CA certs + tzdata + a nonroot user,
# no shell or package manager. Much smaller attack surface than alpine.
FROM gcr.io/distroless/static-debian12:nonroot

WORKDIR /app

COPY --from=builder --chown=nonroot:nonroot /out/server /app/server
COPY --chown=nonroot:nonroot etc/conf.yaml /app/etc/conf.yaml

# CONFIG_PATH replaces the source-tree lookup (runtime.Caller) used in dev.
ENV CONFIG_PATH=/app/etc \
    SERVER_HTTP_ADDRESS=0.0.0.0 \
    SERVER_HTTP_PORT=8080

USER nonroot:nonroot

EXPOSE 8080

ENTRYPOINT ["/app/server"]
