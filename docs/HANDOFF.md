# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last commit: `feat(netid): add validated identifiers and an injected clock` (this file is part of it).

## Next action

Start slice 4b, store retention. In `internal/store`, write the failing test first: `TestPruneRemovesOnlyOldRows` inserts rows either side of a cutoff into `events`, `checks`, `dns_queries` and `actions`, calls a new `(*Store).Prune(ctx, clk, Retention)` and asserts only the old rows went, in one transaction, with the counts returned. Cutoffs come from `clk.Now()` minus a per-table duration. Use the defaults proposed under Open questions unless the owner has answered. Add the cancelled-context and rollback cases. Done means the full gate is green.

## In progress

Nothing. The tree is clean after the slice 4 commit.

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, on the final tree after the review fixes)
- Coverage: 96.6% total (`buildinfo`, `clock`, `config`, `netid` 100%, `store` 89.5%)
- Fuzz gate (`check.sh --fuzz`): pass, ten targets: seven in `config`, two in `netid`, one in `store` (verified this session)

## Done

- Bootstrap: module `github.com/michaeldoye/netwatch` on Go 1.27.4, `Makefile`, `.golangci.yml`, dev tools pinned in `tools/go.mod` and run with `go tool -modfile=tools/go.mod` (`docs/decisions/0001-stack.md`).
- Prototypes in `reference/`: `netwatch_mcp.py` (the spec) and `go-prototype/` (files suffixed `.txt`).
- `internal/buildinfo`: product name and linker-set version.
- Slice 2, `internal/config`: `config.Load(getenv)` validates everything and reports all problems at once. `config.Secret` redacts itself and has a constant-time `Equal`. Rules: `docs/decisions/0002-config.md`.
- Slice 3, `internal/store`: `store.Open(ctx, path, clk)` creates or adopts the database (mode 0600, no symlinks, WAL, busy timeout, foreign keys, immediate write locks) and applies forward-only migrations in one transaction. Migration 1 is the prototype schema. Sentinels: `ErrInvalidPath`, `ErrBusy`, `ErrSchemaTooNew`, `ErrSchemaCorrupt`.
- Slice 4, `internal/netid` and `internal/clock`: `netid.ParseMAC`, `netid.ParsePrivateAddr(s, subnet)`, `clock.Clock` with `System` and `Fake`, and `forbidigo` rules banning direct clock access. Rules and differences from the prototype: `docs/decisions/0003-validated-types-and-clock.md`. Reviewed by all three reviewers; both blockers (test gaps) fixed and each new test confirmed to fail against mutated code.

## Queue

Each item is one slice. Use `/port-from-python <name>` for items 5 to 8.

4b. Store retention (the next action). The benchmark of read queries for the Pi waits for slice 5.
5. Read tools over the store: `list_devices`, `get_device`, `recent_events`, `uptime_summary`, `dns_summary`. Starts with the closed enums (status, severity, event type) in `internal/netid` or beside the tools, each with a fuzz target, and the `since(hours)` clamp on the clock. Store methods take `netid.MAC` and refuse `!IsValid()`.
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001).
7. Acting tools: `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). The runner takes `PrivateAddr.Addr()` and refuses `!IsValid()` in the one function that builds argv, with a test that `PrivateAddr{}` never reaches exec. `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring (`clock.System{}`), health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`. Decide here whether all-zero, broadcast and multicast MACs are recorded, and whether `Wait`-based loop drift is acceptable or `Clock` needs a ticker.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (see 0002). Confirm the query-log format with `researcher` first. Optional.
12. `deploy/`: hardened systemd units, arm64 build with `-trimpath` and the version `-ldflags`, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- Retention periods for slice 4b. Proposed: `events` 90 days, `checks` 30 days, `dns_queries` 14 days, `actions` 365 days. The prototype keeps everything.
- `rescan_host` on the subnet's network or broadcast address (`192.168.1.0`, `.255`) is accepted today, as in the prototype. The security review suggests rejecting both for prefixes shorter than /31. Say if it should.
- Package name `netid` was the handoff's proposal and was used without confirmation. Cheap to rename now.
- Two low findings from slice 2 stand unless told otherwise: (a) the token check has no deny-list of placeholder words such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- No git remote is configured. `gh` is logged in as the personal account. Ask before creating a remote or pushing.

Answered 2026-12-05: work-in-progress commits are acceptable at handoff (mark them `wip:` and record the failing output here). DNS source is AdGuard Home.

## Unverified assumptions

- `modernc.org/sqlite` performs acceptably on a Raspberry Pi 4. Benchmark once the read queries exist (slice 5).
- The store was probed on macOS only. The multi-process open race and the file modes of the WAL sidecars have not been run on Linux or the Pi.
- The full `mcp.ServerOptions` field list at SDK v1.9.0. Check in slice 6 with the `researcher` agent.
- The prototype's nmap XML parsing and ntfy delivery were never run. Treat both as new code.
- The agent definition's YAML `configs` form and `always_allow` on MCP tools (see `docs/BRIEF.md`).
- The MCP tunnel's Host header. The server rejects unknown hosts, so this must match `NETWATCH_PUBLIC_HOST`.
- Checksum-database settings (`GOSUMDB` and related) were not inspected: the Bash guard blocks commands that name them.

## Gotchas

- `go` is at `/opt/homebrew/bin/go` and is not on the shell PATH in Claude's Bash tool. Prefix commands with `export PATH=/opt/homebrew/bin:$PATH`. The hooks do find it.
- The gate walks the file tree, not only the Go module: gofmt and gosec read every `*.go` file. That is why the Go prototype is stored as `.txt`.
- The per-file vet hook runs after each write, so writing a test before its code reports "undefined". That is the expected red step, not a fault.
- Tests that assert "the error does not echo the rejected value" by substring trip on short values. Compare against the fixed message exactly, as `netid` does.
- `clock.Fake.Wait` never blocks and does not move context deadlines. A test that needs a wait interrupted partway supplies its own `Clock` (see `scriptedClock` in `internal/store` and `endsAfterFirstCheck` in `internal/clock`).
- To prove a lint rule fires, add a throwaway package with the violation, run `go tool -modfile=tools/go.mod golangci-lint run ./...`, then delete it.
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Put content in another file name and ask the owner to move it.
- Store transactions take the write lock at `BEGIN` (`_txlock=immediate`). A transaction that only reads must use `sql.TxOptions{ReadOnly: true}` or it queues behind writers.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- The data directory mode (0700) is not checked by the store. Enforce it in `deploy/` (slice 12).
- A test that needs separate processes re-executes the test binary (`TestHelperOpen` in `internal/store`). Under `-race` each helper takes about 0.3 s to start, so keep the rounds low.
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. That is intended. Tests use fakes and fixtures.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/`
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
