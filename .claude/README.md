# The Netwatch harness

What each part of `.claude/` does. `CLAUDE.md` in the repository root holds the instructions; this file explains the machinery.

## Requirements

`bash`, `jq`, `git` and Go on the PATH. Run `chmod +x .claude/hooks/*.sh .claude/scripts/check.sh` if the executable bits were lost in transit.

## Enforced by hooks (`settings.json`, `hooks/`)

| Hook | Event | What it does |
| --- | --- | --- |
| `session-start.sh` | SessionStart | Loads `docs/HANDOFF.md` and git state into every new, resumed, cleared or compacted session. |
| `statusline.sh` | status line | Shows context usage and records it for the guard. |
| `context-guard.sh` | UserPromptSubmit, PostToolBatch | Tells Claude to wrap up at 60%, hand off at 75%, and stop at 88% of the compaction window. |
| `pre-compact.sh` | PreCompact | Saves git state to `.claude/state/` and tells the compaction summary what to keep. |
| `guard-bash.sh` | PreToolUse (Bash) | Blocks sudo, live scanning, force pushes, hook bypasses, secret reads. Asks before destructive git commands. |
| `guard-files.sh` | PreToolUse (Edit, Write) | Blocks writes to secrets and `go.sum`, secrets in content, shell exec, string-built SQL, bare `nolint`. Asks before harness changes, skipped tests and `panic`. |
| `go-check.sh` | PostToolUse (Edit, Write) | Runs gofmt and `go vet` on the package just edited. |
| `stop-gate.sh` | Stop | Refuses to end a turn while changed Go code fails the quick gate. Gives up after three attempts and reports to the user. |

## The quality gate (`scripts/check.sh`)

One script for the Stop hook, the skills, the Makefile and CI. `--quick` is format, build, vet and race tests. The default adds module hygiene, staticcheck, golangci-lint, gosec, govulncheck and the coverage floor. `--fuzz` adds the fuzz targets.

## Tuning

Set in `settings.json` under `env`, or in `settings.local.json` for yourself only:

- `NETWATCH_CTX_WARN`, `NETWATCH_CTX_HANDOFF`, `NETWATCH_CTX_CRITICAL`: context thresholds (60, 75, 88).
- `NETWATCH_COVERAGE_MIN`: coverage floor (85).
- `NETWATCH_CONTEXT_WINDOW`: window size in tokens for the transcript fallback, used only when no status line reading exists (200000).

## Guidance (not enforced)

- `rules`: Go, testing and security standards, loaded only when matching files are touched.
- `agents`: `researcher`, `go-reviewer`, `security-auditor`, `resilience-reviewer`, `test-engineer`.
- `skills`: `/handoff`, `/quality-gate`, `/review-change`, `/port-from-python`, `/add-mcp-tool`.

## Limits worth knowing

- Hooks do not receive context usage. The guard reads what the status line records, so it is exact in interactive terminal sessions. Without a status line it estimates from the transcript, which is approximate.
- Claude cannot run `/clear` itself. At handoff it writes the file and asks you to.
- The Bash guard matches command text. It is a seatbelt, not a sandbox: pair it with Claude Code's sandbox mode for real isolation.
- The project `statusLine` replaces a personal one while you work in this repository.
