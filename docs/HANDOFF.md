# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last commit: `feat(store): list recent events by type` (this file is part of it).

## Next action

Continue slice 5 with `uptime_summary`, using `/port-from-python uptime_summary`. Read `uptime_summary` in `reference/netwatch_mcp.py`, write the behaviour contract (which aggregates per target, over which window), then failing tests in a new `internal/store/uptime_test.go` for `(*Store).UptimeSummary(ctx, window)`: window through `s.cutoff` (clamped to `store.MaxWindow`), targets capped with a `truncated` flag, target text through `cleanText`, `ok` and `latency_ms` read with casts, a non-numeric `ts` stepped over with the same `ts <= 9223372036854775807` bound as `internal/store/events.go`, and a query-plan test (`queryPlan` helper) that it searches `checks_ts`. Done means the full gate is green and the three reviewers have no blockers.

## In progress

Slice 5, `uptime_summary` (store half), uncommitted, waiting on the three reviewers (launched, not yet reported):

- `internal/store/uptime.go` (new): `(*Store).UptimeSummary(ctx, window) (targets, truncated, err)`, `TargetUptime`, `MaxTargets` (200). Done and tested.
- `internal/store/uptime_test.go` (new).
- Missing: review findings, gate, commit, then set the Next action to `dns_summary`. Full gate with `--fuzz` passed on this tree (96.2% total).

Also: one file is modified in the working tree and deliberately left out of every commit: `.env.example`. Claude did not change it and cannot read it (`.env*` is denied). Reviewers report that it sets `NETWATCH_TOKEN` to a 64-hex value; the rules say it holds names, never values. The owner said on 2026-12-05 they will revert it. Never `git add -A` while it is modified.

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, on the final tree after the review fixes)
- Coverage: 96.2% total (`buildinfo`, `clock`, `config`, `netid` 100%, `store` 93.2%)
- Fuzz gate (`check.sh --fuzz`): pass, fourteen targets: seven in `config`, two in `netid`, five in `store` (verified this session)

## Done

- Bootstrap: module `github.com/michaeldoye/netwatch` on Go 1.27.4, `Makefile`, `.golangci.yml`, dev tools pinned in `tools/go.mod` and run with `go tool -modfile=tools/go.mod` (`docs/decisions/0001-stack.md`).
- Prototypes in `reference/`: `netwatch_mcp.py` (the spec) and `go-prototype/` (files suffixed `.txt`).
- `internal/buildinfo`: product name and linker-set version.
- Slice 2, `internal/config`: `config.Load(getenv)` validates everything and reports all problems at once. `config.Secret` redacts itself and has a constant-time `Equal`. Rules: `docs/decisions/0002-config.md`.
- Slice 3, `internal/store`: `store.Open(ctx, path, clk)` creates or adopts the database (mode 0600, no symlinks, WAL, busy timeout, foreign keys, immediate write locks) and applies forward-only migrations in one transaction. Migration 1 is the prototype schema. Sentinels: `ErrInvalidPath`, `ErrBusy`, `ErrSchemaTooNew`, `ErrSchemaCorrupt`.
- Slice 4, `internal/netid` and `internal/clock`: `netid.ParseMAC`, `netid.ParsePrivateAddr(s, subnet)`, `clock.Clock` with `System` and `Fake`, and `forbidigo` rules banning direct clock access. Rules and differences from the prototype: `docs/decisions/0003-validated-types-and-clock.md`. Reviewed by all three reviewers; both blockers (test gaps) fixed and each new test confirmed to fail against mutated code.

