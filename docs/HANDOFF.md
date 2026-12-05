# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last code commit: `feat(tools): add the get_device tool`; this file was committed after it.

## Next action

Add the `recent_events` tool with the `add-mcp-tool` skill, copying the shape of `internal/tools/list_devices.go` (one list, `fitRows`) and its tests; `get_device.go` shows the MAC and two-list case. Write the spec as a new section of `docs/decisions/0006-tool-layer.md` first. Then, test first, in `internal/tools/recent_events.go`: add `RecentEvents(ctx, window time.Duration, typ store.EventType) ([]store.Event, bool, error)` to the `tools.Store` interface and the fake in `list_devices_test.go`; `RecentEventsArgs{Hours float64, Type string}`. `hours` absent or zero means the prototype's default of 24: decide and write down how absent is told from 0 (a pointer, or 0 means default), then `store.WindowFromHours` clamps the rest (NaN, negative, huge). `type` absent or empty is `store.EventAny`; anything else goes through `store.ParseEventType`, with a fixed refusal listing the five types that does not echo the argument and is not logged. Result `{"events": [...], "truncated": bool}`; each event carries the device fields of `store.Event` (decide how `Known` false is shown: the prototype gave nulls from its LEFT JOIN). Pass `truncated` on, hold `MaxResultBytes` on a hostile worst case (test the whole encoded result), fuzz both arguments through the tool. Done means the full gate is green and the three reviewers have no blockers.

## In progress

No code in progress. The working tree is clean. `.env.example` is no longer modified (the owner reverted it; Claude cannot read `.env*` files).

Failing right now:

```
nothing failing
```

## Gate status

- Quick gate: pass (verified this session)
- Full gate: pass (verified this session, on the committed tree)
- Coverage: 96.7% total (`buildinfo`, `clock`, `config`, `netid`, `tools` 100%, `store` 93.8%)
- Fuzz gate (`check.sh --fuzz`): pass, seventeen targets: seven in `config`, two in `netid`, six in `store`, two in `tools` (verified this session)

## Done

