# Netwatch

A home-network monitor. Go collectors on a Raspberry Pi record facts into SQLite; a Go MCP server exposes that data, plus three narrow actions, to a Claude Managed Agent that interprets changes and alerts the owner.

This is a Go port of a working Python prototype (`reference/netwatch_mcp.py`). The prototype is the behavioural spec. Background, architecture and the agent definition are in `docs`. Current state is in `../docs`, which is loaded into every session automatically.

**Priorities, in order: security, correctness, resilience, clarity.** This runs unattended on a home network and hands data to an AI agent. A missing feature is acceptable. An unsafe or untested one is not.

## Layout (target)

```
cmd/netwatch-mcp/         MCP server binary
cmd/netwatch-collector/   collector binary (arp-scan, ping checks, DNS import)
internal/config/          env parsing and validation, fails fast at startup
internal/store/           SQLite schema, migrations, all queries
internal/mcpserver/       transport, auth, host allowlist, tool registration
internal/tools/           one file per MCP tool, pure logic over store + runners
internal/scan/            nmap and arp-scan runners behind interfaces, XML parsing
internal/alert/           ntfy client
internal/ratelimit/       persistent rate limits
reference/                Python prototype (read-only spec), earlier Go port as *.txt
tools/                    go.mod pinning the dev tools
docs/                     BRIEF.md, HANDOFF.md (state, loaded every session), BACKLOG.md (detail behind
                          the handoff), GOTCHAS.md, decisions/ (tools/ has one spec per MCP tool),
                          threat-model.md
deploy/                   systemd units
```

## Stack decisions

- Standard library first: `net/http`, `log/slog`, `encoding/xml`, `os/exec`, `crypto/subtle`.
- SQLite through a pure-Go driver (`modernc.org/sqlite`), so the binary cross-compiles to arm64 without cgo. WAL mode and a busy timeout are always set.
- MCP through the official Go SDK. Confirm the module path and current API with the `researcher` agent before the first use: do not write SDK calls from memory.
- Every new dependency needs the user's approval (`go get` prompts) and a line in `docs` saying why the standard library was not enough.
- Dev tools (staticcheck, golangci-lint, gosec, govulncheck) are pinned as `tool` directives in `tools/go.mod`, a separate module so they never affect the shipped dependency graph (`docs/decisions/0001-stack.md`).

## Commands

- `.claude/scripts/check.sh --quick`: format, build, vet, race tests. Runs automatically before a turn can end.
- `.claude`: the full gate. Adds module hygiene, staticcheck, golangci-lint, gosec, govulncheck and an 85% coverage floor. Must pass before every commit.
- `.claude/scripts/check.sh --fuzz`: full gate plus a short run of every fuzz target. Run before merging parser or validator changes.
- `go test -race -run TestName ./internal/store/`: one test.

`make check` and CI must call the same script, so there is one definition of "passing".

## How to work

1. **One vertical slice at a time.** A slice is one behaviour, end to end, small enough to finish and commit well inside one session. Say what the slice is before starting.
2. **Test first.** Write the failing test, watch it fail for the right reason, then implement. For ported behaviour, the test encodes what the Python prototype does.
3. **Gate, review, commit.** Run the full gate, then `/review-change`. Fix every blocker. Commit with a conventional message (`feat(store): ...`). Never commit on a red gate.
4. **Verify before you assert.** If you have not run it or read it in this session, say it is unverified. Never report a check as passing unless you ran it and saw it pass.
5. **Stop and ask** before: adding a dependency, changing a security invariant, changing the SQLite schema in a way that loses data, weakening any check, or anything touching a real network or the Pi.

## Security invariants

These are not negotiable. A change that breaks one is wrong even if the tests pass. Detail and rationale: `.claude` and `../docs`.

- The server binds to loopback by default and rejects requests whose Host header is not on the allowlist.
- Every request needs the bearer token, compared in constant time. The server refuses to start with a token under 32 characters.
- All SQL uses placeholders. No query is ever built from strings.
- No shell, ever. External binaries run with a fixed argument list and a context deadline.
- `rescan_host` only accepts an address inside the configured private subnet, with one fixed scan profile and a rate limit.
- Everything that came from the network (hostnames, vendor strings, domains, labels) is untrusted data: size-capped, never interpreted, never used to build commands, paths, queries or URLs.
- Outbound requests go only to URLs from configuration. No tool accepts a URL.
- Every acting tool call writes an audit row before it acts.
- Secrets come from the environment, are never logged, and never appear in errors returned to the agent.
- Tool results are size-capped. Errors returned to the agent are deliberate messages, not raw internal errors.

## Resilience rules

- Every I/O call takes a `context.Context` with a deadline. No unbounded waits, reads, retries or goroutines.
- Both binaries shut down cleanly on SIGTERM and are safe to kill at any instant: writes are transactional, collectors are idempotent.
- Retries are bounded, with backoff and jitter, and only for errors that can succeed on retry.
- A failure in one collector or one tool never takes down the process. Recover at goroutine and handler boundaries, log, continue.
- Time and randomness are injected so tests never sleep and never flake.

## Testing rules

Detail: `.claude`.

- No behaviour without a test. No bug fix without a test that failed first.
- Table-driven tests, `-race` always, temp-dir SQLite, `httptest` for HTTP, fake runners for nmap and arp-scan with recorded fixtures in `testdata/`.
- Every parser and every validator of untrusted input has a fuzz target.
- Security invariants each have a test that tries to break them.
- Never skip, delete or weaken a test to get to green. If a test is wrong, say why and fix the test.

## Context and handoff

The context window is a budget. The status line shows usage, and a hook will tell you when to act: follow it immediately, it outranks the task in progress.

- **From 60%:** finish the current slice and start nothing new.
- **At 75%:** bring the tree to a consistent state, run the `handoff` skill to rewrite `docs`, and ask the user to run `/clear`. Do not wait for compaction.
- **Always:** hand exploration, doc lookups and reviews to subagents so their reading stays out of this context. Read files in ranges, not whole. Do not paste long output back.
- Write the handoff at the end of every session and after every commit that changes project state, not only when context is short.
- `docs` holds state (what is done, in progress, next). Lasting knowledge goes in `../docs` or the rules, not the handoff.

## Compact instructions

If this conversation is compacted, the summary must keep: the slice in progress and its acceptance criteria, every uncommitted file and why it changed, unresolved failing output verbatim, decisions made with their reasons, what was verified versus assumed, and the exact next step. Then update `docs` before doing anything else.

## Subagents and skills

- `researcher`: looks up SDK and platform docs, returns a short cited answer.
- `go-reviewer`, `security-auditor`, `resilience-reviewer`: read-only reviewers, run together by `/review-change`.
- `test-engineer`: writes and strengthens tests for a named package.
- Skills: `/handoff`, `/quality-gate`, `/review-change`, `/port-from-python`, `/add-mcp-tool`.
