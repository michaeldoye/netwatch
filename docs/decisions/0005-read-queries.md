# 0005: Read queries over the store

Date: 2026-12-05. Status: accepted. Written when the last of the five read queries (`dns_summary`) was ported.

## Context

The prototype's five read tools (`list_devices`, `get_device`, `recent_events`, `uptime_summary`, `dns_summary`) run SQL built from strings and return whatever is stored. The database may be adopted from the prototype, and most of its text was chosen by devices on the network. The Go store methods share the rules below; the tool layer builds on them.

## Decisions for every read query

- **Constant SQL.** Each query is a compile-time constant or a concatenation of constants. Values are placeholders.
- **Stored values are untrusted, whatever the column says.** Every column is cast in the projection and text is bounded with `substr`. Every string leaves through `cleanText` (valid UTF-8, no control, invisible or formatting characters, byte-capped). Every time leaves through `timeFromUnix` (clamped to 1970–9999 so JSON encoding cannot fail).
- **`ts <= 9223372036854775807` on every window.** SQLite sorts stored text and blobs above every number; the bound ends the index range before them, so a `ts` that is not a number is never read.
- **Bounded results with a signal.** Each list has a cap and the result says when the cap cut it (`truncated`, `PortsTruncated`, `Truncated`). Queries read one row past the cap to learn this.
- **Names are merged after cleaning.** Stored values that read the same after `cleanText` are one entry (`UptimeSummary`, `DNSSummary`), read from at most 1000 stored spellings.
- **Flags are numbers.** `ok` and `blocked` are true when the stored value is a number other than zero. NULL, text and blobs are false.
- **Windows** are clamped to 0 to 30 days (`MaxWindow`) from the store's clock. Rows stamped ahead of the clock count as recent, as in the prototype (open question in the handoff).
- **The store sets no deadline.** Every caller passes a context that has one.
- **A lookup by device takes `netid.MAC`** and refuses `!IsValid()` before any query. Stored MACs are compared byte for byte with the lower-case colon form, so the collector must store that form.

## Decisions specific to `dns_summary`

- **Two methods, no optional MAC:** `DNSSummary` and `DeviceDNSSummary`. The zero MAC can never mean "every device". The tool maps an absent `mac` argument to the first.
- **One statement, one pass.** A materialised CTE groups the window once; the totals and both lists read it. The prototype ran three queries. A test asserts the plan reads `dns_queries` once through `dns_ts`.
- **Blocked counts once.** The prototype summed the column for the total and matched `= 1` for the list; here both use "a non-zero number", so `Blocked` never exceeds `Queries`.
- **Domains are shown in lower case without a trailing dot** and merged that way, so a device cannot keep a name out of a list by varying its spelling (security review). They are not checked against the grammar of a DNS name on read: that belongs in the collector.
- **No `(mac, ts)` index yet.** A per-device summary reads the whole window, so it costs no more than a network summary, and an index on the largest table costs writes on the Pi's storage. Measured in review on a Mac with 3 million rows in the window: 4.8 s network-wide, 1.7 s for a device with no rows. Decide with the Pi benchmark.

## Consequences

- A large DNS window on the Pi may outrun a tool deadline. The tool layer owes a fixed deadline, a deliberate "try fewer hours" message, no retry on deadline, and a limit on concurrent summaries (each holds one of four connections).
- The three temp b-trees of a large summary may spill to disk: the service needs a writable temp directory (`PrivateTmp`).
- The SQL tie-break by stored domain within equal counts has no test that fails without it; it is kept so the rows a limit keeps are the same on every call.