- Bootstrap, `internal/buildinfo`, dev tools pinned in `tools/go.mod` (`docs/decisions/0001-stack.md`). Prototypes in `reference/`.
- `internal/config`: `config.Load(getenv)`, `config.Secret` (`0002-config.md`).
- `internal/store`: `store.Open(ctx, path, clk)`, forward-only migrations (1 prototype schema, 2 `events_mac_ts`, 3 `events_type_ts`), sentinels `ErrInvalidPath`, `ErrBusy`, `ErrSchemaTooNew`, `ErrSchemaCorrupt`. `Prune` (`0004-retention.md`).
- `internal/netid` and `internal/clock`: `ParseMAC`, `ParsePrivateAddr`, `Clock` with `System` and `Fake` (`0003-validated-types-and-clock.md`).
- All five read queries, store half (`0005-read-queries.md` holds their shared rules): `ListDevices(ctx, status)`, `GetDevice(ctx, mac)`, `RecentEvents(ctx, window, typ)`, `UptimeSummary(ctx, window)`, `DNSSummary(ctx, window, top)` and `DeviceDNSSummary(ctx, window, mac, top)`. Helpers for the tool layer: `ParseDeviceStatus`, `ParseEventType` (`EventAny` means no filter), `WindowFromHours`, `ClampTop`. Sentinels: `ErrDeviceNotFound`, `ErrInvalidStatus`, `ErrInvalidEventType`, `netid.ErrInvalidMAC`.
- `dns_summary` was reviewed by all three reviewers (no blockers). Fixed after review: domains merged regardless of case and trailing dot, a `Truncated` flag, the empty-name case, an expired-deadline test. New tests confirmed to fail against mutated code. Reviewers not re-run after the fixes.
- `internal/tools` (`0006-tool-layer.md` holds the rules every tool keeps and each tool's spec): `tools.New(tools.Config{Store, Log, Timeout})`, `*tools.AgentError`, `(*Tools).fail`, `fitRows`, `fitRowsUsed` (also reports the bytes a list took, for a result with two lists), `MaxResultBytes`. Tools so far, not registered with the SDK yet: `ListDevices(ctx, ListDevicesArgs)` and `GetDevice(ctx, GetDeviceArgs)`. Both reviewed by all three reviewers. `get_device` had no blockers; the one should-fix and the cheap nits were fixed with tests confirmed to fail against mutated code (ten mutations in all), reviewers not re-run after those test-only fixes.

## Queue

Each item is one or more slices. Use `/port-from-python <name>` for prototype behaviour and `/add-mcp-tool` for tools.

5. The four remaining read tools in `internal/tools`, one slice each, under the rules in 0006: `recent_events` (next action), `uptime_summary`, `dns_summary`. `Event.MAC` and `Device.MAC` are stored text: re-parse with `netid.ParseMAC` before using one as an argument. For `dns_summary`: an absent `mac` calls `DNSSummary`, never a zero MAC; `ClampTop`; pass `Truncated` on; the timeout message should tell the agent to try fewer hours; at most one or two summaries run at once (test with a store fake that blocks until the context ends). The severity enum arrives with `send_alert`. Then a benchmark of the read queries for the Pi, which decides the `(mac, ts)` index on `dns_queries` (`0005`).
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001). Owed to the tool layer (0006): register each tool and its JSON schema; reject unknown argument fields; show only the text of a `*tools.AgentError` and replace any other error with `internal error`; recover a panic in a tool (test with a store fake that panics); test the bytes really sent against `tools.MaxResultBytes` (text content may double them, an indenting encoder breaks the bound); decide whether repeated failure log lines need a rate bound (one ERROR line per failed call today). Deferred nits from the `get_device` review: a real-store test that a reader succeeds while a second handle holds `BEGIN IMMEDIATE`; and whether an encode failure after the deadline has passed should say `internal error` and not the timeout message (today `fail` lets the context decide, as 0006 rules; the log has the real error).
7. Acting tools (add an `actions_ts` index in a new migration for the rate-limit queries, and assert in a test that `store.MinRetention` and pruning can never affect a rate-limit window): `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). The runner takes `PrivateAddr.Addr()` and refuses `!IsValid()` in the one function that builds argv, with a test that `PrivateAddr{}` never reaches exec. `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring (`clock.System{}`), health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`. It must bound the `devices` table (never pruned; a host answering ARP from many spoofed MACs grows it and crowds real devices out of the 200-row list) and store only MACs that pass `netid.ParseMAC`, in the form `MAC.String()` gives. It must also bound the events one MAC can write per interval. It calls `Prune` under the rules in 0004 and stamps every row from the clock, never from network data. Decide here whether all-zero, broadcast and multicast MACs are recorded, and whether `Wait`-based loop drift is acceptable or `Clock` needs a ticker.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (see 0002). Confirm the query-log format with `researcher` first. Must cap rows ingested per interval (0004), and store each domain normalised (lower case, no trailing dot, at most 253 bytes, only the characters of a DNS name) and each MAC as `MAC.String()`: the summaries match MACs byte for byte and show domains as stored text. Optional.
12. `deploy/`: hardened systemd units (including `PrivateTmp`, which large summaries need for SQLite temp files), arm64 build with `-trimpath` and the version `-ldflags`, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- Tool limits are Claude's proposal, in use but not confirmed: 15 seconds per tool call (`tools.DefaultTimeout`) and 256 KiB per encoded result (`tools.MaxResultBytes`).
- Retention periods are Claude's proposal, in use but not confirmed: `events` 90 days, `checks` 30, `dns_queries` 14 (`store.DefaultRetention`).
- `rescan_host` on the subnet's network or broadcast address is accepted today, as in the prototype. The security review suggests rejecting both for prefixes shorter than /31.
- Package name `netid` was used without confirmation. Cheap to rename now.
- Two low findings from slice 2 stand unless told otherwise: (a) no deny-list of placeholder tokens such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- Rows stamped ahead of the clock always count as recent and are never pruned, in `events` and `dns_queries`, as in the prototype. The security review suggests an upper bound of now plus a small allowance.
- A stored domain that is not a valid DNS name (spaces, prose) is shown to the agent as cleaned text, like every other stored string. The security review suggests replacing such names with a fixed marker on read; today that is left to the collector (item 11).

Answered 2026-12-05: `actions` is never pruned; one `Prune` call removes at most 7 days of history per table (both in 0004). Work-in-progress commits are acceptable at handoff (mark them `wip:` and record the failing output here). DNS source is AdGuard Home.

## Unverified assumptions

- `modernc.org/sqlite` performs acceptably on a Raspberry Pi 4. All timings so far are from a Mac (30-day `UptimeSummary` over 216,000 rows about 170 ms; DNS figures in 0005). Benchmark after the tool layer.
- The store was probed on macOS only. The multi-process open race and the file modes of the WAL sidecars have not been run on Linux or the Pi.
- The full `mcp.ServerOptions` field list at SDK v1.9.0, and the tool-handler API. Check with the `researcher` agent before first use.
- The prototype's nmap XML parsing and ntfy delivery were never run. Treat both as new code.
- The agent definition's YAML `configs` form and `always_allow` on MCP tools (see `docs/BRIEF.md`).
- The MCP tunnel's Host header. The server rejects unknown hosts, so this must match `NETWATCH_PUBLIC_HOST`.
- Checksum-database settings (`GOSUMDB` and related) were not inspected: the Bash guard blocks commands that name them.

## Gotchas

- `go` is at `/opt/homebrew/bin/go` and is not on the shell PATH in Claude's Bash tool. Prefix commands with `export PATH=/opt/homebrew/bin:$PATH`. The hooks do find it.
- The gate walks the file tree, not only the Go module: gofmt and gosec read every `*.go` file. That is why the Go prototype is stored as `.txt`.
- The per-file vet hook runs after each write, so writing a test before its code reports "undefined". That is the expected red step.
- The Write tool turns a `\uXXXX` escape in a Go string, raw strings included, into the literal character (staticcheck ST1018 then fails the gate, and a BOM gave "illegal byte order mark"). Write byte escapes such as `\xe2\x80\x8b`, and check with `LC_ALL=C grep -n -P '[^\x00-\x7f]' file.go`.
- Tests that assert "the error does not echo the rejected value" by substring trip on short values. Compare against the fixed message exactly.
- database/sql rolls a cancelled transaction back on its own goroutine, so the write lock can outlive the cancelled call by a moment. A test that opens a second raw handle straight afterwards needs `_pragma=busy_timeout(...)`.
- `ts` columns have integer affinity but no type check: read them with `CAST(ts AS INTEGER)`.
- `clock.Fake.Wait` never blocks and does not move context deadlines. A test that needs a wait interrupted partway supplies its own `Clock` (`scriptedClock` in `internal/store`).
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Never `git add -A`; add files by name.
- Store transactions take the write lock at `BEGIN`. A transaction that only reads must use `sql.TxOptions{ReadOnly: true}`.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- The data directory mode (0700) is not checked by the store. Enforce it in `deploy/` (item 12).
- A test that needs separate processes re-executes the test binary (`TestHelperOpen`). Under `-race` each helper takes about 0.3 s to start.
- The first run of the tools after a cache clean downloads and builds about 250 modules and takes a few minutes.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. Tests use fakes and fixtures.
- golangci-lint's `tparallel` fails a parallel test whose subtests are not parallel: subtests that must run in order belong in a test of their own design, or become separate parallel subtests with a store each.
- `Store.afterDeviceRow` is a test-only hook that runs between the reads of `GetDevice`.
- SQLite `substr()` on text stops at the first NUL byte and still builds the whole value first: stored values that differ only after a NUL read the same, and a huge blob costs memory per call. Accepted.
- To check that a test can fail, break the code with a `perl -pi` one-liner on a backed-up copy, run the test, restore. A reviewer's throwaway probe test may sit in `internal/store` while it runs: check `git status` before the gate.
- When a handoff edit and a commit share one command, join them with `&&`.
- The remote `origin` is the private repository `github.com/michaeldoye/netwatch`, created 2026-12-05 from the personal `gh` account. A work account is also on this machine: check `gh auth status` before a push. Pushing is not automatic: ask first.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/` (0005 is the contract the tool layer builds on, 0006 the rules every tool keeps)
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
