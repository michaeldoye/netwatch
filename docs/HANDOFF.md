# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last commit: `feat(config): validate the environment at startup` (this file is part of it).

## Next action

Start slice 3, `internal/store`: run `/port-from-python store`. Read `SCHEMA`, `db()`, `rows()` and `execute()` in `reference/netwatch_mcp.py` first. Ask the owner to approve `go get modernc.org/sqlite@v1.64.0` (the first runtime dependency; the reason is already recorded in `docs/decisions/0001-stack.md`). Write `internal/store/store_test.go` first: opening a database in `t.TempDir()` creates the six tables plus `schema_version`, and `PRAGMA journal_mode`, `busy_timeout` and `foreign_keys` report WAL, the configured timeout and on. The store builds the DSN from `config.Config.DBPath` itself. Done means: forward-only migrations tested from empty and from the previous version, every method takes a context, and the full gate is green.

## In progress

Nothing. The tree is clean after the bootstrap commit.

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, after the review fixes)
- Coverage: 100% (`internal/buildinfo`, `internal/config`)
- Fuzz gate (`check.sh --fuzz`): pass, seven targets in `internal/config` (verified this session)

## Done

- Bootstrap: git repository, `.gitignore`, module `github.com/michaeldoye/netwatch` on Go 1.27.4, `Makefile`, `.golangci.yml`, stack decision record `docs/decisions/0001-stack.md`.
- Dev tools pinned in `tools/go.mod` (separate module). The gate runs them with `go tool -modfile=tools/go.mod` and prefers the pin over PATH.
- `internal/buildinfo`: product name and linker-set version.
- Prototypes moved to `reference/`: `netwatch_mcp.py` (the spec) and `go-prototype/` (earlier single-file Go port, all files suffixed `.txt`). The Go prototype's tests passed when run in this session before the rename.
- Harness fixes: `go-check.sh` no longer needs `timeout(1)` and enforces its 60 second deadline on macOS; `check.sh` checks the tools module.
- Reviewed by `go-reviewer` and `security-auditor`. All blockers and medium findings fixed.
- Slice 2, `internal/config`: `config.Load(getenv)` validates every variable and reports all problems at once. `config.Secret` redacts itself everywhere and has a constant-time `Equal` for the bearer check. Rules and the reasons they are stricter than the prototype: `docs/decisions/0002-config.md`. Reviewed twice by `security-auditor` (second pass: no blockers) and once by `go-reviewer`.
- `.env.example` exists (the owner moved it into place).

## Queue

Each item is one slice. Use `/port-from-python <name>` for items 2 to 8.

3. `internal/store`: schema, migrations, WAL setup, retention. Assert with a test that `busy_timeout`, `journal_mode=WAL` and `foreign_keys` took effect. Benchmark for the Pi.
4. Validated types: `MAC`, `PrivateAddr`, enums. Fuzz targets. Introduce `Clock` here or in slice 3, and at the same time add `forbidigo` to `.golangci.yml` to ban `time.Now` and `time.Sleep` outside the clock (deferred review nit).
5. Read tools over the store: `list_devices`, `get_device`, `recent_events`, `uptime_summary`, `dns_summary`.
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001).
7. Acting tools: `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring, health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (owner's choice, see 0002). Confirm the query-log format with `researcher` first. Optional.
12. `deploy/`: hardened systemd units, arm64 build with `-trimpath` and the version `-ldflags`, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- `.claude/hooks/guard-files.sh` has an uncommitted edit that Claude did not make: line 23 changed from `.env.example)` to `..env.example)`. It makes the hook deny writes to `.env.example`. Claude left it alone and did not commit it. The owner should keep it deliberately or revert it with `git checkout .claude/hooks/guard-files.sh`.
- Two low review findings were left as they are. Say if either should change: (a) the token check is a heuristic (32+ characters, 8+ distinct) with no deny-list of placeholder words such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- No git remote is configured. `gh` is logged in as the personal account `michaeldoye`. Ask before creating a remote or pushing.

Answered 2026-12-05: work-in-progress commits are acceptable at handoff (mark them `wip:` and record the failing output here). DNS source is AdGuard Home.

## Unverified assumptions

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
- Tests that assert "the error does not echo the rejected value" by substring will trip on short values that happen to appear in a fixed message. Compare against the fixed messages, or skip values under 4 bytes.
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Put content in another file name and ask the owner to move it.
- An empty module cannot pass the gate (govulncheck and the coverage step need at least one package).
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. That is intended. Tests use fakes and fixtures.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/`
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
