# Handoff

Written: YYYY-MM-DD HH:MM by Claude Code. Branch: `<branch>`. Last commit: `<sha> <subject>`.

Keep this file under 7000 bytes: the session-start hook cuts it there. It holds state in one line per item. The detail is in `docs/BACKLOG.md` (queue requirements, open questions, unverified assumptions) and `docs/GOTCHAS.md`: read the relevant part before starting an item, and update those files, not this one, when detail is learned.

## Next action

One concrete step: the file, the function or test, and what "done" looks like.

## In progress

The slice being worked on and its acceptance criteria.

Uncommitted changes:

- `path/to/file.go`: what is done, what is missing.

Failing right now (exact output, trimmed):

```
<output, or "nothing failing">
```

## Gate status

- Quick gate: pass | fail (verified this session | not re-verified)
- Full gate: pass | fail (verified this session | not re-verified)
- Coverage: NN%

## Done

- One line per finished slice that the next work depends on.

## Queue

One line each. The requirements each item must meet are in `docs/BACKLOG.md` under the same number: read them before starting the item.

1. The next slice after the current one.
2. ...

## Open questions for the user

One line each, and whether any blocks the next action. Full wording in `docs/BACKLOG.md`.

- Question, and what is blocked on it.

## Unverified assumptions

Only the ones that gate upcoming work, with the item they gate. The full list is in `docs/BACKLOG.md`.

- Assumption, and how to verify it.

## Gotchas

Only the ones that bite in every session. The rest go in `docs/GOTCHAS.md`.

- Things that cost time this session and will again.

## Pointers

- Decisions: `docs/decisions/` (`tools/` holds one spec per MCP tool)
- Backlog detail: `docs/BACKLOG.md`. Gotchas: `docs/GOTCHAS.md`.
- Background: `docs/BRIEF.md`
