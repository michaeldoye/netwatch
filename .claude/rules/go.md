---
paths:
  - "**/*.go"
---

# Go standards

## Shape

- Packages are small and named for what they provide (`store`, `scan`), never `util`, `common` or `helpers`.
- Accept interfaces, return concrete types. Define an interface where it is consumed, and only when there are two implementations (the real one and the test fake count).
- `cmd/*/main.go` only wires things together: parse config, build dependencies, run, handle signals. No logic.
- No package-level mutable state and no `init()` with side effects. Pass dependencies explicitly.
- Constructors validate their arguments and return an error. A value that exists is a valid value.

## Errors

- Check every error. Wrap with context using `%w`: `fmt.Errorf("open store %q: %w", path, err)`.
- Use sentinel errors or typed errors for conditions callers branch on, checked with `errors.Is` and `errors.As`.
- Handle an error once: either log it or return it, not both.
- No `panic` outside `main` startup and true programmer-error invariants. Never panic on input.
- Close what you open with `defer`, and check the error from `Close` on anything written to.

## Context and concurrency

- `ctx context.Context` is the first parameter of anything that does I/O or can block. Never store a context in a struct.
- Every goroutine has an owner that waits for it and a way to stop it. Use `errgroup` semantics: start, propagate the first error, cancel the rest, wait.
- Protect shared state with a mutex next to the data it guards, or do not share it. Channels are for ownership transfer and signalling.
- Timeouts everywhere: HTTP server (read header, read, write, idle), HTTP client, `exec.CommandContext`, database calls.
- Bound everything that grows: request bodies (`http.MaxBytesReader`), response bodies (`io.LimitReader`), XML input, result rows, queue lengths, retries.

## Resilience

- Retry only idempotent operations, a bounded number of times, with exponential backoff and jitter, and stop when the context ends.
- Recover from panics at goroutine and request-handler boundaries, log with a stack, and keep serving.
- Shutdown: stop accepting work, let in-flight work finish within a deadline, close the store last.
- SQLite: one writer, WAL mode, `busy_timeout`, foreign keys on, every multi-statement change in a transaction. Migrations are forward-only and tested from an empty database and from the previous schema.
- Inject `Clock` and randomness. Production code never calls `time.Now()` or `time.Sleep()` directly outside the clock implementation.

## Logging

- `log/slog` with structured fields. Messages are constant strings; variable data goes in attributes.
- Never log secrets, tokens, full request bodies, or raw untrusted strings without length capping.
- Log at the boundary where an error is handled, with enough fields to act on it.

## Style

- `gofmt` formatting is not optional (a hook applies it).
- Exported identifiers have doc comments that start with the name. Comments explain why, not what.
- Early returns over nesting. Short functions over clever ones.
- No dead code, no commented-out code, no TODO without an owner and a reason.
- A `//nolint` or `#nosec` directive needs the specific rule and a reason on the same line, and is a last resort.
