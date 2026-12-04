#!/usr/bin/env bash
# Status line: shows context usage and records it for context-guard.sh.
# Hooks do not receive context usage; the status line does, so it is the sensor.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
if ! have_jq; then
  echo "netwatch | install jq to enable context tracking"
  exit 0
fi

sid=$(safe_id "$(jq -r '.session_id // empty' <<<"$input")")
pct=$(jq -r '.context_window.used_percentage // empty' <<<"$input")
model=$(jq -r '.model.display_name // "claude"' <<<"$input")
dir=$(jq -r '.workspace.project_dir // .cwd // "."' <<<"$input")
pct="${pct%.*}"

if [ -n "$sid" ] && [ -n "$pct" ]; then
  dir_state=$(state_dir)
  printf '%s %s\n' "$pct" "$(date +%s)" >"$dir_state/$sid.ctx.tmp" \
    && mv -f "$dir_state/$sid.ctx.tmp" "$dir_state/$sid.ctx"
fi

branch=$(git -C "$dir" branch --show-current 2>/dev/null)
label="ctx ${pct:-0}%"
if [ -n "$pct" ]; then
  if [ "$pct" -ge "$CTX_CRITICAL" ]; then label="ctx ${pct}% HANDOFF NOW"
  elif [ "$pct" -ge "$CTX_HANDOFF" ]; then label="ctx ${pct}% handoff due"
  elif [ "$pct" -ge "$CTX_WARN" ]; then label="ctx ${pct}% wrap up"
  fi
fi

echo "[$model] ${branch:-no-branch} | $label (handoff at ${CTX_HANDOFF}%)"
