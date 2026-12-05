# 0004: Retention

Date: 2026-12-05. Status: accepted. The two owner decisions below were made in session on 2026-12-05.

## Context

The prototype never deletes anything. On a Raspberry Pi's storage that ends with a full disk, so the Go store prunes history (`store.Prune`, slice 4b). Pruning is the only code that deletes rows, which makes its limits a security matter.

## Decisions

- **Pruned tables and default periods:** `events` 90 days, `checks` 30 days, `dns_queries` 14 days (`store.DefaultRetention`). DNS history is the largest table and the most private, so it is kept the shortest time. The periods were proposed by Claude and not individually confirmed by the owner: change them in one place.
- **`actions` is never pruned (owner's decision).** It is the audit trail, and `.claude/rules/security.md` says the audit table is append-only. It also holds the rows rate limits count. It grows slowly because every acting tool is rate-limited. `devices` and `ports` are inventory and are not pruned either.
- **No period under 24 hours** (`store.MinRetention`). A zero value or a typo cannot empty a table.
- **One call removes at most 7 days of history per table, counted from the table's oldest row (owner's decision; `store.MaxPruneStep`).** The Pi has no hardware clock and takes its time from unauthenticated NTP, which a device on the LAN can spoof. Without the limit, a clock pushed a year ahead would make the next prune delete everything. With it, each call loses one step, and the audit trail is untouched. The limit does not detect a bad clock, and it bounds a call, not a span of time: how fast history can be lost depends on how often the caller prunes (see Consequences).
- **Batches, not one transaction.** Each `DELETE` removes at most 5,000 rows and commits on its own. After a full batch Prune waits 200 ms, and it runs at most 100 batches per table per call. A single transaction over a large backlog held the write lock long enough to starve the other process: a review probe on a Mac measured a second writer waiting up to 2.5 s during a 5 s back-to-back prune of 3.3 million rows, and the Pi's SD card is far slower than that against a 10 s busy timeout. The pause is longer than the 100 ms ceiling of SQLite's busy-handler sleep, so a waiting writer gets a turn. Tables may be pruned to different points after a failure; that is harmless because pruning is idempotent.

## Consequences

- **Requirements on the caller (the collector, slice 9).** Prune about once a day, at a minimum interval it enforces itself, and never at startup: a restart loop must not become a prune loop. Under a clock spoofed a year ahead, daily pruning loses all DNS history in 2 days, checks in 5 and events in 13; hourly pruning would lose them in as many hours. Give each call a deadline sized from a measurement on the Pi (the pauses alone are up to 20 s per table, before the deletes and any wait for the lock), recover from panics, and log the `Pruned` counts.
- A large backlog (a database adopted from the prototype) clears over many calls: a year of history is about 52, so about two months at one a day. Growth stops at once all the same, because freed pages are reused.
- One call removes at most 500,000 rows per table, so retention alone is not a bound on disk use. The DNS import (slice 11) must cap what it ingests per interval.
- A failure in one table does not stop the others. A locked database or an ended context stops the whole call.
- A REAL timestamp in an adopted database is pruned like any number. A TEXT one is never pruned and never blocks pruning.
- Pruning frees pages for reuse but does not shrink the file. An adopted database stays its size unless the owner runs `VACUUM` by hand.
- Rows whose `ts` is in the future are never pruned. Collectors must stamp rows from the clock, never from network data.
- `actions` has no index on `ts`. The rate-limit slice should add `actions_ts` in a new migration for its own queries.
