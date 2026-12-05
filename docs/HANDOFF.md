# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last code commit: `658b408 feat(tools): add a paging cursor to recent_events`; this file was committed after it.

## Next action

Add the `uptime_summary` read tool, one slice, with the `add-mcp-tool` skill. Spec first, as a new section in `docs/decisions/0006-tool-layer.md` under the rules there: the prototype is `uptime_summary(hours)` in `reference/netwatch_mcp.py` (line 192), the store half is `Store.UptimeSummary(ctx, window)` in `internal/store/uptime.go`, returning `[]TargetUptime, truncated`. The tool takes `hours` through `lookBack` (0 means 24, the rest clamped), has no other argument, fits its one list with `fitRows` and passes `truncated` on. Then test first in `internal/tools/uptime_summary_test.go`, modelled on `recent_events_test.go`: arguments, exact encoded result, empty list never null, byte budget on a hostile worst case (targets are stored text), every shared error, the deadline, the real store, a fuzz target over `hours`. Add `UptimeSummary` to `tools.Store` and to the fake in `list_devices_test.go`. Update the tool table in `docs/BRIEF.md` if the signature differs. Done means the full gate is green and the three reviewers have no blockers.

## In progress

No code in progress. The working tree is clean.

Failing right now:

```
nothing failing
```

## Gate status

- Full gate and fuzz gate (`check.sh --fuzz`): pass on the committed tree, twenty targets (verified this session, on the tree committed as `658b408`).
- Quick gate: not re-verified separately (its steps are part of the full gate).
- Coverage: 96.9% total (`buildinfo`, `clock`, `config`, `netid`, `tools` 100%, `store` 94.1%; verified this session).

## Done

