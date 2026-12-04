---
name: quality-gate
description: Run the full Netwatch quality gate and fix what it finds. Use before every commit, when the user asks to run checks, lint, tests or the gate, and after any change to go.mod.
argument-hint: "[--quick|--fuzz]"
allowed-tools: Bash(.claude/scripts/check.sh*), Bash(go test *), Bash(go vet *), Bash(go build *), Bash(gofmt *), Bash(go mod tidy*)
---

# Quality gate

Run:

```
.claude/scripts/check.sh $ARGUMENTS
```

With no argument this is the full gate: gofmt, build, vet, tidy and verified modules, race tests with an 85% coverage floor, staticcheck, golangci-lint, gosec, govulncheck. `--quick` stops after the race tests. `--fuzz` adds a short run of every fuzz target.

## If it fails

Fix the cause, then run the whole gate again. Repeat until it prints `QUALITY GATE PASSED`.

Work through failures in the order the script reports them, because later steps often fail only as a consequence of earlier ones.

**Fix the code, not the gate.** These are never acceptable ways to get to green:

- adding `//nolint`, `#nosec`, or an exclusion to `.golangci.yml`
- skipping, deleting or loosening a test
- lowering the coverage floor or excluding a package from it
- editing `.claude/scripts/check.sh`
- writing tests that execute code without asserting anything, to raise coverage

If you believe a finding is a false positive, stop and show the user the finding, the code, and your reasoning. The user decides.

## Specific failures

- **A tool is not installed.** Tools are pinned as `tool` directives in `../../../go.mod`. Adding one is a dependency change: ask the user, then `go get -tool <module>@<version>` with an exact version.
- **No `.golangci.yml`.** Create one that enables at least: errcheck, govet, staticcheck, ineffassign, unused, gosec, bodyclose, contextcheck, noctx, errorlint, sqlclosecheck, rowserrcheck, gocritic, revive, misspell. Show it to the user.
- **govulncheck reports a vulnerability.** Report the ID, the affected call path, and the fixed version. Upgrading is a dependency change: ask first.
- **Coverage below the floor.** Find the uncovered branches with `go tool cover -func`, then write tests for real behaviour in them, error paths first. Use the `test-engineer` agent for a whole package.
- **A race is detected.** This is a correctness bug. Fix the shared state. Never rerun to see if it goes away.
- **A flaky test.** A test that fails one run in many is broken. Find the nondeterminism (time, ordering, shared state) and remove it.

## Report

When it passes, report in three lines: that the full gate passed, the coverage figure, and anything you changed to get there. If you stopped without a pass, say so plainly and quote the failing output.
