---
paths:
  - "**/*_test.go"
  - "**/testdata/**"
---

# Testing standards

## What every package needs

- Table-driven tests with named cases: the happy path, every error branch, and the boundaries (empty, one, maximum, maximum plus one).
- `t.Parallel()` wherever the test owns all its state. `-race` is always on.
- Tests assert behaviour through the package's public API. Test unexported functions only when the logic is intricate.
- Failure messages state what was expected and what was got, with the input.

## Fakes, not mocks

- External effects sit behind small interfaces: `Runner` for nmap and arp-scan, `Clock` for time, `Notifier` for alerts.
- Tests use hand-written fakes that record calls and return scripted results, including errors, timeouts and garbage.
- The store is tested against real SQLite in `t.TempDir()`, never mocked.
- HTTP is tested with `httptest.Server` and `httptest.NewRecorder`. No test touches a real network.
- Fixtures are real captured output (nmap XML, arp-scan lines) in `testdata/`, including malformed and truncated samples.

## Fuzzing

- Every function that parses or validates untrusted input has a `FuzzXxx` target: MAC normalisation, IP and subnet checks, nmap XML, arp-scan output, DNS log lines, tool arguments.
- A fuzz target asserts invariants, not outputs: no panic, output within size caps, an accepted value round-trips.
- Any crasher found is committed to `testdata/fuzz/` so it becomes a permanent regression test.

## Security tests

Each security invariant in CLAUDE.md has at least one test that attacks it:

- Missing, wrong, and near-miss tokens get 401, and comparison is constant-time.
- A Host header not on the allowlist is rejected.
- `rescan_host` refuses public addresses, addresses outside the subnet, hostnames, and strings with shell or option characters (`; | $( ) -oN`).
- Input containing SQL metacharacters is stored and returned verbatim, and changes nothing else.
- Oversized bodies, oversized XML, and oversized strings are rejected or capped.
- Rate limits hold across a process restart.
- An acting tool that fails still leaves its audit row.

## Resilience tests

- Context cancelled before and during each I/O call: the call returns promptly with the context error and leaks nothing.
- Runner hangs: the deadline fires and the process is killed.
- Database locked or closed mid-operation: a clear error, no partial write.
- Process killed between steps: restart leaves consistent data (test by simulating a crash between transactions).
- Graceful shutdown completes in-flight requests and exits within the deadline.

## Never

- `time.Sleep` in a test. Use the fake clock or wait on a channel with a timeout.
- A test that passes when the code under test is deleted.
- `t.Skip` without the user's approval and a linked reason.
- Order-dependent tests, shared temp paths, or reliance on the developer's environment.
