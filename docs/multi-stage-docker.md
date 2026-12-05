# Multi-stage Docker builds

This document explains multi-stage Docker builds from the ground up, then maps
every concept onto the `Dockerfile` in this repository. It merges the earlier
build notes (which described an alpine runtime) with the current distroless
setup, so there is one source of truth for future services.

## Why multi-stage

Building Go needs the compiler, module cache and source (an image in the
hundreds of MB). Running it only needs the compiled binary. A multi-stage
`Dockerfile` uses several `FROM` blocks: early stages build, the last stage is
the image you ship. Everything not explicitly copied with `COPY --from=<stage>`
is discarded.

```text
   build stage (large, throwaway)          runtime stage (small, shipped)
 +---------------------------------+     +----------------------------------+
 | golang image                    |     | distroless / scratch             |
 | compiler, source, module cache  | --> | binary + config + CA certs       |
 | ~800 MB+                        |     | ~30 MB (or ~18 MB with scratch)  |
 +---------------------------------+     +----------------------------------+
                  discarded by default            <- this is the image
```

Benefits: smaller image, smaller attack surface (no compiler or source, often no
shell), and faster pulls in Kubernetes.

## Core concepts

### Stage

Each `FROM` line starts a new stage. Stages built on top of the same source are
independent; they do not share a filesystem unless you copy between them.

```dockerfile
FROM golang:1.26-alpine AS builder   # stage 1, named "builder"
FROM gcr.io/distroless/static-debian12:nonroot   # stage 2, final, unnamed
```

`AS <name>` gives a stage a name so other stages can refer to it.

### `COPY --from`

This is the bridge between stages. It copies only the artifacts you choose from
an earlier stage (or even from another image) into the current one.

```dockerfile
COPY --from=builder /out/server /app/server
```

Nothing else from `builder` survives. The source tree, `go` binary, and module
cache are not in the final image.

### Layers and cache

Each `RUN`, `COPY`, and `ADD` creates a **layer**. Docker reuses a cached layer
as long as its instruction and inputs (files) are unchanged. When a layer is
invalidated, every layer after it is invalidated too.

Therefore, order instructions from **least** to **most** frequently changing:

```dockerfile
COPY go.mod go.sum ./   # changes rarely  -> cached
RUN go mod download     # changes rarely  -> cached
COPY . .                # changes often   -> rebuilds from here
RUN go build ...        # only runs when source changes
```

If you copy the whole source first, a one-line edit re-downloads every module on
every build.

### Build context and `.dockerignore`

`docker build .` sends the **build context** (all files under `.`) to the
builder. A `.dockerignore` matters because it:

- avoids sending `.git`, editor files, docs, and local binaries;
- prevents secrets such as `.env` from ever entering the context;
- keeps `COPY . .` from pulling junk into the build stage.

The context is not the same as the image: excluding a file from the context
means it cannot be copied, but it also removes the risk of accidental leakage.

### Static linking and `CGO_ENABLED=0`

The distroless static base has no C library. A Go binary that dynamically links
libc will not start there. Setting `CGO_ENABLED=0` produces a fully static
binary that can run on `scratch` or `distroless/static`.

- `CGO_ENABLED=1` (default when a C compiler exists) allows cgo and dynamic
  linking, but then the runtime needs the matching libc.
- `CGO_ENABLED=0` disables cgo; pure-Go DNS and syscalls are used. This is the
  usual choice for small containers.

### Choosing a runtime base

| Base | Shell | Package manager | Best for |
| --- | --- | --- | --- |
| distro (`alpine`, `debian`) | yes | `apk` / `apt` | debugging, runtime OS tools, non-Go sidecars |
| distroless (`static-debian12`) | no (debug variant: yes) | no | production static Go services; **this repo** |
| `scratch` | no | no | maximum minimalism; you supply CA certs, tzdata, passwd |

