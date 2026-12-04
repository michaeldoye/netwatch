#!/usr/bin/env bash
# Runs on UserPromptSubmit and PostToolBatch. Tells Claude to wrap up, then to
# hand off, before the context window reaches auto-compaction.
#
# Usage comes from the file statusline.sh writes. If that is missing (headless
# runs have no status line) it falls back to an estimate from the transcript.
# This hook never blocks: on any problem it exits 0 silently.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
have_jq || exit 0

# Subagents have their own context windows; only guard the main session.
[ -n "$(jq -r '.agent_id // empty' <<<"$input")" ] && exit 0

event=$(jq -r '.hook_event_name // "UserPromptSubmit"' <<<"$input")
sid=$(safe_id "$(jq -r '.session_id // empty' <<<"$input")")
transcript=$(jq -r '.transcript_path // empty' <<<"$input")
[ -n "$sid" ] || exit 0

dir_state=$(state_dir)
now=$(date +%s)
pct=""

# 1. Preferred source: the status line's reading, if it is recent.
if [ -r "$dir_state/$sid.ctx" ]; then
  read -r seen_pct seen_at <"$dir_state/$sid.ctx"
  if [ -n "$seen_at" ] && [ $((now - seen_at)) -lt 1800 ]; then
    pct="$seen_pct"
  fi
fi

# 2. Fallback: last API usage recorded in the transcript, against the window.
if [ -z "$pct" ] && [ -r "$transcript" ]; then
  window="${CLAUDE_CODE_AUTO_COMPACT_WINDOW:-${NETWATCH_CONTEXT_WINDOW:-200000}}"
  tokens=$(tail -n 400 "$transcript" 2>/dev/null \
    | jq -R -r 'fromjson? | select(.isSidechain != true) | .message.usage? // empty
        | ((.input_tokens // 0) + (.cache_read_input_tokens // 0) + (.cache_creation_input_tokens // 0))' 2>/dev/null \
    | tail -n 1)
  if [ -n "$tokens" ] && [ "$tokens" -gt 0 ] 2>/dev/null; then
    pct=$((tokens * 100 / window))
  fi
fi

case "$pct" in '' | *[!0-9]*) exit 0 ;; esac

level=0
[ "$pct" -ge "$CTX_WARN" ] && level=1
[ "$pct" -ge "$CTX_HANDOFF" ] && level=2
[ "$pct" -ge "$CTX_CRITICAL" ] && level=3

notice="$dir_state/$sid.notice"   # "<level> <pct>" of the last message sent
crossed="$dir_state/$sid.crossed" # when the handoff threshold was first crossed

if [ "$level" -eq 0 ]; then
  rm -f "$notice" "$crossed" # usage dropped (compaction): start over
  exit 0
fi

last_level=0
last_pct=0
[ -r "$notice" ] && read -r last_level last_pct <"$notice"

if [ "$level" -ge 2 ] && [ ! -e "$crossed" ]; then
  printf '%s\n' "$now" >"$crossed"
fi

# Has docs/HANDOFF.md been rewritten since the threshold was crossed?
handoff_done=0
if [ -e "$crossed" ] && [ "$(mtime "$HANDOFF_FILE")" -gt "$(cat "$crossed")" ]; then
  handoff_done=1
fi

# Speak when the level rises, when usage has grown 5 points since the last
# message at handoff level, and on every user prompt once handoff is due.
speak=0
[ "$level" -gt "$last_level" ] && speak=1
[ "$level" -ge 2 ] && [ $((pct - last_pct)) -ge 5 ] && speak=1
[ "$level" -ge 2 ] && [ "$event" = "UserPromptSubmit" ] && speak=1
[ "$speak" -eq 1 ] || exit 0

if [ "$handoff_done" -eq 1 ]; then
  msg="Context is at ${pct}% of the compaction window and docs/HANDOFF.md is already up to date. Do not start new work in this session. Tell the user to run /clear so a fresh session can pick up from the handoff."
elif [ "$level" -eq 3 ]; then
  msg="CONTEXT CRITICAL: ${pct}% of the compaction window. Stop what you are doing now. Do not read more files or run more checks. Invoke the handoff skill immediately and write docs/HANDOFF.md, recording any unfinished or failing work exactly as it stands. Then tell the user to run /clear."
elif [ "$level" -eq 2 ]; then
  msg="Context is at ${pct}% of the compaction window: handoff is due. Finish only the smallest step that leaves the tree in a consistent state (no new files, no new tasks), then invoke the handoff skill to write docs/HANDOFF.md and tell the user to run /clear. Do this before anything else."
else
  msg="Context is at ${pct}% of the compaction window (handoff at ${CTX_HANDOFF}%). Start wrapping up: finish the current slice, do not begin another, and delegate any remaining exploration to subagents so it stays out of this context."
fi

printf '%s %s\n' "$level" "$pct" >"$notice"
emit_context "$event" "$msg"
exit 0
