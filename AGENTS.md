# AGENTS.md — go-service-k8s

Small Go HTTP service (REST/gRPC learning project) packaged for Kubernetes.
Entry point is `cmd/server`; business code lives under `internal/`. The service is
meant to grow, so follow the existing package layout and design notes rather than
assuming a fixed feature set.

## Design & ADR context

Design and architecture notes live in `docs/`. Before changing build, lifecycle,
configuration, logging, or transport behavior, read the relevant note there. If a
change alters an existing design, update the matching doc (or add a new one).

## Commands

Run from the repo root.

| Task | Command |
| --- | --- |
| Build | `make build` |
| Run | `make run` (builds, then runs the binary) |
| Test | `make test` (`go test ./...`) |
| Format | `make fmt` |
| Tidy deps | `make tidy` |
| Vet | `go vet ./...` |
| Docker build | `docker build -t go-service-k8s:dev .` |
| Docker run | `docker run --rm -p <host>:<container> go-service-k8s:dev` (ports per config) |

Never use `go run` to test signal handling: the wrapper swallows SIGINT. Use
`make run` or the built binary.

## Code intelligence tools — use these before grepping

- **codegraph** (local, indexed in `.codegraph/`): `codegraph query <term>`,
  `codegraph explore <query>`, `codegraph node <symbol>`, `codegraph callers`,
  `codegraph callees`, `codegraph impact <symbol>`, `codegraph affected <files>`.
  Run `codegraph sync` after moving/adding code.
- **graphify** (shared graph; use the owner/name from `git remote -v`):
  `query_graph`, `graphify_find`, `graphify_callers`, `graphify_impact`,
  `graphify_tests_for`, and `recall`/`remember` for durable project context.
  Prefer when you need cross-session knowledge or change impact.
- **rtk** (shell output filter): wrap noisy commands, e.g. `rtk git status`,
  `rtk test go test ./...`, `rtk docker build ...`, `rtk read <file>`. Use
  `rtk bypass` only if the filtered output is unusable.

Use the native read/grep tools for files; use these tools for structure,
callers, impact, and tests.

## Architecture rules

- `cmd/<name>/main.go` wires components only — no business logic.
- One package per directory; package name matches the directory. No `pkg/` until a
  second module needs the code.
- Config comes from env vars over `etc/conf.yaml`; no package-level config globals.
- Every long-running component implements `grace.Server` (`Name`, `Start`,
  `Shutdown`). **`Start` must block until `Shutdown`**, or `grace` treats it as
  stopped and shuts everything down.
- HTTP routes: register in `internal/server/routes.go` with
  `server.Handle[Req, Res]`. Handlers live in `internal/handler`; response DTOs in
  `internal/entity`. Binding + response envelope are done by `internal/lib`.
- Client errors: return `lib.NewHTTPError(status, msg)`. Any other error becomes
  a 500 and is logged — do not leak internals.
- Log with `slog` and a context (`slog.InfoContext`) so `trace_id`/`span_id`/`path`
  are attached.

## Gotchas

- In containers set `CONFIG_PATH`: `internal/config` locates `etc/conf.yaml` via
  `runtime.Caller`, which does not exist in the image. Outside containers it falls
  back to the source tree.
- Env vars override YAML through viper keys (`Server.HTTP.Port` → `SERVER_HTTP_PORT`).
- Keep the graceful-shutdown timeout below the pod `terminationGracePeriodSeconds`
  so Kubernetes does not kill in-flight work first.
- If the runtime image is distroless/scratch (no shell), do not add shell-based
  `HEALTHCHECK` or `docker exec ... sh` steps. Use Kubernetes probes and logs.
- `.dockerignore` excludes docs/`*.md`; un-ignore a file if it is ever `go:embed`ed.
- Do not commit `.env`, secrets, or build artifacts.
- Do not leave empty packages or dead files behind; extend the nearest existing
  package instead.

## Verify before finishing

1. `make fmt && go vet ./... && make build && make test` must pass.
2. If symbols/imports changed: `codegraph sync` and check `codegraph affected`.
3. If packaging/deps changed: `docker build -t go-service-k8s:dev .` and smoke-test
   the container (see `docs/` for the expected endpoint and port).
4. Add `_test.go` files for new behavior; do not assume "not tested" means "fine".
