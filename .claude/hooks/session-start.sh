#!/usr/bin/env bash
# SessionStart: load the handoff and git state into the new session's context.
# Output is plain text on stdout, kept under the 10,000 character hook cap.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
source_kind="startup"
if have_jq; then
  source_kind=$(jq -r '.source // "startup"' <<<"$input")
  sid=$(safe_id "$(jq -r '.session_id // empty' <<<"$input")")
  # A fresh or compacted context starts its warning cycle again.
  [ -n "$sid" ] && rm -f "$(state_dir)/$sid.notice" "$(state_dir)/$sid.crossed"
fi

cd "$PROJECT_DIR" 2>/dev/null || exit 0

echo "# Netwatch session context (session source: $source_kind)"
echo

if [ "$source_kind" = "compact" ]; then
  echo "This context was just compacted. Treat docs/HANDOFF.md below as the source of truth"
  echo "for project state. If the compaction summary knows of work that the handoff does not"
  echo "mention, update docs/HANDOFF.md first, before continuing."
  latest=$(ls -1t .claude/state/precompact-*.md 2>/dev/null | head -n 1)
  [ -n "$latest" ] && echo "Git state captured just before compaction: $latest"
  echo
fi

if [ -r "$HANDOFF_FILE" ]; then
  age_days=$(( ($(date +%s) - $(mtime "$HANDOFF_FILE")) / 86400 ))
  echo "## docs/HANDOFF.md (last written ${age_days} day(s) ago)"
  echo
  head -c 7000 "$HANDOFF_FILE"
  if [ "$(wc -c <"$HANDOFF_FILE")" -gt 7000 ]; then
    echo
    echo "[truncated: read docs/HANDOFF.md for the rest, and shorten it at the next handoff]"
  fi
else
  echo "## No docs/HANDOFF.md found"
  echo "There is no handoff yet. Read CLAUDE.md and docs/BRIEF.md, then create docs/HANDOFF.md"
  echo "with the handoff skill once you have made progress."
fi

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo
  echo "## Git"
  echo "Branch: $(git branch --show-current 2>/dev/null)"
  echo "Uncommitted changes:"
  changes=$(git status --short 2>/dev/null | head -n 25)
  echo "${changes:-  (none)}"
  echo "Recent commits:"
  git log --oneline -n 5 2>/dev/null || echo "  (no commits yet)"
fi
exit 0
