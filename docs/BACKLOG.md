# Backlog

The detail behind `docs/HANDOFF.md`, which carries one line per item and is loaded into every session. Read an item here before starting it, and update both files at each handoff: a finished item is removed here, a new requirement for a later item is added here.

## Queue

Each item is one or more slices. Use `/port-from-python <name>` for prototype behaviour and `/add-mcp-tool` for tools.

5. After `uptime_summary`: `dns_summary`, the last read tool, under the rules in 0006. Both take `hours` through `lookBack`. `Event.MAC` and `Device.MAC` are stored text: re-parse with `netid.ParseMAC` before using one as an argument. For `dns_summary`: an absent `mac` calls `DNSSummary`, never a zero MAC; `ClampTop`; pass `Truncated` on; the timeout message should tell the agent to try fewer hours; at most one or two summaries run at once (test with a store fake that blocks until the context ends). The severity enum arrives with `send_alert`. Then a benchmark of the read queries for the Pi, which decides the `(mac, ts)` index on `dns_queries` (`0005`). Deferred nit from the cursor review: `RecentEvents` returns `truncated` with an empty `next` if a `Store` hands back an event with a zero `Cursor` (the real store never does); making that an internal error means giving the test fixtures cursors.
6. `internal/mcpserver`: transport, bearer auth (use `config.Secret.Equal`; re-assert `Token.IsSet()` at construction), Host allowlist, timeouts, graceful shutdown. Must include a test that sends a hostile `Host` header to every route, with and without a valid token, because the SDK's own localhost protection is disabled (see 0001). Owed to the tool layer (0006): register each tool and its JSON schema; reject unknown argument fields; show only the text of a `*tools.AgentError` and replace any other error with `internal error`; recover a panic in a tool (test with a store fake that panics, for every tool); test the bytes really sent against `tools.MaxResultBytes` (text content escapes the result again, an indenting encoder breaks the bound); decide whether repeated failure log lines need a rate bound, and whether a refused argument should leave a count or debug line without the argument (today it leaves no trace, by 0006). Deferred review nits: a real-store test that a reader succeeds while a second handle holds `BEGIN IMMEDIATE` (asked for `get_device` and `recent_events`); and whether an encode failure after the deadline should say `internal error` and not the timeout message. The schema for `recent_events` must include `before` (text, optional) and the description in `docs/decisions/tools/recent_events.md`.
7. Acting tools (add an `actions_ts` index in a new migration for the rate-limit queries, and assert in a test that `store.MinRetention` and pruning can never affect a rate-limit window): `label_device`, then `send_alert` (`alert.Notifier`), then `rescan_host` (`scan.Runner`, nmap XML fixtures). The runner takes `PrivateAddr.Addr()` and refuses `!IsValid()` in the one function that builds argv, with a test that `PrivateAddr{}` never reaches exec. `internal/alert` needs a test that a failed request never logs or returns the raw `*url.Error`: it embeds the full ntfy URL, and the topic is a secret.
8. `cmd/netwatch-mcp`: wiring (`clock.System{}`), health endpoint, structured logs. First real user of `internal/buildinfo`.
9. Collector: arp-scan loop writing `devices` and `events`. It must bound the `devices` table (never pruned; a host answering ARP from many spoofed MACs grows it and crowds real devices out of the 200-row list) and store only MACs that pass `netid.ParseMAC`, in the form `MAC.String()` gives. It must also bound the events one MAC can write per interval. It calls `Prune` under the rules in 0004 and stamps every row from the clock, never from network data. Decide here whether all-zero, broadcast and multicast MACs are recorded, and whether `Wait`-based loop drift is acceptable or `Clock` needs a ticker. The per-interval bound also bounds the cost of paging `recent_events`: a page re-walks the events sharing the cursor's second (`docs/decisions/tools/recent_events.md`, cost of a page).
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
