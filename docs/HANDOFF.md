# Handoff

Written: 2026-12-04 by Claude Code. Branch: `main`. Last commit: `chore: bootstrap repository, module and quality gate` (the first commit; this file is part of it).

## Next action

Start slice 2, `internal/config`: run `/port-from-python config`. Write `internal/config/config_test.go` first, encoding what `loadConfig` does in `reference/netwatch_mcp.py` (and `reference/go-prototype/main.go.txt` lines 106-136): defaults, required `NETWATCH_TOKEN` of 32+ characters, `NETWATCH_SUBNET` parsed with `net/netip` and required to be private IPv4, port range, and a `LogValue` that redacts the token. Done means: the package fails fast on every invalid value with a deliberate message, has a fuzz target for the subnet and port parsing, and the full gate is green.

## In progress

Nothing. The tree is clean after the bootstrap commit.

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, after the review fixes)
- Coverage: 100% (one package, `internal/buildinfo`)

## Done

- Bootstrap: git repository, `.gitignore`, module `github.com/michaeldoye/netwatch` on Go 1.27.4, `Makefile`, `.golangci.yml`, stack decision record `docs/decisions/0001-stack.md`.
- Dev tools pinned in `tools/go.mod` (separate module). The gate runs them with `go tool -modfile=tools/go.mod` and prefers the pin over PATH.
- `internal/buildinfo`: product name and linker-set version.
- Prototypes moved to `reference/`: `netwatch_mcp.py` (the spec) and `go-prototype/` (earlier single-file Go port, all files suffixed `.txt`). The Go prototype's tests passed when run in this session before the rename.
- Harness fixes: `go-check.sh` no longer needs `timeout(1)` and enforces its 60 second deadline on macOS; `check.sh` checks the tools module.
- Reviewed by `go-reviewer` and `security-auditor`. All blockers and medium findings fixed.

## Queue

Each item is one slice. Use `/port-from-python <name>` for items 2 to 8.

2. `internal/config`: environment parsing and validation.
3. `internal/store`: schema, migrations, WAL setup, retention. Assert with a test that `busy_timeout`, `journal_mode=WAL` and `foreign_keys` took effect. Benchmark for the Pi.
4. Validated types: `MAC`, `PrivateAddr`, enums. Fuzz targets. Introduce `Clock` here or in slice 3, and at the same time add `forbidigo` to `.golangci.yml` to ban `time.Now` and `time.Sleep` outside the clock (deferred review nit).
5. Read tools over the store: `list_devices`, `get_device`, `recent_events`, `uptime_summary`, `dns_summary`.
6. `internal/mcpserver`: transport, bearer auth, Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001).
7. Acting tools: `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures).
8. `cmd/netwatch-mcp`: wiring, health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import (Pi-hole or AdGuard Home). Optional.
12. `deploy/`: hardened systemd units, arm64 build with `-trimpath` and the version `-ldflags`, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- `.env.example` does not exist. Claude cannot write it: a Read deny rule in the user's permission settings covers `.env*`. Either create it by hand (variable names and defaults are listed in `docs/BRIEF.md`) or relax the rule for `.env.example`. Nothing is blocked on it until slice 2 wants to reference it.
- Which DNS source, if any: Pi-hole or AdGuard Home. Blocks only slice 11.
- Whether work-in-progress commits are acceptable at handoff, or only green commits. Until answered: green commits only.
- No git remote is configured. The `gh` login on this machine is a work account (`michaeldo_backbase`). Ask before creating a remote or pushing.

## Unverified assumptions

- `github.com/michaeldoye` is the owner's GitHub namespace (the owner chose the path; the account was not checked).
- `modernc.org/sqlite` performs acceptably on a Raspberry Pi 4. Verify with a benchmark in slice 3.
- The exact DSN pragma strings for `busy_timeout` and WAL (see 0001). Verify with a test in slice 3.
- The full `mcp.ServerOptions` field list at SDK v1.9.0. Check in slice 6 with the `researcher` agent.
- The prototype's nmap XML parsing and ntfy delivery were never run. Treat both as new code.
- The agent definition's YAML `configs` form and `always_allow` on MCP tools (see `docs/BRIEF.md`).
- The MCP tunnel's Host header. The server rejects unknown hosts, so this must match `NETWATCH_PUBLIC_HOST`.
- Checksum-database settings (`GOSUMDB` and related) were not inspected: the Bash guard blocks commands that name them.

## Gotchas

- `go` is at `/opt/homebrew/bin/go` and is not on the shell PATH in Claude's Bash tool. Prefix commands with `export PATH=/opt/homebrew/bin:$PATH`. The hooks do find it.
- The gate walks the file tree, not only the Go module: gofmt and gosec read every `*.go` file, even in a nested module. That is why the Go prototype is stored as `.txt`.
- An empty module cannot pass the gate (govulncheck and the coverage step need at least one package).
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. That is intended. Tests use fakes and fixtures.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/`
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
