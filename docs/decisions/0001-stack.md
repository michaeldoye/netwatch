# 0001: Stack and tooling

Date: 2026-12-04. Status: accepted.

## Context

Netwatch is a Go port of a Python prototype. It runs unattended on a Raspberry Pi (linux/arm64) and must cross-compile without cgo. Versions below were checked against the Go module proxy and upstream docs on the date above, not recalled from memory.

## Decisions

### Module and toolchain

- Module path: `github.com/michaeldoye/netwatch` (chosen by the owner).
- Go 1.27.4, the newest stable release on this date (https://go.dev/dl/?mode=json).

### Runtime dependencies

Neither is in `go.mod` yet. Each is added by the first slice that imports it, and `go get` still needs the owner's approval at that point.

| Dependency | Version | Why the standard library is not enough |
| --- | --- | --- |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.0 | The official MCP SDK. Implementing the streamable-HTTP MCP protocol by hand would be a large, security-sensitive surface. |
| `modernc.org/sqlite` | v1.64.0 | The standard library has `database/sql` but no SQLite driver. This one is pure Go, so the binary cross-compiles to arm64 without cgo. |

### MCP SDK API (v1.9.0, package `mcp`)

- `mcp.NewStreamableHTTPHandler(getServer func(*http.Request) *mcp.Server, opts *mcp.StreamableHTTPOptions)` returns an `http.Handler`, so bearer auth and the Host allowlist wrap it as ordinary `net/http` middleware.
- `StreamableHTTPOptions{Stateless: true, JSONResponse: true}` gives a stateless server with JSON responses.
- `DisableLocalhostProtection: true` is required. The SDK otherwise returns 403 when a request arrives on loopback with a non-loopback Host header, which is exactly what the MCP tunnel sends. Our own Host allowlist replaces that protection and must be enforced on every request.
- Source: https://raw.githubusercontent.com/modelcontextprotocol/go-sdk/v1.9.0/mcp/streamable.go. The Go prototype in `reference/go-prototype/` exercises this API end to end and its tests pass.

### SQLite driver

- Driver name `sqlite`. Pragmas go in the DSN as repeatable `_pragma=name(value)` parameters, for example `file:netwatch.db?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)`.
- Source: https://pkg.go.dev/modernc.org/sqlite@v1.64.0
- Verified by `internal/store` tests (2026-12-05): the DSN `file:<path>?_pragma=busy_timeout(N)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate` takes effect on every pooled connection. Removing any one parameter makes a specific test fail.
- Two driver behaviours the store works around: switching a new file to WAL returns SQLITE_BUSY at once instead of waiting on the busy timeout (so `Open` retries), and connection pragmas run without the caller's context.
- Added to `go.mod` in the store slice with the owner's approval. It brings nine indirect modules, all pure Go.

### Dev tools, pinned as `tool` directives in `tools/go.mod`

| Tool | Module | Version |
| --- | --- | --- |
| staticcheck | `honnef.co/go/tools/cmd/staticcheck` | v0.8.2 |
| golangci-lint | `github.com/golangci/golangci-lint/v2/cmd/golangci-lint` | v2.15.0 |
| gosec | `github.com/securego/gosec/v2/cmd/gosec` | v2.30.0 |
| govulncheck | `golang.org/x/vuln/cmd/govulncheck` | v1.10.0 |

Why `tool` directives: one pinned, checksummed definition of the gate for every machine and for CI, with no separate install step. The gate runs them with `go tool -modfile=tools/go.mod <name>` and prefers the pin over any binary on PATH.

Why a separate `tools/go.mod` and not the root `go.mod`: the tools bring roughly 250 indirect modules. In the root module those would take part in version selection for the runtime dependencies (they overlap on `golang.org/x/sys`, `x/sync` and others), so a linter's requirement could change code that ships on the Pi. Kept apart, the root `go.mod` lists only what the binaries use. The gate runs `go mod tidy -diff` and `go mod verify` on both modules. To change a pin: `cd tools && go get -tool <module>@<version>`.

Known cost: golangci-lint upstream recommends binary installation and does not guarantee `go tool` installs (https://golangci-lint.run/docs/welcome/install/local/). If the lint tool breaks under `go tool`, move it to a pinned binary and update this record.

gosec v2.30.0 links AI SDKs (`anthropic-sdk-go`, `openai-go`, `google.golang.org/genai`) for its optional autofix feature. The gate runs `gosec -quiet ./...` only. The AI autofix flags must never be used: they would send source code to a third party.

### Build version

`internal/buildinfo` holds one unexported package-level variable, `version`, written only by the linker (`-ldflags -X`). This is the single allowed exception to the "no package-level mutable state" rule: no code assigns it at run time. It is not a precedent for other package-level variables.

### Prototypes

- `reference/netwatch_mcp.py` is the behavioural spec.
- `reference/go-prototype/` is an earlier single-file Go port, kept as a second reference for SDK usage and Go idiom. Its files carry a `.txt` suffix so the gate (gofmt, gosec) and dependency scanners do not treat them as project code. It does not meet the project rules and nothing is copied from it without tests.

## Unverified

- Explicit Go 1.27 support statements for the four tools. All four build and run under 1.27.4 in the gate.
- The full `mcp.ServerOptions` field list. Check it in the `internal/mcpserver` slice.
