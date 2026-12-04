---
name: review-change
description: Review the current change with the three read-only reviewers (code, security, resilience) before committing. Use after the quality gate passes and before every commit, and when the user asks for a review of the current work.
argument-hint: "[git ref to diff against, default HEAD]"
---

# Review the change

Reviews run in subagents so their reading stays out of this context. Only their findings come back.

## Steps

1. **Confirm the gate is green.** If `.claude/scripts/check.sh` has not passed on the current tree in this session, run the `quality-gate` skill first. Reviewers should not spend effort on what a linter would catch.

2. **Describe the change in three lines:** what it does, which files, and which security invariants or failure modes it could affect. The base to diff against is `$ARGUMENTS`, or `HEAD` if none was given.

3. **Launch the reviewers in parallel**, in a single message, each with the same three-line description and the base ref:
   - `go-reviewer`: always.
   - `security-auditor`: whenever anything under `cmd/`, `internal/` or `deploy/` changed, or `../../../go.mod` changed.
   - `resilience-reviewer`: whenever the change does I/O, touches the store, runs a binary, starts a goroutine, or changes startup or shutdown.

   For a change to docs or tests only, `go-reviewer` alone is enough.

4. **Collate.** Merge the three reports into one list, most severe first, with duplicates removed. Show the user the verdicts and the list.

5. **Act on the findings.**
   - Every blocker, critical and high finding is fixed before commit, with a test that fails without the fix.
   - Should-fix and medium findings are fixed now unless the user agrees to defer them. Deferred ones go into `docs/HANDOFF.md` under Queue.
   - If you disagree with a finding, do not silently drop it. Show the user the finding and your reasoning.

6. **Re-verify.** After fixes, run the full gate again. If the fixes were more than trivial, re-run the reviewer whose findings you addressed.

7. **Report:** verdicts, what was fixed, what was deferred and why. Then the change is ready to commit.

## Do not

- Review your own change in this context instead of delegating. The point is an independent read.
- Tell a reviewer what you expect it to conclude.
- Commit with an unresolved blocker.
