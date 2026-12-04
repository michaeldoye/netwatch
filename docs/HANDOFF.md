# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last commit: `feat(store): open the database safely and apply migrations` (this file is part of it).

## Next action

Start slice 4, validated types and the clock. Create `internal/netid` (or a name agreed with the owner) with `MAC` (port of `norm_mac` in `reference/netwatch_mcp.py`: accepts `aa:bb:..` and `AA-BB-..`, normalises to lower case with colons) and `PrivateAddr` (IPv4, private, inside a given `netip.Prefix`, never a hostname or a string starting with `-`), each with a table test and a fuzz target. Add a `Clock` interface with a real and a fake implementation, switch `store.Open` to take it, and add `forbidigo` to `.golangci.yml` banning `time.Now` and `time.Sleep` outside the clock. Done means the full gate and `check.sh --fuzz` are green.

## In progress

Nothing. The tree is clean after the bootstrap commit.

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, after the review fixes)
- Coverage: 95.8% total (`buildinfo` 100%, `config` 100%, `store` 89.9%)
- Fuzz gate (`check.sh --fuzz`): pass, seven targets in `internal/config` and one in `internal/store` (verified this session)

## Done

- Bootstrap: git repository, `.gitignore`, module `github.com/michaeldoye/netwatch` on Go 1.27.4, `Makefile`, `.golangci.yml`, stack decision record `docs/decisions/0001-stack.md`.
- Dev tools pinned in `tools/go.mod` (separate module). The gate runs them with `go tool -modfile=tools/go.mod` and prefers the pin over PATH.
- `internal/buildinfo`: product name and linker-set version.
- Prototypes moved to `reference/`: `netwatch_mcp.py` (the spec) and `go-prototype/` (earlier single-file Go port, all files suffixed `.txt`). The Go prototype's tests passed when run in this session before the rename.
- Harness fixes: `go-check.sh` no longer needs `timeout(1)` and enforces its 60 second deadline on macOS; `check.sh` checks the tools module.
- Reviewed by `go-reviewer` and `security-auditor`. All blockers and medium findings fixed.
- Slice 2, `internal/config`: `config.Load(getenv)` validates every variable and reports all problems at once. `config.Secret` redacts itself everywhere and has a constant-time `Equal` for the bearer check. Rules and the reasons they are stricter than the prototype: `docs/decisions/0002-config.md`. Reviewed twice by `security-auditor` (second pass: no blockers) and once by `go-reviewer`.
- `.env.example` exists (the owner moved it into place).
- Slice 3, `internal/store`: `store.Open(ctx, path, now)` creates or adopts the database, forces mode 0600 on it and its sidecars, refuses symlinks, sets WAL, busy timeout, foreign keys and immediate write locks on every connection, and applies forward-only migrations in one transaction (`schema_version`). Migration 1 is the prototype schema, column for column. Two processes creating the file at once are handled by a bounded retry, proven by a multi-process test. Sentinel errors: `ErrInvalidPath`, `ErrBusy`, `ErrSchemaTooNew`, `ErrSchemaCorrupt`. Reviewed by all three reviewers; blockers fixed.

## Queue

Each item is one slice. Use `/port-from-python <name>` for items 2 to 8.

4. Validated types: `MAC`, `PrivateAddr`, enums. Fuzz targets. Introduce `Clock` and add `forbidigo` to `.golangci.yml` to ban `time.Now` and `time.Sleep` outside the clock. `store.waitFor` uses a timer for retry backoff: move it behind the clock too.
4b. Store retention for `events`, `checks`, `dns_queries`, `actions` (needs the clock), and a benchmark of the read queries for the Pi once slice 5 adds them.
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

- Two low review findings were left as they are. Say if either should change: (a) the token check is a heuristic (32+ characters, 8+ distinct) with no deny-list of placeholder words such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- No git remote is configured. `gh` is logged in as the personal account `michaeldoye`. Ask before creating a remote or pushing.

Answered 2026-12-05: work-in-progress commits are acceptable at handoff (mark them `wip:` and record the failing output here). DNS source is AdGuard Home.

## Unverified assumptions

- `modernc.org/sqlite` performs acceptably on a Raspberry Pi 4. Verify with a benchmark once the read queries exist (slice 5).
- The store was probed on macOS only. The multi-process open race and the file-mode behaviour of the WAL sidecars have not been run on Linux or the Pi.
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
- Store transactions take the write lock at `BEGIN` (`_txlock=immediate`). A transaction that only reads must use `sql.TxOptions{ReadOnly: true}` or it queues behind writers.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- The data directory mode (0700) and the database's parent are not checked by the store. Enforce that in `deploy/` (slice 12).
- A test that needs separate processes re-executes the test binary (`TestHelperOpen` in `internal/store`). Under `-race` each helper takes about 0.3 s to start, so keep the rounds low.
- An empty module cannot pass the gate (govulncheck and the coverage step need at least one package).
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. That is intended. Tests use fakes and fixtures.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/`
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
