# Tool: `list_devices`

Part of decision 0006. The rules every tool keeps, and the four shared error messages, are in [`../0006-tool-layer.md`](../0006-tool-layer.md); "0006" below means that file.

- **Description for the agent:** "List known devices. 'online' means seen in the last 10 minutes; 'untrusted' means nobody has marked the device as trusted yet." (the prototype's wording).
- **Argument:** `status`, text, one of `all`, `online`, `offline`, `untrusted`, exact match. Absent or empty means `all`, the prototype's default.
- **Output:** `{"devices": [...], "truncated": bool}`. Each device: `mac`, `ip`, `hostname`, `vendor`, `label` (text, empty when unknown), `trusted` (bool), `first_seen`, `last_seen` (RFC 3339, UTC). Newest `last_seen` first. At most 200 rows and `MaxResultBytes`. `devices` is never null.
- **Differences from the prototype:** it returned a bare list, unknown text as null, `trusted` as 0 or 1 and times as Unix seconds. The object is needed to carry `truncated`.
- **Errors:** `status must be one of: all, online, offline, untrusted`, plus the shared four.
- **Side effects:** none. No audit row, no rate limit: it reads only.
- **Worst case for a hostile caller with a valid token:** it reads the inventory, which the token is meant to allow, and can ask as often as the transport lets it. Each call costs one bounded query (200 rows) and at most 256 KiB. A hostile device can place text in `hostname` and `vendor`; it arrives as cleaned, capped data fields.
