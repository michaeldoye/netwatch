# 0006: The tool layer and `list_devices`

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

## Not done here

Registration with the SDK, the JSON schema the agent sees, panic recovery at the handler boundary and rejection of unknown argument fields belong to `internal/mcpserver`.
