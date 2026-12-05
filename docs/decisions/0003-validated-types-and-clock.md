# 0003: Validated identifiers and the injected clock

Date: 2026-12-05. Status: accepted.

## Context

Slice 4 ports `norm_mac` and the address check in `rescan_host` from the prototype, and introduces the clock every later slice depends on. Where the Go version differs from the prototype it is listed here so nobody "fixes" it back to parity.

## Decisions

**`internal/netid`**

| Type | Rule | Difference from the prototype |
| --- | --- | --- |
| `MAC` | Six hex pairs, `:` or `-` (mixed allowed), any case, surrounding whitespace trimmed. Stored form is lower case with colons. | Input over 64 bytes is rejected before trimming. Python's `strip` also removes `0x1c` to `0x1f`; Go's does not. |
| `PrivateAddr` | One dotted-quad IPv4 address, RFC 1918, inside the configured prefix. | The prototype took any address inside the subnet, including IPv6. Hostnames, ranges, lists, mapped IPv6 and a leading `-` are rejected by `net/netip`. |

- Errors are fixed sentinels (`ErrInvalidMAC`, `ErrInvalidAddr`, `ErrOutsideSubnet`, `ErrNotPrivate`) and never repeat the input. The prototype echoed it (`not a MAC address: '...'`). The tool layer maps the sentinels to agent-facing wording.
- The zero value of each type is not an identifier: `IsValid()` is false and `String()` gives a placeholder that does not parse. The parsed address `00:00:00:00:00:00` is valid and distinct from the zero `MAC`. Any code that stores, looks up or scans must check `IsValid()` at the point it acts.
- The subnet's network and broadcast addresses are accepted, as in the prototype. All-zero, broadcast and multicast MACs are accepted by the type; whether the collector records them is decided in slice 9.

**`internal/clock`**

- `Clock` has `Now()` and `Wait(ctx, d)`. `System` is the real one. `Fake` moves only when told and its `Wait` returns at once, recording the duration. There is no ticker: a loop built on `Wait(interval)` drifts by the length of its cycle, which is acceptable for a collector (revisit in slice 9 if not).
- The interface lives beside its implementations, not in each consumer, because every package that does I/O needs the same one.

**Lint (`forbidigo` in `.golangci.yml`, type-aware so an import alias is no escape)**

- `time.Sleep` is banned everywhere except `internal/clock/clock.go`, tests included.
- `time.Now`, `Since`, `Until`, `After`, `AfterFunc`, `Tick`, `NewTimer`, `NewTicker` are banned in production code. Tests may use them to time real work or bound a wait on a channel.
- `clock.NewFake` is banned outside tests: a fake clock in a binary freezes time and turns every backoff into a hot loop.
- Verified 2026-12-05 with a throwaway package containing each violation (direct, aliased, and as a function value): every one was reported, and `clock.go` was not.

## Consequences

- No new dependency: `forbidigo` ships inside golangci-lint, already pinned in `tools/go.mod`.
- `store.Open` takes a `clock.Clock`. A nil interface is rejected; a nil pointer inside one is a programming error.
