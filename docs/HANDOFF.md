# Handoff

Written: 2026-12-05 by Claude Code. Branch: `main`. Last code commit: `658b408 feat(tools): add a paging cursor to recent_events`; docs-only commits follow it.

Keep this file under 7000 bytes: the session-start hook cuts it there. It holds state in one line per item. The detail is in `docs/BACKLOG.md` (queue requirements, open questions, unverified assumptions) and `docs/GOTCHAS.md`: read the relevant part before starting an item, and update those files, not this one, when detail is learned.

## Next action

Add the `uptime_summary` read tool, one slice, with the `add-mcp-tool` skill.

- Spec first, as a new file `docs/decisions/tools/uptime_summary.md` (model: `tools/list_devices.md`), plus a line in the list in `docs/decisions/0006-tool-layer.md`, whose rules it keeps.
- Prototype: `uptime_summary(hours)` in `reference/netwatch_mcp.py` (line 192). Store half: `Store.UptimeSummary(ctx, window)` in `internal/store/uptime.go`, returning `[]TargetUptime, truncated`.
- The tool takes `hours` through `lookBack`, has no other argument, fits its one list with `fitRows` and passes `truncated` on.
- Tests first, written by the `test-engineer` agent from the spec, in `internal/tools/uptime_summary_test.go` (model: `recent_events_test.go`): arguments, exact encoded result, empty list never null, byte budget on a hostile worst case (targets are stored text), every shared error, the deadline, the real store, a fuzz target over `hours`.
- Add `UptimeSummary` to `tools.Store` and to the fake in `list_devices_test.go`. Update the tool table in `docs/BRIEF.md` if the signature differs.
- Done means the full gate is green and the three reviewers have no blockers.

## In progress

No code in progress. The working tree is clean.

Failing right now:

```
nothing failing
```

## Gate status

- Full gate and fuzz gate (`check.sh --fuzz`): pass on `658b408`, twenty targets (verified 2026-12-05; only docs changed since).
- Quick gate: not re-verified separately (its steps are part of the full gate).
- Coverage: 96.9% total (`store` 94.1%, every other package 100%).

## Done

- Bootstrap, `internal/buildinfo`, dev tools in `tools/go.mod` (0001). Prototypes in `reference/`.
- `internal/config` (0002), `internal/netid` and `internal/clock` (0003).
- `internal/store`: `Open`, migrations 1 to 3, `Prune` (0004), the store half of all five read queries (0005).
- `internal/tools` (0006 and `docs/decisions/tools/`): `tools.New`, `*tools.AgentError`, `fail`, `fitRows`, `fitRowsUsed`, `lookBack`, `MaxResultBytes`. Tools, none registered with the SDK yet: `ListDevices`, `GetDevice`, `RecentEvents` with its paging cursor (`before` in, `next` out). All reviewed, no open blockers.

## Queue

One line each. The requirements each item must meet are in `docs/BACKLOG.md` under the same number: read them before starting the item.

5. `dns_summary`, the last read tool; then a benchmark of the read queries for the Pi. One deferred nit on `recent_events`.
6. `internal/mcpserver`: transport, bearer auth, Host allowlist, timeouts, shutdown, tool registration and schemas.
7. Acting tools: `label_device`, `send_alert`, `rescan_host`, with a new migration for the rate-limit index.
8. `cmd/netwatch-mcp`: wiring, health endpoint, structured logs.
9. Collector: arp-scan loop writing `devices` and `events`, with bounds on both.
10. Collector: ping and HTTP checks writing `checks`.
11. Collector: DNS log import from AdGuard Home (optional).
12. `deploy/`: hardened systemd units, arm64 build, `docs/threat-model.md`.
13. Tunnel, vault credential, agent definition, scheduled run, event trigger (user-driven).

## Open questions for the user

None blocks the next action. Full wording in `docs/BACKLOG.md`.

- Tool limits (15 s per call, 256 KiB per result) and retention periods (90, 30, 14 days) are Claude's proposals, in use but not confirmed.
- `rescan_host` accepts the subnet's network and broadcast addresses, as the prototype did.
- Package name `netid`; no deny-list of placeholder tokens; the ntfy URL may be plain `http`.
- Rows stamped ahead of the clock always count as recent and are never pruned.
- A stored domain that is not a valid DNS name is shown as cleaned text.
- `recent_events` lists only events whose stored time is a whole number (Claude's decision in review, to keep paging correct).
- The store's cursor error carries the agent's wording, like its other parse errors.

## Unverified assumptions

Seven, listed in `docs/BACKLOG.md`. The ones that gate work: SQLite speed on the Pi (benchmark, item 5); the store on Linux (only run on macOS); the MCP SDK's `ServerOptions` and handler API (ask `researcher` before item 6); the tunnel's Host header (item 13).

## Gotchas

The ones that bite in every session. The rest, mostly about the store and its tests, are in `docs/GOTCHAS.md`: read it before writing store or tool tests.

- `go` is not on the PATH of Claude's Bash tool: prefix commands with `export PATH=/opt/homebrew/bin:$PATH`.
- The per-file vet hook runs after each write, so a test written before its code reports "undefined". That is the expected red step.
- The Write and Edit tools turn a `\uXXXX` escape in a Go string into the literal character: write byte escapes.
- `.env*` files are denied to Claude. Never `git add -A`; add files by name.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`.
- `origin` is the private repository on the personal `gh` account, and a work account is also on this machine: check `gh auth status` and ask before any push.

## Pointers

- Decisions: `docs/decisions/` (0005 is the contract the tool layer builds on, 0006 the rules every tool keeps, `tools/` one spec per tool)
- Backlog detail: `docs/BACKLOG.md`. Gotchas: `docs/GOTCHAS.md`.
- Background: `docs/BRIEF.md`
- Prototypes: `reference/README.md`