- Slice 4b, retention: `(*Store).Prune(ctx, Retention)` trims `events`, `checks` and `dns_queries` in bounded steps; `actions` is never pruned. The store now keeps the clock it was opened with (`s.clk`). Limits, reasons and the requirements on the caller: `docs/decisions/0004-retention.md`. Reviewed twice by the security and resilience reviewers, once by `go-reviewer`; all blockers and should-fix findings fixed.
- Slice 5, `list_devices` (store half): `store.ParseDeviceStatus` (closed enum, lives in `store`) and `(*Store).ListDevices(ctx, status) (devices, truncated, err)`: at most `MaxDevices` (200), `truncated` says the cap cut the list, online means seen within `OnlineWindow` (10 minutes) of the store's clock. Every string leaves through `cleanText` (valid UTF-8, no invisible or control characters, byte-capped) and every time through `timeFromUnix` (clamped to 1970–9999 so JSON encoding cannot fail). Queries cast every column in projection, filter and ordering. `Device.MAC` and `IP` are capped text, not validated types, so a malformed row in an adopted database is still shown. Reviewed by all three reviewers; the one blocker and all should-fix and medium findings in this code fixed, new tests confirmed to fail against mutated code. The security reviewer was not re-run after its own findings were fixed.
- Slice 5, `get_device` (store half): `(*Store).GetDevice(ctx, netid.MAC) (DeviceDetail, error)` reads the device, its ports (at most 200, only port numbers 1 to 65535) and its 20 newest events from one read-only snapshot, with `PortsTruncated` and `EventsTruncated`. Sentinels: `ErrDeviceNotFound`, `netid.ErrInvalidMAC`. Migration 2 adds the index `events_mac_ts (mac, ts)` so one device's events are found without scanning the table. Event `Type` is returned as cleaned text, not an enum. Reviewed by all three reviewers; blockers and should-fix findings fixed, new tests confirmed against mutated code; reviewers not re-run after the fixes.
- Slice 5, `recent_events` (store half): `store.ParseEventType` (closed enum; `EventAny` means no filter and is never parsed), `store.WindowFromHours` (the prototype's `since` clamp, 0 to `MaxWindow` of 30 days, NaN is zero) and `(*Store).RecentEvents(ctx, window, typ) (events, truncated, err)`: at most `MaxEvents` (200), newest first, each joined to its device (`Known`). Migration 3 adds `events_type_ts (type, ts)`. Both queries walk an index and never sort; a stored `ts` that is not a number is never listed. Reviewed by all three reviewers (no blockers); should-fix findings fixed except the mid-query cancellation test, whose reason is recorded in `events_test.go`; reviewers not re-run after the fixes.

## Queue

Each item is one slice. Use `/port-from-python <name>` for items 5 to 8.

5. Read tools over the store, one behaviour at a time: `uptime_summary` (next action), `uptime_summary`, `dns_summary`, with their closed enums (severity, event type), each with a fuzz target, and the `since(hours)` clamp on the clock. Store methods that look a device up take `netid.MAC` and refuse `!IsValid()`. Then the tool layer (`internal/tools`), which owes three things from the `list_devices` security review: a byte budget on every result, tested on the marshalled worst case (`encoding/json` turns `<`, `>`, `&` into six bytes, so 200 hostile rows can reach about 900 KB); passing `truncated` on to the agent; and fixed agent-facing messages, never the wrapped SQLite errors the store returns (map only `ErrDeviceNotFound`, `ErrInvalidMAC`, `ErrInvalidStatus` and `ErrBusy`; do not retry `ErrBusy`). Every handler passes the store a context with a deadline: the store sets none of its own. `Event.MAC` and `Device.MAC` are stored text: re-parse with `netid.ParseMAC` before using one as an argument to anything. Then a benchmark of the read queries for the Pi.
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001).
7. Acting tools (add an `actions_ts` index in a new migration for the rate-limit queries, and assert in a test that `store.MinRetention` and pruning can never affect a rate-limit window): `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). The runner takes `PrivateAddr.Addr()` and refuses `!IsValid()` in the one function that builds argv, with a test that `PrivateAddr{}` never reaches exec. `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring (`clock.System{}`), health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`. It must bound the `devices` table (never pruned; a host answering ARP from many spoofed MACs grows it and crowds real devices out of the 200-row list) and store only MACs that pass `netid.ParseMAC`. It must also bound the events one MAC can write per interval: a flapping or hostile host otherwise owns the newest 200 rows of `recent_events`. It calls `Prune` under the rules in 0004 (about daily, own minimum interval, never at startup, deadline measured on the Pi, counts logged) and stamps every row from the clock, never from network data. Decide here whether all-zero, broadcast and multicast MACs are recorded, and whether `Wait`-based loop drift is acceptable or `Clock` needs a ticker.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (see 0002). Confirm the query-log format with `researcher` first. Must cap rows ingested per interval (0004). Optional.
12. `deploy/`: hardened systemd units, arm64 build with `-trimpath` and the version `-ldflags`, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- Retention periods are Claude's proposal, in use but not confirmed: `events` 90 days, `checks` 30, `dns_queries` 14 (`store.DefaultRetention`). Say if any should change.
- `rescan_host` on the subnet's network or broadcast address (`192.168.1.0`, `.255`) is accepted today, as in the prototype. The security review suggests rejecting both for prefixes shorter than /31. Say if it should.
- Package name `netid` was the handoff's proposal and was used without confirmation. Cheap to rename now.
- Two low findings from slice 2 stand unless told otherwise: (a) the token check has no deny-list of placeholder words such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- Events stamped ahead of the clock always count as recent and are never pruned, as in the prototype. After a forward clock jump, 200 of them would fill every `recent_events` result until their time passes (`truncated` is the only sign). The security review suggests an upper bound of now plus a small allowance. Say if it should.
- No git remote is configured. `gh` is logged in as the personal account. Ask before creating a remote or pushing.

Answered 2026-12-05: `actions` is never pruned; one `Prune` call removes at most 7 days of history per table (both in 0004). Work-in-progress commits are acceptable at handoff (mark them `wip:` and record the failing output here). DNS source is AdGuard Home.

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
- database/sql rolls a cancelled transaction back on its own goroutine, so the write lock can outlive the call that was cancelled by a moment. A test that opens a second raw handle straight afterwards needs `_pragma=busy_timeout(...)` or it flakes with SQLITE_BUSY (seen once in `TestCancelDuringMigrationRollsBack`, fixed).
- `ts` columns have integer affinity but no type check: read them with `CAST(ts AS INTEGER)` when scanning into an `int64`.
- `clock.Fake.Wait` never blocks and does not move context deadlines. A test that needs a wait interrupted partway supplies its own `Clock` (see `scriptedClock` in `internal/store` and `endsAfterFirstCheck` in `internal/clock`).
- To prove a lint rule fires, add a throwaway package with the violation, run `go tool -modfile=tools/go.mod golangci-lint run ./...`, then delete it.
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Put content in another file name and ask the owner to move it.
- Store transactions take the write lock at `BEGIN` (`_txlock=immediate`). A transaction that only reads must use `sql.TxOptions{ReadOnly: true}` or it queues behind writers.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- The data directory mode (0700) is not checked by the store. Enforce it in `deploy/` (slice 12).
- A test that needs separate processes re-executes the test binary (`TestHelperOpen` in `internal/store`). Under `-race` each helper takes about 0.3 s to start, so keep the rounds low.
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. That is intended. Tests use fakes and fixtures.
- Never type an invisible or control character literally into a Go file (a BOM gave "illegal byte order mark"). Write `\u202e`, `\x00` and the like, and check the file after writing it.
- `Store.afterDeviceRow` is a test-only hook that runs between the reads of `GetDevice`; tests use it to commit or cancel at that instant.
- `substr(CAST(x AS TEXT), ...)` bounds what Go reads, but SQLite still builds the whole value first. A huge blob in an adopted database costs memory per call; accepted.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/`
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