- Bootstrap, `internal/buildinfo`, dev tools pinned in `tools/go.mod` (`0001-stack.md`). Prototypes in `reference/`.
- `internal/config` (`0002-config.md`), `internal/netid` and `internal/clock` (`0003-validated-types-and-clock.md`).
- `internal/store`: `Open`, forward-only migrations 1 to 3, `Prune` (`0004-retention.md`), and the store half of all five read queries with their helpers and sentinels (`0005-read-queries.md`).
- `internal/tools` (`0006-tool-layer.md`: the rules every tool keeps and each tool's spec): `tools.New`, `*tools.AgentError`, `fail`, `fitRows`, `fitRowsUsed`, `lookBack` (the `hours` argument: 0 means 24, the rest clamped), `MaxResultBytes`. Tools so far, none registered with the SDK yet: `ListDevices`, `GetDevice`, `RecentEvents` with its paging cursor (`before` in, `next` out; `store.ParseEventCursor`, `store.EventCursor`, `Event.Cursor`). All reviewed by the three reviewers; the cursor's one blocker (fractional stored times) was fixed and re-reviewed with no blockers.

## Queue

Each item is one or more slices. Use `/port-from-python <name>` for prototype behaviour and `/add-mcp-tool` for tools.

5. After `uptime_summary`: `dns_summary`, the last read tool, under the rules in 0006. Both take `hours` through `lookBack`. `Event.MAC` and `Device.MAC` are stored text: re-parse with `netid.ParseMAC` before using one as an argument. For `dns_summary`: an absent `mac` calls `DNSSummary`, never a zero MAC; `ClampTop`; pass `Truncated` on; the timeout message should tell the agent to try fewer hours; at most one or two summaries run at once (test with a store fake that blocks until the context ends). The severity enum arrives with `send_alert`. Then a benchmark of the read queries for the Pi, which decides the `(mac, ts)` index on `dns_queries` (`0005`). Deferred nit from the cursor review: `RecentEvents` returns `truncated` with an empty `next` if a `Store` hands back an event with a zero `Cursor` (the real store never does); making that an internal error means giving the test fixtures cursors.
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001). Owed to the tool layer (0006): register each tool and its JSON schema; reject unknown argument fields; show only the text of a `*tools.AgentError` and replace any other error with `internal error`; recover a panic in a tool (test with a store fake that panics, for every tool); test the bytes really sent against `tools.MaxResultBytes` (text content escapes the result again, an indenting encoder breaks the bound); decide whether repeated failure log lines need a rate bound, and whether a refused argument should leave a count or debug line without the argument (today it leaves no trace, by 0006). Deferred review nits: a real-store test that a reader succeeds while a second handle holds `BEGIN IMMEDIATE` (asked for `get_device` and `recent_events`); and whether an encode failure after the deadline should say `internal error` and not the timeout message. The schema for `recent_events` must include `before` (text, optional) and the description in 0006.
7. Acting tools (add an `actions_ts` index in a new migration for the rate-limit queries, and assert in a test that `store.MinRetention` and pruning can never affect a rate-limit window): `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). The runner takes `PrivateAddr.Addr()` and refuses `!IsValid()` in the one function that builds argv, with a test that `PrivateAddr{}` never reaches exec. `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring (`clock.System{}`), health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`. It must bound the `devices` table (never pruned; a host answering ARP from many spoofed MACs grows it and crowds real devices out of the 200-row list) and store only MACs that pass `netid.ParseMAC`, in the form `MAC.String()` gives. It must also bound the events one MAC can write per interval. It calls `Prune` under the rules in 0004 and stamps every row from the clock, never from network data. Decide here whether all-zero, broadcast and multicast MACs are recorded, and whether `Wait`-based loop drift is acceptable or `Clock` needs a ticker. The per-interval bound also bounds the cost of paging `recent_events`: a page re-walks the events sharing the cursor's second (0006, cost of a page).
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (see 0002). Confirm the query-log format with `researcher` first. Must cap rows ingested per interval (0004), and store each domain normalised (lower case, no trailing dot, at most 253 bytes, only the characters of a DNS name) and each MAC as `MAC.String()`. Optional.
12. `deploy/`: hardened systemd units (including `PrivateTmp`, which large summaries need for SQLite temp files), arm64 build with `-trimpath` and the version `-ldflags`, data directory mode 0700, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

- Tool limits are Claude's proposal, in use but not confirmed: 15 seconds per tool call (`tools.DefaultTimeout`) and 256 KiB per encoded result (`tools.MaxResultBytes`).
- Retention periods are Claude's proposal, in use but not confirmed: `events` 90 days, `checks` 30, `dns_queries` 14 (`store.DefaultRetention`).
- `rescan_host` on the subnet's network or broadcast address is accepted today, as in the prototype. The security review suggests rejecting both for prefixes shorter than /31.
- Package name `netid` was used without confirmation. Cheap to rename now.
- Two low findings from slice 2 stand unless told otherwise: (a) no deny-list of placeholder tokens such as "changeme"; (b) the ntfy URL may be plain `http` to any host, to allow a self-hosted server on the LAN.
- Rows stamped ahead of the clock always count as recent, come first and are never pruned, in `events` and `dns_queries`, as in the prototype. Two reviews of `recent_events` raised it again (low): each such row holds one of the 200 places. They suggest an upper bound of now plus a small allowance.
- `recent_events` now lists an event only if its stored time is a whole number (decided by Claude during review, recorded in 0006): a fractional time, possible only in an adopted database, broke paging. Before, such an event was listed with its time rounded down, and `get_device` still does that. Say if you would rather keep them listed and accept the paging gap.
- The store's cursor error carries the agent's wording (`before must be the 'next' value...`), like the other parse errors. The code reviewer would prefer a neutral message in `store`; left as it is for consistency.
- A stored domain that is not a valid DNS name is shown to the agent as cleaned text. The security review suggests a fixed marker on read; today that is left to the collector (item 11).

Answered 2026-12-05: `actions` is never pruned; one `Prune` call removes at most 7 days per table (0004). Work-in-progress commits are acceptable at handoff (mark them `wip:`). DNS source is AdGuard Home. The `recent_events` cursor is one strict `ts:id` text, not two integers.

## Unverified assumptions

- `modernc.org/sqlite` performs acceptably on a Raspberry Pi 4. All timings so far are from a Mac (figures in 0005). Benchmark after the tool layer.
- The store was probed on macOS only: the multi-process open race and the WAL sidecar file modes have not been run on Linux or the Pi.
- The full `mcp.ServerOptions` field list at SDK v1.9.0, and the tool-handler API. Check with the `researcher` agent before first use.
- The prototype's nmap XML parsing and ntfy delivery were never run. Treat both as new code.
- The agent definition's YAML `configs` form and `always_allow` on MCP tools (see `docs/BRIEF.md`).
- The MCP tunnel's Host header. The server rejects unknown hosts, so this must match `NETWATCH_PUBLIC_HOST`.
- Checksum-database settings (`GOSUMDB` and related) were not inspected: the Bash guard blocks commands that name them.

## Gotchas

- `go` is at `/opt/homebrew/bin/go` and is not on the shell PATH in Claude's Bash tool. Prefix commands with `export PATH=/opt/homebrew/bin:$PATH`. The hooks do find it.
- If golangci-lint is reported as not installed, the pinned tool failed to build: run `go tool -modfile=tools/go.mod -n golangci-lint` to see why. On 2026-12-05 the cause was Xcode 26.2 (the active developer directory) linking against the newer Command Line Tools SDK; updating Xcode to 27.2 and accepting its licence fixed it.
- The gate walks the file tree, not only the Go module: gofmt and gosec read every `*.go` file. That is why the Go prototype is stored as `.txt`.
- The per-file vet hook runs after each write, so writing a test before its code reports "undefined". That is the expected red step.
- The Write and Edit tools turn a `\uXXXX` escape in a Go string, raw strings included, into the literal character. Write byte escapes such as `\xe2\x80\x8b`, avoid `<`, `>` and `&` in expected JSON, and check with `LC_ALL=C grep -n -P '[^\x00-\x7f]' file.go`.
- Tests that assert "the error does not echo the rejected value" by substring trip on short values. Compare against the fixed message exactly.
- database/sql rolls a cancelled transaction back on its own goroutine, so the write lock can outlive the cancelled call by a moment. A test that opens a second raw handle straight afterwards needs `_pragma=busy_timeout(...)`.
- `ts` columns have integer affinity but no type check: read them with `CAST(ts AS INTEGER)`.
- `clock.Fake.Wait` never blocks and does not move context deadlines. A test that needs a wait interrupted partway supplies its own `Clock` (`scriptedClock` in `internal/store`).
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Never `git add -A`; add files by name.
- Store transactions take the write lock at `BEGIN`. A transaction that only reads must use `sql.TxOptions{ReadOnly: true}`.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- A test that needs separate processes re-executes the test binary (`TestHelperOpen`). Under `-race` each helper takes about 0.3 s to start.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. Tests use fakes and fixtures.
- golangci-lint's `tparallel` fails a parallel test whose subtests are not parallel.
- `Store.afterDeviceRow` is a test-only hook that runs between the reads of `GetDevice`.
- SQLite `substr()` on text stops at the first NUL byte and still builds the whole value first. Accepted.
- To check that a test can fail, break the code with a `perl -pi` one-liner on a backed-up copy, run the test, restore, and `cmp` the restored file. A mutation that does not compile proves nothing: read the output. A reviewer's throwaway probe test may be left behind: check `git status` before the gate.
- The remote `origin` is the private repository `github.com/michaeldoye/netwatch`, from the personal `gh` account. A work account is also on this machine: check `gh auth status` before a push. Pushing is not automatic: ask first.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.

## Pointers

- Decisions: `docs/decisions/` (0005 is the contract the tool layer builds on, 0006 the rules every tool keeps)
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
