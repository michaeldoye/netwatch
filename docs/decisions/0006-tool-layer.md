# 0006: The tool layer, `list_devices`, `get_device` and `recent_events`

Date: 2026-12-05. Status: accepted, except the two values marked as Claude's proposal.

## Context

`internal/tools` holds one file per MCP tool: pure logic over the store and the runners. It does not import the MCP SDK. `internal/mcpserver` (a later slice) decodes the arguments, calls a method here, and encodes what comes back. The caller is an AI agent that may be steered by hostile data, so every tool treats its arguments as the worst a token holder can send.

## Rules for every tool

- **Arguments become validated types before anything else.** No raw string reaches the store or a runner.
- **Every call gets a deadline here** (`tools.DefaultTimeout`, 15 seconds, Claude's proposal; configurable up to `tools.MaxTimeout`, 2 minutes), whatever the caller's context has. The store sets none of its own.
- **Results are bounded in bytes as well as rows.** The marshalled result is at most `tools.MaxResultBytes` (256 KiB, Claude's proposal). `encoding/json` writes `<`, `>` and `&` as six bytes, so 200 hostile device rows would otherwise reach about 900 KB. Rows are kept from the front, in the store's order, until the budget is spent, and the result says that it was cut. The bound holds for `encoding/json` defaults only: an indenting encoder breaks it, and if the SDK also sends the result as text content the bytes on the wire double. `internal/mcpserver` must test the bytes it really sends. `fitRows` bounds one list and assumes a small envelope: a tool with untrusted strings outside its list, or with two lists, must budget them itself, and every tool has a test of its whole encoded result on a hostile worst case.
- **`truncated` reaches the agent**, whether the store's row cap or the byte budget cut the list.
- **Errors are `*tools.AgentError` and nothing else.** Each carries a fixed message written for the agent, as a literal in `tools`. The internal error is logged once, here, capped at 512 bytes, and never returned. `internal/mcpserver` shows the text of an `AgentError` and replaces anything else with the internal-error message.
- **Cancelled and timed out are read from the call's context, never from the error.** An error that only wraps a context error is an internal failure. A cancelled call is logged at INFO, so an acting tool abandoned partway leaves a trace. Runners and the alert client must still return errors free of secrets: the cap bounds size, not content.
- **Empty means default only for a read tool's filter.** An acting tool rejects an empty or absent enumeration: the agent must say what it wants done.
- **Nothing is retried.** A busy database is reported, not waited for.
- Untrusted strings are separate data fields, as the store returned them.

Fixed messages shared by the tools:

| Condition | Message |
| --- | --- |
| database locked (`store.ErrBusy`) | `the database is busy, try again in a moment` |
| deadline passed | `the request took too long and was stopped` |
| caller cancelled | `the request was cancelled` |
| anything else | `internal error` |

## `list_devices`

- **Description for the agent:** "List known devices. 'online' means seen in the last 10 minutes; 'untrusted' means nobody has marked the device as trusted yet." (the prototype's wording).
- **Argument:** `status`, text, one of `all`, `online`, `offline`, `untrusted`, exact match. Absent or empty means `all`, the prototype's default.
- **Output:** `{"devices": [...], "truncated": bool}`. Each device: `mac`, `ip`, `hostname`, `vendor`, `label` (text, empty when unknown), `trusted` (bool), `first_seen`, `last_seen` (RFC 3339, UTC). Newest `last_seen` first. At most 200 rows and `MaxResultBytes`. `devices` is never null.
- **Differences from the prototype:** it returned a bare list, unknown text as null, `trusted` as 0 or 1 and times as Unix seconds. The object is needed to carry `truncated`.
- **Errors:** `status must be one of: all, online, offline, untrusted`, plus the shared four.
- **Side effects:** none. No audit row, no rate limit: it reads only.
- **Worst case for a hostile caller with a valid token:** it reads the inventory, which the token is meant to allow, and can ask as often as the transport lets it. Each call costs one bounded query (200 rows) and at most 256 KiB. A hostile device can place text in `hostname` and `vendor`; it arrives as cleaned, capped data fields.

## `get_device`

Read-only, and already in the agent definition in `docs/BRIEF.md`. It answers what `list_devices` cannot: what one device has open and what it has done lately.

- **Description for the agent:** "Full record for one device: details, open ports from the last scan, and its 20 most recent events." (the prototype's wording).
- **Argument:** `mac`, text, required. Parsed with `netid.ParseMAC` before the store is reached: six hex pairs with colons or hyphens, either case, surrounding white space allowed, at most 64 bytes. Absent or empty is refused like any other non-address: there is no default device.
- **Output:** `{"device": {...}, "ports": [...], "ports_truncated": bool, "events": [...], "events_truncated": bool}`. `device` has the fields of a `list_devices` row. Each port: `port` (1 to 65535), `proto`, `service` (text), `scanned_at` (RFC 3339, UTC), by port number. Each event: `ts` (RFC 3339, UTC), `type`, `detail` (text), newest first. At most 200 ports and 20 events (the store's caps). Neither list is ever null.
- **Byte budget:** the whole result is at most `MaxResultBytes`. The device record is always whole (about 5 KB at the store's caps, all six-byte characters). The events are fitted first, into what the record leaves: they are the recent history the agent came for, and 20 at their caps come to about 72 KB, so they are only cut if the store's caps change. The ports get the rest: 200 at their caps come to about 185 KB, which with the rest is just over the budget, so only a device whose every port reports a hostile service name loses its highest-numbered ports, and `ports_truncated` says so. A device record that alone exceeds the budget means the store broke its caps and is an internal error.
- **Differences from the prototype:** types as for `list_devices` (RFC 3339 times, text never null, `trusted` a bool); the two `truncated` flags; ports capped at 200; the error messages are fixed and do not repeat the argument, where the prototype's `unknown device <mac>` did.
- **Errors:** `mac must be a MAC address such as aa:bb:cc:dd:ee:ff`; `unknown device: no device has that MAC address`; plus the shared four. Neither of the first two is logged: they are the agent's mistake, not a fault. `store.ErrDeviceNotFound` is mapped in the tool, not in `fail`, because only this tool (and later `label_device`) can meet it. `netid.ErrInvalidMAC` from the store is an internal error: the tool had already validated.
- **Side effects:** none. No audit row, no rate limit.
- **Worst case for a hostile caller with a valid token:** it reads one device's record, ports and last 20 events, all of which the token is meant to allow, and learns whether a MAC is known (as `list_devices` already tells it). Each call costs three bounded, indexed queries in one read snapshot and at most 256 KiB. A hostile device can place text in `hostname`, `vendor`, `service` and, through the collector, `detail`; it arrives as cleaned, capped data fields.

## `recent_events`

Read-only, and already in the agent definition in `docs/BRIEF.md`. It answers what the device tools cannot: what changed on the network lately, across every device.

- **Description for the agent:** "Events from the last N hours, newest first. Optional type filter: new_device, offline, online, ip_change, check_failed." (the prototype's wording).
- **Argument `hours`:** number, default 24. Absent and 0 both mean the default: the argument is a plain number, not a pointer, because a look-back of no length has no use and this way absent, `null` and 0 are one case, not three. Any other value is clamped by `store.WindowFromHours`, as the prototype's `since` did: negative (and not-a-number) to a window of no length, more than 720 to 30 days. A window of no length is not always empty: events stamped at or ahead of the store's clock are inside every window and come first (0005), so after a bad time sync such rows hold places in the list until real time passes them, and after the clock restarts behind real time new events are stamped old and a short `hours` misses them. No value of `hours` is refused. `uptime_summary` and `dns_summary` will take `hours` the same way (`lookBack` in `tools.go`).
- **Argument `type`:** text, one of `new_device`, `offline`, `online`, `ip_change`, `check_failed`, exact match, through `store.ParseEventType`. Absent or empty means every type (`store.EventAny`). There is no word for "every type": the prototype had none.
- **Output:** `{"events": [...], "truncated": bool}`. Each event: `id` (number), `ts` (RFC 3339, UTC), `type`, `mac`, `detail` (text, empty when the event has none), `known` (bool: a device with that MAC is on record), then that device's `ip`, `hostname`, `vendor`, `label` (text) and `trusted` (bool). When `known` is false the device fields are empty and `trusted` is false, and mean nothing. Newest first. At most 200 rows (the store's cap) and `MaxResultBytes`. `events` is never null.
- **Byte budget:** one list, fitted with `fitRows`. An event at the store's caps, all six-byte characters, is about 8 KB, so a hostile history is cut to about 31 events and `truncated` says so. 200 ordinary events come to well under the budget.
- **Known gap, to be closed by the next slice:** there is no way to page past a cut. The list is the newest rows that fit, and `hours` only moves the old edge of the window, so when `truncated` is true the older events in the window cannot be reached. A device that floods events (flapping, or rotating spoofed MACs) can push an earlier event, such as a real `new_device`, out of view; hostile-sized rows lower the bar from 200 to about 31. `truncated` makes the cut visible, and the row cap is the prototype's. Decided 2026-12-05 by the owner: commit the tool as it is and add a validated cursor argument next. The order is by time and then id, so the cursor must carry both.
- **Differences from the prototype:** types as for `list_devices` (RFC 3339 times, text never null, `trusted` a bool); `known` replaces the nulls of the prototype's LEFT JOIN; the object carries `truncated`; an unknown `type` is refused, where the prototype ran the query and returned nothing; `hours` of 0 is the default, where the prototype looked back no time at all.
- **Errors:** `type must be one of: new_device, offline, online, ip_change, check_failed`, plus the shared four. The first is not logged and does not repeat the argument. `store.ErrInvalidEventType` from the store is an internal error: the tool had already validated.
- **Side effects:** none. No audit row, no rate limit.
- **Worst case for a hostile caller with a valid token:** it reads up to 30 days of the event history, 200 events at a time, which the token is meant to allow. Each call costs one bounded, indexed query and at most 256 KiB. A hostile device can place text in `hostname`, `vendor` and, through the collector, `detail`; it arrives as cleaned, capped data fields. `type` and `mac` are stored text too and are treated the same way.

## Not done here

Registration with the SDK, the JSON schema the agent sees, panic recovery at the handler boundary and rejection of unknown argument fields belong to `internal/mcpserver`.
