## Module 1: Containers and Kubernetes (Effort M)

Project: **`go-service-k8s`**, a small Go REST/gRPC service deployed to Kubernetes.

Learn
- [X] Docker: multi-stage builds, non-root user, small images. See [docs/multi-stage-docker.md](docs/multi-stage-docker.md).
- [ ] Kubernetes: Deployment, Service, Ingress, ConfigMap, Secret, liveness/readiness probes, resource requests/limits, HPA.
- [ ] Helm or Kustomize basics.
- [ ] Local cluster with kind or minikube.

Build
- [X] Service with `/healthz`, graceful shutdown, config via env.
  - [X] App Service
  - [X] Graceful Shutdown (servers run under `internal/grace`, shared timeout from config)
  - [X] Configurable env (`.env` plus `etc/conf.yaml`)
  - [X] OpenTelemetry
    - [X] OTLP gRPC trace exporter
    - [X] Tracer flushed on shutdown through `grace`
    - [X] W3C TraceContext and Baggage propagation
    - [ ] Verify spans reach a collector
    - [ ] Set `service.version` and `deployment.environment.name` through `OTEL_RESOURCE_ATTRIBUTES`
  - [ ] Remove the empty `internal/server/server.go`
  - [ ] Fix `log.Fatal("failed load .env: %w", err)` in `internal/config/config.go` to `log.Fatalf` with `%v`
  - [ ] Document why `WriteTimeout` (15s) and `ShutDownTimeout` (10s) differ
  - [X] Grace timeouts loaded from `etc/conf.yaml`
  - [X] Structured logs (`slog`) to stderr as JSON, with `trace_id`, `span_id`, and `path`
    - [X] Request path is set in context by `lib.Wrap` and added to log records
    - [X] OTLP log exporter can be turned off with `Server.Log.Otel.Enabled` in `etc/conf.yaml`
    - [X] Design notes in `docs/log-fanout.md`
  - [X] Keep `ShutDownTimeout` below the pod's `terminationGracePeriodSeconds` (30s default)
- [X] Dockerfile and image under a size you can state (record it).
  - [X] Multi-stage `Dockerfile` (golang builder, distroless runtime, non-root user) and `.dockerignore`
  - [X] Guide in `docs/multi-stage-docker.md`
  - [X] `docker build -t go-service-k8s:dev .` succeeds
  - [X] `docker run --rm -p 8080:8080 go-service-k8s:dev` serves `/healthz`
  - [X] Container runs as non-root (image sets `USER nonroot:nonroot`)
  - [X] Final image size: **30.4 MB uncompressed** / **7.3 MB compressed** (see [Container image](#container-image))
  - [>] Optional: compare with a `scratch` runtime stage
- [ ] K8s manifests or Helm chart in the repo.
- [ ] README with architecture diagram and run steps.

Done when
- [ ] `make up` (or equivalent) starts it on a clean machine.
- [ ] Public GitHub repo, pinned.

---

## Container image

Two stages: `golang:1.26-alpine` compiles a static (`CGO_ENABLED=0`) binary, then `gcr.io/distroless/static-debian12:nonroot` runs it as a non-root user with no shell or package manager. `etc/conf.yaml` is copied in and `CONFIG_PATH=/app/etc` tells the app where to read it, since the source tree does not exist at runtime. The concepts behind each line are explained in [docs/multi-stage-docker.md](docs/multi-stage-docker.md).

```bash
docker build -t go-service-k8s:dev .
docker run --rm -p 8080:8080 go-service-k8s:dev
curl -s localhost:8080/healthz
```

**Recorded size** (`docker images go-service-k8s:dev`):

| Metric | Size |
| --- | --- |
| Uncompressed | 30,364,951 B (30.4 MB) |
| Compressed (`docker save`) | 7,273,472 B (7.3 MB) |
| Binary inside image | 17,625,250 B (17.6 MB) |

The binary is ~58% of the image. The rest is the distroless base (CA certs, tzdata, passwd). Swapping the runtime stage for `scratch` drops the image to ~18 MB but also removes CA certs, timezone data, and the named `nonroot` user.

---

## Folder Structure

This is the architecture pattern for the service. `main` only wires components together, and each component lives in one package under `internal/`.

```
go-service-k8s/
├── cmd/
│   └── server/
│       └── main.go          # wiring: load config, start tracer, build HTTP server, run grace app
├── internal/
│   ├── config/
│   │   └── config.go        # loads .env, etc/conf.yaml and env vars into Config
│   ├── grace/
│   │   └── grace.go         # runs servers, handles SIGINT/SIGTERM, shuts down within timeout
│   ├── server/
│   │   ├── http.go         # net/http server (grace.Server), wrapped by otelhttp
│   │   ├── otel.go         # TracerProvider setup (OTLP exporter, propagators) and TracerServer (grace.Server)
│   │   ├── routes.go       # route registration on the router
│   │   ├── middleware.go   # Router type and generic Handle
│   │   └── server.go       # empty, to be removed
│   ├── handler/
│   │   └── health.go       # /healthz handler
│   ├── entity/
│   │   ├── health.go       # health response DTO
│   │   └── response.go     # response envelope DTO
│   └── lib/
│       ├── bind.go         # request binding (body, query, path values)
│       ├── context.go      # typed context keys and GetFromContext
│       ├── errors.go       # error handling
│       ├── log.go          # slog setup: stderr JSON + optional OTLP log exporter (fanout)
│       └── response.go     # wraps handler results in the response envelope
├── etc/
│   └── conf.yaml           # base config; values come from env
├── docs/
│   ├── graceful-shutdown-port-8080.md
│   ├── log-fanout.md       # how the log fanout handler works
│   └── multi-stage-docker.md  # multi-stage build concepts and Dockerfile walkthrough
├── Dockerfile
├── .dockerignore
├── Makefile
└── .env
```

### Request and lifecycle flow

1. `main` loads config with `config.InitConfig`.
2. `main` calls `server.InitTracer`, which sets the global tracer provider and propagators.
3. `main` builds the HTTP server with `server.NewHTTP`, which wraps the router in `otelhttp`.
4. `main` passes the HTTP server and `server.NewTracerServer` to `grace.New`.
5. `grace.Run` starts each server in its own goroutine. On SIGINT/SIGTERM, or when a server stops, it shuts all servers down concurrently within `ShutDownTimeout`.
6. A request goes through `server.Handle`, which binds the request with `lib`, calls a handler in `internal/handler`, and writes the result in the envelope from `lib/response.go`.

### Rules
- `cmd/<name>/main.go` only wires things together. No business logic there.
- `internal/` blocks imports from outside the module. Use it for everything until something must be shared.
- No `pkg/` folder until a second module needs to import code.
- One package per directory, and the package name matches the directory name.
- Config comes from env vars with `etc/conf.yaml` as the base. No package-level globals for config.
- Anything that runs under `grace` implements `grace.Server`. `Start` must block until `Shutdown` is called, or `grace` treats the server as stopped.
