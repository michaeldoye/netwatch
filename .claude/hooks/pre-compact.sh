#!/usr/bin/env bash
# PreCompact: the safety net for when compaction happens without a handoff.
# 1. Saves the git state to .claude/state/ (gitignored) so nothing is lost.
# 2. Prints instructions that Claude Code passes to the compaction summary.
# It never blocks compaction: blocking can turn into a hard context error.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

cat >/dev/null # hook input is not needed
cd "$PROJECT_DIR" 2>/dev/null || exit 0

snap_dir=".claude/state"
mkdir -p "$snap_dir"
snap="$snap_dir/precompact-$(date +%Y%m%d-%H%M%S).md"
{
  echo "# Git state before compaction ($(date -u +%Y-%m-%dT%H:%M:%SZ))"
  if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    echo
    echo "Branch: $(git branch --show-current 2>/dev/null)"
    echo
    echo "## Status"
    git status --short 2>/dev/null | head -n 80
    echo
    echo "## Diff summary"
    git diff --stat HEAD 2>/dev/null | tail -n 40
    echo
    echo "## Recent commits"
    git log --oneline -n 10 2>/dev/null
  fi
} >"$snap" 2>/dev/null

# Keep the ten most recent snapshots.
ls -1t "$snap_dir"/precompact-*.md 2>/dev/null | tail -n +11 | while read -r old; do rm -f "$old"; done

handoff_age="missing"
if [ -e "$HANDOFF_FILE" ]; then
  minutes=$(( ($(date +%s) - $(mtime "$HANDOFF_FILE")) / 60 ))
  handoff_age="last written ${minutes} minute(s) ago"
fi

cat <<EOF
Summarise for an engineer who must continue this work with no other context.
Keep, as precisely as possible:
1. The task in progress, its acceptance criteria, and the exact next step.
2. Every file changed but not committed, and why it was changed.
3. Failing tests or check output that is still unresolved, with the error text.
4. Decisions made in this session and the reason for each.
5. Anything the user asked for that is not finished.
6. Facts verified this session versus assumptions still unverified.
Drop file contents that can be re-read and tool output already acted on.
State clearly that docs/HANDOFF.md is $handoff_age, that anything done since
then must be written into it before new work starts, and that the git state from just
before compaction is saved in $snap.
EOF
exit 0
