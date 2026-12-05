---
name: handoff
description: Rewrite docs/HANDOFF.md so a fresh session can continue with no other context. Use when the context guard says handoff is due, before /clear or /compact, at the end of a work session, after a commit that changes project state, or when the user says "handoff", "wrap up" or "save state".
allowed-tools: Read, Edit, Write, Bash(git status*), Bash(git diff*), Bash(git log*), Bash(git add docs/*), Bash(git commit -m *)
---

# Handoff

Write the project's state to `docs/HANDOFF.md`. The next session starts with only that file, `CLAUDE.md`, and the repository. Anything that is in your head and not in one of those is lost.

## Current git state

```!
git branch --show-current 2>/dev/null || true
git status --short 2>/dev/null | head -n 40 || true
git log --oneline -n 8 2>/dev/null || true
```

## Steps

1. **Reach a consistent state, cheaply.** If a test is one small edit from passing, make it. Otherwise stop where you are. Do not start anything new, and if context is critical do not run more checks: record the state as it is.

2. **Rewrite `docs/HANDOFF.md` from [template.md](template.md).** Replace the whole file. Rules:
   - Under 7000 bytes and 120 lines. The file is loaded into every session, so every line costs context, and the session-start hook cuts it at 7000 bytes: check with `wc -c docs/HANDOFF.md` before committing.
   - One line per queue item, open question and gotcha. The detail lives in `docs/BACKLOG.md` (queue requirements, open questions, unverified assumptions, under the same item numbers) and `docs/GOTCHAS.md`. Update those files in the same handoff: add what was learned, remove what is finished or no longer true.
   - Facts only. Mark each claim about passing checks as *verified this session* or *not re-verified*.
   - Uncommitted work is listed file by file with what is done and what is missing.
   - Failing output is quoted exactly, trimmed to the lines that matter.
   - "Next" is one concrete first action, specific enough to start without re-reading the code: the file, the function, the test to write.
   - No history. Finished slices become one line under Done, or disappear once the next slice builds on them.

3. **Move lasting knowledge out of the handoff.**
   - A decision with a reason: `docs/decisions/NNNN-short-title.md` (context, decision, consequences, ten lines).
   - A rule every session must follow: propose the edit to `CLAUDE.md` or `.claude/rules/` to the user.
   - A verified fact about an external API: `docs/decisions/` too, with its source.
   - The spec of an MCP tool: its own file, `docs/decisions/tools/<tool>.md`, listed in `0006-tool-layer.md`.
   - A requirement a later queue item must meet: `docs/BACKLOG.md`, under that item.
   - Something that cost time and will again: `docs/GOTCHAS.md`.
   The handoff links to these. It does not repeat them.

4. **Commit the handoff** if the tree is otherwise clean or the user has asked for work-in-progress commits: `git add docs/ && git commit -m "docs: handoff"` (this takes `docs/BACKLOG.md` and `docs/GOTCHAS.md` with it). If there is uncommitted code, do not commit it just to tidy up: leave it and describe it.

5. **Tell the user**, in two lines: what state things are in, and to run `/clear` to continue in a fresh session (the handoff loads automatically). Then stop. Do not begin the next task in this session.

## Quality bar

Read the finished file as if you had never seen this project. Could you start the next action in under two minutes? If you would need to ask a question, the answer belongs in the file.
