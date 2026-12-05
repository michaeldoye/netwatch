# Gotchas

Things that cost time once and will again. `docs/HANDOFF.md` repeats only the ones that bite in every session. Add to this file at a handoff; delete an entry when its cause is gone.

- `go` is at `/opt/homebrew/bin/go` and is not on the shell PATH in Claude's Bash tool. Prefix commands with `export PATH=/opt/homebrew/bin:$PATH`. The hooks do find it.
- If golangci-lint is reported as not installed, the pinned tool failed to build: run `go tool -modfile=tools/go.mod -n golangci-lint` to see why. On 2026-12-05 the cause was Xcode 26.2 (the active developer directory) linking against the newer Command Line Tools SDK; updating Xcode to 27.2 and accepting its licence fixed it.
- The gate walks the file tree, not only the Go module: gofmt and gosec read every `*.go` file. That is why the Go prototype is stored as `.txt`.
- The per-file vet hook runs after each write, so writing a test before its code reports "undefined". That is the expected red step.
- The Write and Edit tools turn a `\uXXXX` escape in a Go string, raw strings included, into the literal character. Write byte escapes such as `\xe2\x80\x8b`, avoid `<`, `>` and `&` in expected JSON, and check with `LC_ALL=C grep -n -P '[^\x00-\x7f]' file.go`.
- Tests that assert "the error does not echo the rejected value" by substring trip on short values. Compare against the fixed message exactly.
- database/sql rolls a cancelled transaction back on its own goroutine, so the write lock can outlive the cancelled call by a moment. A test that opens a second raw handle straight afterwards needs `_pragma=busy_timeout(...)`.
- `ts` columns have integer affinity but no type check: read them with `CAST(ts AS INTEGER)`.
- `clock.Fake.Wait` never blocks and does not move context deadlines. A test that needs a wait interrupted partway supplies its own `Clock` (`scriptedClock` in `internal/store`).
- `.env*` files are denied to Claude for reading and writing, including `.env.example`. Never `git add -A`; add files by name.
- Store transactions take the write lock at `BEGIN`. A transaction that only reads must use `sql.TxOptions{ReadOnly: true}`.
- `store.Close` does not wait for work in flight. Shutdown code must stop every user of the store first.
- A test that needs separate processes re-executes the test binary (`TestHelperOpen`). Under `-race` each helper takes about 0.3 s to start.
- The harness blocks `nmap`, `arp-scan`, `curl`, `sudo` and force pushes, and asks before `go get`. Tests use fakes and fixtures.
- golangci-lint's `tparallel` fails a parallel test whose subtests are not parallel.
- `Store.afterDeviceRow` is a test-only hook that runs between the reads of `GetDevice`.
- SQLite `substr()` on text stops at the first NUL byte and still builds the whole value first. Accepted.
- To check that a test can fail, break the code with a `perl -pi` one-liner on a backed-up copy, run the test, restore, and `cmp` the restored file. A mutation that does not compile proves nothing: read the output. A reviewer's throwaway probe test may be left behind: check `git status` before the gate.
- The remote `origin` is the private repository `github.com/michaeldoye/netwatch`, from the personal `gh` account. A work account is also on this machine: check `gh auth status` before a push. Pushing is not automatic: ask first.
- GoLand has no Go SDK configured, so its diagnostics are noise. Trust the gate.
