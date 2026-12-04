---
name: port-from-python
description: Port one piece of the Python prototype (reference/netwatch_mcp.py) to Go with behavioural parity. Use when implementing any store query, MCP tool, validator, the auth middleware or the schema that already exists in the prototype.
argument-hint: "[tool or component name, e.g. list_devices]"
---

# Port from the Python prototype

`reference/netwatch_mcp.py` is the specification for behaviour. It is not a template for structure: the Go version is split into packages, validated types and interfaces as `CLAUDE.md` describes.

Port **$ARGUMENTS** as one slice.

## Steps

1. **Read only the relevant part** of the prototype: the function, the helpers it calls, and the tables it touches. Do not load the whole file.

2. **Write the behaviour contract** as a short list before writing code: inputs and their validation, outputs and their shape, every error message the agent can see, limits, side effects, ordering.

3. **Decide what must not be ported as-is.** See the table below. Where the Go version is stricter than the prototype, that is intended: note it in the contract.

4. **Write the Go tests from the contract first**, including the attack and failure cases from `.claude/rules/testing.md`. Watch them fail.

5. **Implement** in the package the layout assigns. Queries go in `internal/store`, tool logic in `internal/tools`, validation in validated types.

6. **Gate, review, commit**, then update the parity table in `docs/HANDOFF.md`.

## Parity table

| Prototype | Go | Notes |
| --- | --- | --- |
| `SCHEMA` | `internal/store` migrations | Same tables and columns, so collectors and server agree. Add `schema_version`. Add retention for `events`, `checks`, `dns_queries`, `actions`. |
| `db()`, `rows()`, `execute()` | `store.Store` methods | One method per query. WAL, busy timeout, foreign keys. Context on every call. |
| `norm_mac` | `MAC` validated type | Same accepted forms (`aa:bb..`, `AA-BB..`). Fuzz it. |
| `since(hours)` | clamp helper | Same clamp: 0 to 30 days. Uses injected clock. |
| `list_devices` | tool | Same statuses. "Online" is seen within 10 minutes. Cap of 200 rows. The prototype interpolates the cutoff into SQL: use a placeholder. |
| `get_device` | tool | Device, ports, last 20 events. |
| `recent_events` | tool | Optional type filter becomes a closed enum. |
| `uptime_summary` | tool | Same aggregates. |
| `dns_summary` | tool | `top` clamped 1 to 100. |
| `rescan_host` | tool + `scan.Runner` | Stricter: `net/netip`, IPv4 only, private, inside the configured prefix. Audit row before scanning. Rate limit of 5 minutes per host must survive restart. Fixed flags: `-sT -F -Pn --host-timeout 45s -oX -`. XML read through a size limit. Replace ports atomically. |
| `label_device` | tool | Label capped at 80 characters, control characters stripped. |
| `send_alert` | tool + `alert.Notifier` | 10 per hour. Title 120, body 2000 characters. Header values sanitised. Client timeout. |
| `BearerAuth` | `mcpserver` middleware | Constant-time compare. 401 before reading the body. |
| `TransportSecuritySettings(allowed_hosts)` | Host allowlist middleware | Loopback hosts plus `NETWATCH_PUBLIC_HOST`. |
| `ToolError` messages | deliberate agent-facing errors | Keep the same wording where it exists: the agent's behaviour depends on it. |
| env config | `internal/config` | Same variable names. Validate everything at startup and fail fast. |

## Known gaps in the prototype to close, not copy

- The nmap XML parsing and alert delivery were never run. Treat both as new code: build fixtures and test thoroughly.
- It has no retention, no graceful shutdown, no structured logs, no health check and no migrations.
- It trusts `label` and alert text more than it should.
- It has no tests. Parity is defined by the contract you write in step 2, so write it carefully and show it to the user when anything is ambiguous.
