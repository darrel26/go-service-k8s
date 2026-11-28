# Graceful Shutdown & Port 8080 Issue

## Symptom
After `go run ./cmd`, pressing Ctrl+C seemed to do nothing: `curl http://0.0.0.0:8080/healthz` still returned a response, so the server looked like it stayed up.

## Root causes
1. **`go run` forks a child.** Ctrl+C sent to the `go run` wrapper did not reach the compiled child — the process that actually registered the `signal.NotifyContext` handler. The graceful-shutdown code in `main.go` was correct; it only ran when the child itself got SIGINT.
2. **Stale orphan process.** An earlier `go run` child was left alive (PPID 1) and still held port 8080. Even after the new server shut down, that orphan kept answering `curl http://0.0.0.0:8080/healthz` — making it look like shutdown failed.
3. **IPv4/IPv6 split.** The orphan held `127.0.0.1:8080` (IPv4) while the new binary bound `*:8080` (IPv6), so there was no "address already in use" error to hint at two listeners.

## Fix
Change `Makefile` `run` to build and run the binary directly, so one process owns the port and receives Ctrl+C:

```make
run: build
	./$(BINARY)
```

Kill the stale process before retesting.

## Verification
- `make run` → single `go-service-k8s` process listening on 8080.
- Ctrl+C (SIGINT to process group) → logs `shutdown signal received` / `server exited gracefully`.
- After exit → port 8080 free, no lingering process.

## Lesson
Use `go build && ./binary` (not `go run`) when testing signals. Always check `lsof -iTCP:8080 -sTCP:LISTEN` for orphaned listeners before concluding shutdown is broken.
