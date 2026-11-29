# Log fanout

This document explains the `fanout` type in `internal/lib/log.go`. It is
the piece that sends one log record to more than one destination.

## Key concepts

**Logger.** The `slog.Logger` is what application code calls, for example
`slog.Info("started", "port", 8080)`. It builds a record and passes it on.
It does not write anything itself.

**Record.** A `slog.Record` holds one log event: time, level, message, and
attributes. It is created once per log call.

**Handler.** A `slog.Handler` receives records and decides what to do with
them. It implements four methods:

- `Enabled(ctx, level)`: should this level be processed?
- `Handle(ctx, record)`: process one record.
- `WithAttrs(attrs)` and `WithGroup(name)`: return a new handler that adds
  fixed attributes or a group to every record, like `logger.With(...)`.

**Fanout.** A handler that holds other handlers and forwards each record to
all of them. It formats nothing itself.

**Level gate.** `levelVar` is one `slog.LevelVar` shared by all handlers.
It sets the minimum level for the whole service and can change at runtime.

## Structure

`InitLog` builds this chain and installs it with `slog.SetDefault`:

```
 application code
 slog.Info("started", ...)
          |
          v
 +-------------------+
 |   slog.Logger     |   builds a slog.Record
 +-------------------+
          |
          v
 +-------------------+
 |  fanout (handler) |   Enabled: level >= levelVar?
 |  handlers: [A, B] |   Handle: send to each enabled child
 +-------------------+
        |          |
        v          v
 +-------------+  +---------------------+
 | A: traceHandler                 |  | B: otelslog handler |
 |   wraps JSON handler            |  |   (OTel bridge)     |
 |   adds trace_id, span_id        |  |                     |
 +-------------+-----------------+  +---------------------+
        |                                  |
        v                                  v
   stderr (JSON lines)           LoggerProvider
                                  -> batch processor
                                  -> OTLP gRPC exporter
                                  -> collector
```

## Flow of one record

```
slog.Info("started", "port", 8080)
  1. Logger builds Record{level: INFO, msg: "started", attrs: port=8080}
  2. fanout.Enabled(INFO)?   yes, because INFO >= levelVar
  3. fanout.Handle(ctx, r)
       for each child h:
         if h.Enabled(INFO):
           h.Handle(ctx, r.Clone())   <- each child gets its own copy
         (collect the first error, keep going)
  4a. traceHandler adds trace ids if ctx has a span, then JSON -> stderr
  4b. otelslog converts the record -> batch -> OTLP exporter
```

## Behavior to know

- **Each child gets a clone.** `r.Clone()` means one handler's changes to the
  record do not reach the others.
- **Each child filters separately.** A child can reject a level even when
  another accepts it. `Enabled` on `fanout` returns true if any child accepts.
- **Errors do not stop delivery.** If one child fails, `Handle` still calls
  the rest and returns the first error.
- **`WithAttrs` and `WithGroup` are applied to every child.** Context added
  with `logger.With(...)` appears in both stderr and OTLP output.
- **Trace ids are added only to stderr.** The OTel bridge already attaches
  them to exported records.
- **Level changes apply everywhere.** Both outputs share `levelVar`.
