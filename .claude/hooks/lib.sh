#!/usr/bin/env bash
# Shared helpers for the Netwatch hooks. Sourced, never executed.

# Thresholds, as a percentage of the auto-compact window (100 = compaction).
CTX_WARN="${NETWATCH_CTX_WARN:-60}"
CTX_HANDOFF="${NETWATCH_CTX_HANDOFF:-75}"
CTX_CRITICAL="${NETWATCH_CTX_CRITICAL:-88}"

PROJECT_DIR="${CLAUDE_PROJECT_DIR:-$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)}"
HANDOFF_FILE="$PROJECT_DIR/docs/HANDOFF.md"

# Per-user runtime state lives outside the repo so it never shows up in git.
state_dir() {
  local dir="${TMPDIR:-/tmp}/netwatch-claude-$(id -u)"
  mkdir -p "$dir" 2>/dev/null && chmod 700 "$dir" 2>/dev/null
  printf '%s' "$dir"
}

# Session ids go into file names, so strip anything that isn't a safe character.
safe_id() {
  printf '%s' "$1" | tr -cd 'A-Za-z0-9_-' | cut -c1-80
}

have_jq() {
  command -v jq >/dev/null 2>&1
}

# mtime of a file in epoch seconds (GNU and BSD stat), 0 if missing.
mtime() {
  [ -e "$1" ] || { printf '0'; return; }
  stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null || printf '0'
}

# Emit additional context for the model on the given hook event.
emit_context() {
  jq -cn --arg event "$1" --arg text "$2" \
    '{hookSpecificOutput: {hookEventName: $event, additionalContext: $text}}'
}

# PreToolUse decisions: deny blocks the call, ask hands it to the human.
decide() {
  jq -cn --arg decision "$1" --arg reason "$2" \
    '{hookSpecificOutput: {hookEventName: "PreToolUse", permissionDecision: $decision, permissionDecisionReason: $reason}}'
  exit 0
}