Full pros/cons, a command-availability matrix, and runnable examples are in
[Runtime bases: distro vs distroless vs scratch](#runtime-bases-distro-vs-distroless-vs-scratch).

### Non-root user

By default a container runs as `root` (uid 0). If the process is compromised,
root inside the container is a much bigger problem. Run as an unprivileged user:

```dockerfile
USER nonroot:nonroot
```

The `:nonroot` distroless tag already provides that user (uid/gid 65532).
`COPY --chown=nonroot:nonroot` makes the copied files owned by it, so the
process can read them without root.

### PID 1 and exec-form `ENTRYPOINT`

In a container, the entrypoint process is PID 1. It must receive signals
directly for graceful shutdown to work. Use the **exec form**:

```dockerfile
ENTRYPOINT ["/app/server"]   # correct: server is PID 1
```

The shell form (`ENTRYPOINT /app/server`) wraps the command in `/bin/sh -c`.
That has two problems: signals may go to the shell instead of the server, and
distroless images have **no shell**, so it fails outright.

This repository's graceful shutdown depends on the server receiving `SIGTERM`,
so exec form is not optional here.

### Multi-platform builds

`GOOS`/`GOARCH` decide what the compiler emits. A fixed `GOARCH=amd64` produces
an image that fails with `exec format error` on ARM machines (Apple Silicon, ARM
nodes).

BuildKit provides the target platform as build args. This Dockerfile uses them:

```dockerfile
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build ...
```

`--platform=$BUILDPLATFORM` runs the (slow) build stage on the native machine and
cross-compiles, avoiding QEMU emulation. Go cross-compiles natively, so this is
cheap. Build several architectures at once with:

```bash
docker buildx create --name multiarch --use          # once
docker buildx build --platform linux/amd64,linux/arm64 \
  -t <registry>/go-service-k8s:latest --push .
```

### BuildKit cache mounts

BuildKit can keep the Go module and build caches *between* builds without
committing them to a layer:

```dockerfile
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    go build -o /out/server ./cmd/server
```

This speeds up repeated builds. It is an optimization, not a correctness
requirement; the current Dockerfile keeps the simpler layer-cache approach and
leaves cache mounts as a follow-up (see [Optimizations](#optimizations)).

## Runtime bases: distro vs distroless vs scratch

There are three families of runtime base. They differ in *what tools exist inside
the running container*, which is the trade-off that matters most day to day.

- **distro**: a normal distribution image (`alpine`, `debian`, `ubuntu`) with a
  shell, core utilities, and a package manager.
- **distroless**: a stripped Debian base with the runtime data your app needs
  (CA certs, tzdata, passwd) but no shell or package manager in the production
  tag. A `:debug` tag adds a busybox shell for troubleshooting.
- **scratch**: an empty image. It contains only the files you `COPY` into it.

All sizes and command results below were measured on this repo's machine with
`docker images` and `docker run`. Sizes are the base images only (no app).

| Image | Size | Notes |
| --- | --- | --- |
| `alpine:3.21` | 12.2 MB | busybox + musl + `apk` |
| `debian:bookworm-slim` | 116 MB | glibc + `apt`; no CA bundle by default |
| `gcr.io/distroless/static-debian12:nonroot` | 6.2 MB | CA certs, tzdata, passwd, no shell |
| `gcr.io/distroless/static-debian12:debug` | 8.1 MB | same + busybox shell (debug only) |
| this app on distroless | 30.4 MB | the 17.6 MB binary dominates |
| this app on alpine (old draft) | 35.3 MB | recorded before the switch |

### Command availability matrix

`yes (busybox)` means the command exists as a busybox applet, with busybox's
reduced flag set. `no` means it is not in the image; install it at build time
(distro) or it is unavailable entirely (distroless/scratch).

| Capability | `alpine:3.21` | `debian:bookworm-slim` | distroless static | distroless `:debug` | `scratch` |
| --- | --- | --- | --- | --- | --- |
| shell (`sh`/`ash`) | yes | yes | no | yes | no |
| `bash` | no | yes | no | no | no |
| coreutils (`ls`, `cat`, `cp`, `mv`, `rm`) | yes (busybox) | yes | no | yes (busybox) | no |
| `id` | yes | yes | no | yes (busybox) | no |
| `ps` | yes | no | no | yes (busybox) | no |
| `grep`, `sed` | yes | yes | no | yes (busybox) | no |
| `vi` | yes | no | no | yes (busybox) | no |
| `wget` | yes | no | no | yes (busybox) | no |
| `curl` | no | no | no | no | no |
| package manager | `apk` | `apt` / `dpkg` | no | no | no |
| CA bundle (`/etc/ssl/certs/ca-certificates.crt`) | yes | no | yes | yes | only if copied |
| tzdata (`/usr/share/zoneinfo`) | no (install `tzdata`) | yes | yes | yes | only if copied |
| `/etc/passwd` + non-root user | manual | manual | `nonroot` (65532) | root; `:debug-nonroot` gives 65532 | manual numeric |

### distro: Alpine

**What is inside.** Busybox (which provides `sh`, `ash`, `ls`, `cat`, `id`, `ps`,
`wget`, `vi`, `sed`, `grep`, and many more applets), musl libc, and `apk`. No
`bash`, no `curl`, and no tzdata by default. The CA bundle is already present.

**Pros**

- Interactive debugging is trivial: `docker exec -it <ctr> sh`.
- `apk add` lets you add build/runtime tools when needed.
- Small for a distro (~12 MB base; ~35 MB for this app).
- CA certs are already installed; add `tzdata` with `apk add` if the app needs
  named timezones.

**Cons**

- Largest attack surface of the three: shell, `apk`, and every busybox applet
  are potential tools for an attacker; more packages means more CVEs.
- musl instead of glibc: some cgo libraries and prebuilt binaries do not work,
  and DNS behavior can differ.
- You must create the non-root user yourself (`addgroup`/`adduser`).
- Leaving a package manager in production lets a compromised process install
  tools or persist.

**Verified examples**

```bash
# open a shell
docker run --rm -it alpine:3.21 sh

# see what is available
docker run --rm alpine:3.21 sh -c 'id; ls /bin | head'

# curl is missing; install it at build time (or here for a test)
docker run --rm alpine:3.21 sh -c 'apk add --no-cache curl && curl --version'

# HTTPS already works because the CA bundle ships in the image
docker run --rm alpine:3.21 wget -qO- https://example.com | head -1

# tzdata is NOT included; install it if you need named timezones
docker run --rm alpine:3.21 sh -c 'apk add --no-cache tzdata && ls /usr/share/zoneinfo/UTC'
```

### distro: Debian / Ubuntu

**What is inside.** glibc, `bash`, coreutils (`ls`, `cat`, `id`, `cp`, `mv`,
`rm`), `sed`, `grep`, and `apt`/`dpkg`. `bookworm-slim` does **not** include
`ps`, `wget`, `curl`, `vi`, or a CA bundle. tzdata is present.

**Pros**

- glibc compatibility: works with cgo libraries and prebuilt binaries that expect
  glibc.
- `bash` and the full `apt` ecosystem; familiar for debugging and tooling.
- Broad package availability.

**Cons**

- Much larger: `bookworm-slim` is ~116 MB before your app; full `debian` is
  larger still.
- More packages and CVEs than distroless/scratch.
- Must install `ca-certificates` yourself (verified: no bundle in the base).
- Shell + package manager in production enlarge the attack surface.

**Verified examples**

```bash
# open a shell (bash exists here)
docker run --rm -it debian:bookworm-slim bash

# HTTPS needs the CA bundle installed first
docker run --rm debian:bookworm-slim sh -c \
  'apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && curl -sI https://example.com | head -1'
```

### distroless

**What is inside (production tag).** CA certificates, tzdata, `/etc/passwd` and
`/etc/group`, `/tmp`, and `/var/tmp`. `/bin` and `/usr/bin` are empty: there are
**no executables at all**, not even `ls` or `id`. The `:nonroot` tag runs as UID
65532. The `static` variant is intended for static binaries; use
`gcr.io/distroless/base-debian12` if you need glibc/cgo.

**Pros**

- Small (~6 MB base) and minimal: only the runtime data the app needs.
- No shell or package manager, so a compromised process has almost no tools.
- Fewer CVEs than a full distro; nothing to `apk add` or `apt install`.
- `:nonroot` gives a ready-made unprivileged user.
- `:debug` tags provide a busybox shell when you actually need one, without
  shipping it in production.

**Cons**

- You cannot `docker exec -it <ctr> sh`: there is no shell. Debugging relies on
  logs, `docker export`, `dive`, or a temporary `:debug` build / ephemeral
  container.
- No package manager, so runtime troubleshooting-by-installation is impossible
  (that is the point, but it changes your on-call workflow).
- You must know exactly what your binary needs (CA certs, tzdata); the `static`
  variant assumes a static binary.
- Debugging tools are only in separate tags, never the production image.

**Verified examples (production tag: no shell)**

```bash
# this fails, by design
docker run --rm --entrypoint /bin/sh gcr.io/distroless/static-debian12:nonroot
# exec: "/bin/sh": stat /bin/sh: no such file or directory

# inspect the filesystem from outside the container
docker create --name inspect-me gcr.io/distroless/static-debian12:nonroot
docker export inspect-me | tar -t | grep -E 'etc/ssl|zoneinfo|passwd|tmp'
docker rm inspect-me

# check the user your app image runs as
docker image inspect go-service-k8s:dev --format '{{.Config.User}}'
```

**Verified examples (debug tag: has a busybox shell)**

```bash
# interactive busybox shell (debug only; runs as root in :debug)
docker run --rm -it --entrypoint /busybox/sh gcr.io/distroless/static-debian12:debug

# one-off commands: id, ls, wget all work here
docker run --rm --entrypoint /busybox/sh gcr.io/distroless/static-debian12:debug \
  -c 'id; ls /; wget -qO- https://example.com | head -1'

# same, but as the non-root user
docker run --rm -it --entrypoint /busybox/sh gcr.io/distroless/static-debian12:debug-nonroot
```

The debug tag has `sh`, `ash`, `ls`, `cat`, `id`, `ps`, `wget`, `vi`, `sed`,
`grep`, `cp`, `mv`, `rm`, `tar`, `env`. It still has **no** `bash`, `curl`,
`apk`/`apt`, or `nslookup`. Never ship a `:debug` image to production.

### scratch

**What is inside.** Nothing. Not `/etc`, not `/tmp`, not a CA bundle, not a
libc. The image is exactly the files you `COPY` plus image metadata. Only static
binaries can run.

**Pros**

- The smallest possible image: just your binary (and whatever you add).
- Zero base-image CVEs; no OS packages to patch.
- No shell or tools, so the smallest possible attack surface.
- Fully under your control and reproducible: what you copy is what you get.

**Cons**

- You must add CA certs, tzdata, `/etc/passwd`, and `/tmp` yourself if the app
  needs them; forgetting any one causes TLS, time, or user failures.
- Impossible to debug inside: no shell, no `ls`, no `docker exec ... sh`.
- `USER <name>` fails without `/etc/passwd`; use a numeric UID (`USER 65532:65532`)
  or copy `passwd`/`group`.
- `ENTRYPOINT` must be exec form; a shell form cannot start without a shell.

**Example Dockerfile** (the data files must come from a stage that actually has
them; note that the `golang:*-alpine` builder has **no** tzdata):

```dockerfile
FROM scratch
COPY --from=builder /out/server /app/server
COPY --from=builder /src/etc/conf.yaml /app/etc/conf.yaml
# distroless already ships the files a static Go service needs
COPY --from=gcr.io/distroless/static-debian12:nonroot \
     /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=gcr.io/distroless/static-debian12:nonroot \
     /usr/share/zoneinfo /usr/share/zoneinfo
COPY --from=gcr.io/distroless/static-debian12:nonroot \
     /etc/passwd /etc/group /etc/
ENV CONFIG_PATH=/app/etc \
    SERVER_HTTP_ADDRESS=0.0.0.0 \
    SERVER_HTTP_PORT=8080
USER 65532:65532
ENTRYPOINT ["/app/server"]
```

Alternatively, add a small `FROM alpine:3.21 AS runtime-data` stage with
`RUN apk add --no-cache ca-certificates tzdata` and copy those paths from it.
A `scratch` stage cannot generate them itself.

**Verified example**

```bash
# there is no shell to enter
docker run --rm --entrypoint /bin/sh <scratch-image>
# exec: "/bin/sh": stat /bin/sh: no such file or directory

# list what is actually in the image
docker create --name scratch-check <scratch-image>
docker export scratch-check | tar -t
docker rm scratch-check
```

### Debugging when the image has no shell

Distroless and scratch cannot be entered with `sh`. Use these instead:

```bash
docker logs <ctr>                         # application output
docker inspect <ctr>                      # state, env, mounts
docker history <image>                    # layers and sizes
docker export <ctr> | tar -t              # list files
docker cp <ctr>:/app/config.yaml ./       # copy a file out
dive <image>                              # explore layers (third-party)
```

In Kubernetes, attach an ephemeral debug container that shares the pod's process
namespace:

```bash
kubectl debug -it <pod> --image=busybox:1.36 --target=<container>
```

Or temporarily rebuild the service on a `:debug` base (distroless) / `alpine`
base when you need a shell, then switch back.

### Decision guide

1. Need a shell or to install OS packages at runtime → **distro**. Alpine for
   size, Debian/Ubuntu for glibc and `apt`.
2. Static Go service in production that needs TLS and timezones → **distroless
   static `:nonroot`** (use `:debug-nonroot` when you need a shell). This is the
   current choice here.
3. Need glibc/cgo but no shell → **distroless `base-debian12`**.
4. Absolute minimal, no TLS/DNS/timezone needs, and you can test thoroughly →
   **scratch**.
5. Never put a `:debug` or `alpine`-with-tools image in production just for
   convenience; keep a separate debug path.

## Evolution of this Dockerfile

The first draft was a single alpine runtime. These were the problems found while
getting to the current setup:

| Draft | Problem | Current fix |
| --- | --- | --- |
| `go build -o main .` | `main` lives in `cmd/server`; the repo root has none, so the build fails | `go build ... ./cmd/server` |
| `COPY go.mod go.sum* ./` | `go.sum*` silently tolerates a missing file | copy `go.mod go.sum` explicitly |
| Binary only copied | the app reads `etc/conf.yaml`, which was missing at runtime | `COPY etc/conf.yaml /app/etc/conf.yaml` |
| No `CONFIG_PATH` | `config.InitConfig` derives the config path from the build-time source path (`runtime.Caller`), which does not exist in the image | `ENV CONFIG_PATH=/app/etc` |
| No env vars | `conf.yaml` needs `SERVER_HTTP_ADDRESS` / `SERVER_HTTP_PORT`; `.env` is not in the image | set them in `ENV`, override at deploy time |
| Runs as root | unnecessary privilege | `USER nonroot:nonroot` + `COPY --chown` |
| `alpine:3.19`, empty `.dockerignore` | old base; `.env` and `.git` would enter the build context | newer bases, filled `.dockerignore` |
| Dynamic binary | default build may link libc | `CGO_ENABLED=0` for a static binary |
| `alpine` runtime | shell and package manager enlarge the attack surface | `distroless/static:nonroot` |
| Hardcoded `GOARCH=amd64` | breaks on ARM hosts; not multi-arch | `ARG TARGETOS TARGETARCH` + `--platform=$BUILDPLATFORM` |

## Anatomy of a multi-stage build

```text
  docker build .
        |
        v
 +------------------------------------+
 | Build context (after .dockerignore)|
 +------------------------------------+
        |
        v
 +------------------------------+   FROM golang:... AS builder
 | Stage: builder               |
 |  COPY go.mod go.sum          |
 |  go mod download             |
 |  COPY . .                    |
 |  go build -> /out/server     |
 +------------------------------+
        |  COPY --from=builder /out/server
        v
 +------------------------------+   FROM distroless:nonroot
 | Stage: final (shipped)       |
 |  binary + config             |
 |  USER nonroot, ENTRYPOINT    |
 +------------------------------+
        |
        v
   container image
```

## How this repository uses it

The `Dockerfile` has two stages.

### Stage 1: build

```dockerfile
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS builder
WORKDIR /src

ARG TARGETOS=linux
ARG TARGETARCH=amd64
ENV CGO_ENABLED=0

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
      -trimpath \
      -buildvcs=false \
      -ldflags="-s -w" \
      -o /out/server \
      ./cmd/server
```

What each choice does:

- **`--platform=$BUILDPLATFORM`**: build on the native platform, then
  cross-compile to the target; avoids QEMU emulation of the Go toolchain.
- **`CGO_ENABLED=0`**: static binary, so the distroless runtime needs no libc.
- **`TARGETOS`/`TARGETARCH`**: BuildKit fills these in for multi-platform builds;
  the defaults keep a plain `docker build` working.
- **`COPY go.mod go.sum` + `go mod download` before `COPY . .`**: dependency
  layer is cached until the manifests change.
- **`-trimpath`**: removes absolute build paths from the binary.
- **`-buildvcs=false`**: the build context has no `.git` (it is ignored), so VCS
  stamping would fail otherwise.
- **`-ldflags="-s -w"`**: strips the symbol table and DWARF data, shrinking the
  binary.
- **`-o /out/server`**: a known path that the final stage can copy.

### Stage 2: runtime

```dockerfile
FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app

COPY --from=builder --chown=nonroot:nonroot /out/server /app/server
COPY --chown=nonroot:nonroot etc/conf.yaml /app/etc/conf.yaml

ENV CONFIG_PATH=/app/etc \
    SERVER_HTTP_ADDRESS=0.0.0.0 \
    SERVER_HTTP_PORT=8080

USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app/server"]
```

What each choice does:

- **`distroless/static-debian12:nonroot`**: CA certificates (for outbound TLS),
  timezone data, `/etc/passwd`, and the `nonroot` user; no shell or package
  manager.
- **`COPY --from=builder`**: only the compiled binary crosses the boundary.
- **`COPY etc/conf.yaml`**: the runtime image has no source tree, so the config
  file is shipped and located through an env var.
- **`CONFIG_PATH=/app/etc`**: tells `internal/config` to read `/app/etc/conf.yaml`
  instead of walking up from the source file with `runtime.Caller`.
- **`SERVER_HTTP_ADDRESS` / `SERVER_HTTP_PORT`**: config values substituted from
  the environment at startup.
- **`USER nonroot:nonroot`**: the process does not run as root.
- **`EXPOSE 8080`**: documentation only; it does not publish the port. Use
  `docker run -p 8080:8080`.
- **`ENTRYPOINT ["/app/server"]`**: exec form, so the server is PID 1 and gets
  `SIGTERM` directly for graceful shutdown.

### The `.dockerignore` in this repository

```
.git
.github
.vscode
.idea
docs
*.md
Dockerfile
.dockerignore
.env
go-service-k8s
*.out
*.test
*.exe
```

- `.env` is excluded so local secrets never enter the build context.
- The compiled `go-service-k8s` binary, test binaries, and docs are excluded to
  keep the context small.
- Ignoring `*.md` is safe today. If a package later uses `//go:embed` to embed a
  Markdown file, that file must be un-ignored or it will be missing at build time.

## Build and run

Run all commands from the repository root (where the `Dockerfile` is), with the
Docker daemon running (`docker info` prints server details).

### Quick start

```bash
docker build -t go-service-k8s:dev .
docker run --rm -p 8080:8080 go-service-k8s:dev
curl -s localhost:8080/healthz
```

### Command walkthrough

**1. Build**

```bash
docker buildx build --load -t go-service-k8s:dev .
```

| Part | Meaning |
| --- | --- |
| `docker buildx build` | The BuildKit-based builder that `docker build` uses on current Docker. Supports cache mounts and multi-platform builds. |
| `--load` | Store the result in the local image store, so `docker images` and `docker run` can see it. |
| `-t go-service-k8s:dev` | Name the image `go-service-k8s`, tag `dev`. Without a tag it defaults to `latest`. |
| `.` | Build context: the current directory, minus `.dockerignore`. `COPY` can only read from here. |

Docker sends the context, runs stage 1, then stage 2, and keeps only the final
image. The first build downloads base images and modules; later builds reuse
cached layers (`CACHED [builder ...]` lines).

**2. Inspect**

```bash
docker images go-service-k8s:dev
docker history go-service-k8s:dev
docker image inspect go-service-k8s:dev --format '{{.Config.User}} {{.Config.Entrypoint}}'
```

`history` shows only the final stage's layers. `inspect` should print
`nonroot:nonroot [/app/server]`. Unlike alpine, distroless has no `id` binary,
so verify the user from the image config rather than running `id`.

**3. Run**

```bash
docker run --rm --name go-service-k8s -p 8080:8080 go-service-k8s:dev
```

| Part | Meaning |
| --- | --- |
| `--rm` | Delete the container when it stops. |
| `--name go-service-k8s` | Fixed name, so `docker logs` / `docker stop` can target it. |
| `-p 8080:8080` | Publish `host:container`. Traffic to `localhost:8080` reaches port 8080 in the container. |
| `go-service-k8s:dev` | The image to run; `/app/server` starts via `ENTRYPOINT`. |

**4. Call it** (second terminal)

```bash
curl http://localhost:8080/healthz
```

A response means the container started, found `/app/etc/conf.yaml` through
`CONFIG_PATH`, and listens on `0.0.0.0:8080`.

**5. Check and stop**

```bash
docker ps
docker logs go-service-k8s
docker stop go-service-k8s      # SIGTERM, tests graceful shutdown
```

`docker stop` sends SIGTERM and waits up to 10 seconds. Because `ENTRYPOINT` is
exec form, the app receives it and logs `server exited gracefully`. If it takes
the full 10 seconds, the signal is not reaching the app.

**6. Compare with the builder stage**

```bash
docker buildx build --load --target builder -t go-service-k8s:builder .
docker images go-service-k8s
```

`--target builder` stops after stage 1. The size difference is what multi-stage
left out (toolchain and source).

**7. Confirm there is no shell** (defense in depth)

```bash
docker run --rm --entrypoint /bin/sh go-service-k8s:dev
# expected: exec: "/bin/sh": stat /bin/sh: no such file or directory
```

**8. Clean up**

```bash
docker rmi go-service-k8s:dev go-service-k8s:builder
docker builder prune    # optional; clears cache, slows the next build
```

### Useful variations

```bash
# background + follow logs
docker run -d --rm --name go-service-k8s -p 8080:8080 go-service-k8s:dev
docker logs -f go-service-k8s

# change the port (app listens on 9090 too)
docker run --rm -p 9090:9090 -e SERVER_HTTP_PORT=9090 go-service-k8s:dev

# pass values from your local .env at run time (never baked into the image)
docker run --rm -p 8080:8080 --env-file .env go-service-k8s:dev
# note: .env sets SERVER_HTTP_ADDRESS, so it must be 0.0.0.0 for container use

# rebuild without cache after changing the Dockerfile
docker build --no-cache -t go-service-k8s:dev .
```

### Troubleshooting

| Symptom | Likely cause |
| --- | --- |
| `Cannot connect to the Docker daemon` | Docker Desktop / colima is not running. |
| `port is already allocated` | Another process uses host port 8080. Use `-p 8081:8080` or stop it (`lsof -iTCP:8080 -sTCP:LISTEN`). |
| `curl: Connection reset` / refused | The app listens on `127.0.0.1` inside the container. `SERVER_HTTP_ADDRESS` must be `0.0.0.0`. |
| `read config from ...` error | `CONFIG_PATH` is wrong or `etc/conf.yaml` was not copied into the image. |
| `go.mod requires go >= 1.26.2` during build | Builder image is older than `go.mod`. Use `golang:1.26-alpine` (or newer). |
| `exec format error` at runtime | The binary architecture does not match the runtime image. Check `TARGETARCH`. |
| `load config: go.mod not found above ...` | `CONFIG_PATH` is unset and the launch dir has no `go.mod`. Set `CONFIG_PATH` (the image already does). |

## Recorded size

| Metric | Size |
| --- | --- |
| Uncompressed | 30,364,951 B (30.4 MB) |
| Compressed (`docker save`) | 7,273,472 B (7.3 MB) |
| Binary inside image | 17,625,250 B (17.6 MB) |

The binary is about 58% of the image; the rest is the distroless base. Replacing
the runtime stage with `scratch` would drop the image to roughly the binary size
but would also remove CA certificates, timezone data, and the named `nonroot`
user, all of which would then have to be copied manually.

## Optimizations

Apply these one at a time and measure the effect.

### 1. BuildKit cache mounts (faster rebuilds)

```dockerfile
# syntax=docker/dockerfile:1
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build \
      -trimpath -ldflags="-s -w" -o /out/server ./cmd/server
```

The module and build caches persist between builds on your machine, so a code
change recompiles only what changed (reported gains: ~90s to ~15s on a
200-dependency project). Cache mounts are not stored in image layers, so they do
not increase the image size.

### 2. Strip and shrink the binary

- `-ldflags="-s -w"` removes the symbol table and DWARF info.
- `-trimpath` removes local build paths from the binary and panic traces.
- Optional: UPX compresses further but slows startup and can trip antivirus
  scanners. Not recommended for services.

### 3. Inject version information

```dockerfile
ARG VERSION=dev
ARG COMMIT=unknown
RUN ... go build -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" ...
```

```go
var (
    version = "dev"
    commit  = "unknown"
)
```

```bash
docker build \
  --build-arg VERSION=$(git describe --tags --always) \
  --build-arg COMMIT=$(git rev-parse --short HEAD) \
  -t go-service-k8s:$(git describe --tags --always) .
```

`-X` only works on package-level `string` variables. `main` has no such
variables yet, so add them before using this.

### 4. Multi-architecture builds

Already implemented with `TARGETOS`/`TARGETARCH` and
`--platform=$BUILDPLATFORM`. Push a multi-arch manifest with the `buildx`
command in [Multi-platform builds](#multi-platform-builds).

### 5. Embed files instead of copying them

`//go:embed` puts static files or migrations inside the binary, so the runtime
stage needs no `COPY` for them. `etc/conf.yaml` could be embedded, which would
remove the need for `CONFIG_PATH`. That is a code change, so it is not done here.

### 6. Health checks

`HEALTHCHECK` using `wget` works on alpine only. Distroless has no `wget`, so
rely on Kubernetes `livenessProbe` / `readinessProbe` against the HTTP endpoint.

### 7. Scan the image

```bash
trivy image go-service-k8s:dev
grype go-service-k8s:dev
```

Distroless and scratch typically report no OS package CVEs. Alpine may report a
few in `musl` or `busybox`. Go module CVEs still show up in all of them.

### 8. Keep the build context small

`.dockerignore` should exclude `.git`, docs, markdown, local binaries and `.env`.
The article notes `**/*_test.go` as an optional extra.

> Related tool: `go-builder` (github.com/pablolagos/go-builder) can replace long
> `go build` lines with a YAML file and a `GOOS`/`GOARCH` matrix. It is useful
> when publishing standalone binaries, but this project ships a container and a
> multi-stage `Dockerfile` already is a declarative, reproducible build, so it is
> not used here.

## Common pitfalls

- **Copying source before downloading modules.** Every code edit invalidates the
  module download layer. Copy `go.mod`/`go.sum` first.
- **Hardcoding the architecture.** Use `TARGETOS`/`TARGETARCH`; otherwise builds
  break on ARM hosts or fail with `exec format error`.
- **Using shell-form `ENTRYPOINT` on a distroless image.** There is no shell, and
  signals may not reach the app.
- **Running as root.** Use a non-root user and `COPY --chown`.
- **Forgetting `.dockerignore`.** The build context can leak `.env` and bloat
  layers.
- **Passing secrets as build args.** `ARG` values are visible in image history.
  Use BuildKit secrets (`RUN --mount=type=secret`) for build-time secrets, and
  runtime env/Secret mounts for runtime secrets.
- **Pinning only a floating tag.** `golang:1.26-alpine` can move. Pin a digest
  (`@sha256:...`) when reproducibility matters.
- **Expecting `EXPOSE` to publish.** It only documents intent; use `-p`.
- **Missing CA certs on `scratch`.** Outbound TLS fails until you copy
  `/etc/ssl/certs/ca-certificates.crt` (distroless already includes it).

## Security checklist

- [ ] Final image contains no compiler, shell, or package manager.
- [ ] Process runs as a non-root user.
- [ ] `.env` and other secrets are in `.dockerignore`.
- [ ] No secrets passed via `ARG`/`ENV` in the Dockerfile.
- [ ] Base images are pinned to a digest for reproducible builds.
- [ ] `ENTRYPOINT` uses exec form.
- [ ] The binary is static (`CGO_ENABLED=0`) when using `scratch`/distroless.
- [ ] Image is scanned (e.g. Trivy) before release.

## Known gaps / next improvements

These are deliberate follow-ups, not blockers:

1. **Cache mounts.** Add `--mount=type=cache` for `/go/pkg/mod` and
   `/root/.cache/go-build` to speed up repeated builds.
2. **Pinned base images.** Pin `golang` and `distroless` to digests.
3. **Config in Kubernetes.** Once manifests exist, prefer a ConfigMap volume over
   baking `etc/conf.yaml` into the image, so config changes do not require a
   rebuild.
4. **Version stamping.** Add `main.version` / `main.commit` and pass them with
   `-ldflags -X` (see [Optimizations](#optimizations)).

## Exercises

1. Build with `--target builder` and compare `docker images`. Why is it so much
   larger than the final image?
2. Build with `--platform linux/arm64` and run it on an amd64 host (or vice
   versa). Observe the `exec format error`, then rebuild with the right
   `TARGETARCH`.
3. Replace the distroless base with `scratch` and add the minimum files needed
   (CA bundle, `/etc/passwd`). Which features break first?
4. Add cache mounts and compare a rebuild after touching `cmd/server/main.go`
   with and without them.

## Further reading

- Docker docs: "Multi-stage builds" — <https://docs.docker.com/build/building/multi-stage/>
- Docker docs: "Building best practices" — <https://docs.docker.com/build/building/best-practices/>
- Docker docs: "BuildKit secrets" — <https://docs.docker.com/build/building/secrets/>
- Distroless images — <https://github.com/GoogleContainerTools/distroless>
- Go docs: "Environment variables" (`GOOS`, `GOARCH`, `CGO_ENABLED`) —
  <https://pkg.go.dev/cmd/go#hdr-Environment_variables>
- Docker Multi-Stage Builds for Go: From 1GB to 12MB —
  <https://dev.to/young_gao/docker-multi-stage-builds-for-go-from-1gb-to-12mb-production-images-2p1h>
