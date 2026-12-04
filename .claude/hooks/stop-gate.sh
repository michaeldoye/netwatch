#!/usr/bin/env bash
# Stop: Claude may not finish a turn while changed Go code fails the quick
# gate (format, build, vet, race tests). Runs only when Go files have changed
# since the last pass, and gives up after three failed attempts in a row so a
# problem Claude cannot fix reaches the user instead of looping.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
have_jq || exit 0
command -v go >/dev/null 2>&1 || exit 0
cd "$PROJECT_DIR" 2>/dev/null || exit 0
[ -f go.mod ] || exit 0

sid=$(safe_id "$(jq -r '.session_id // "nosession"' <<<"$input")")
dir_state=$(state_dir)
pass_file="$dir_state/gate.pass"       # fingerprint of the last tree that passed
fail_file="$dir_state/$sid.gate.fails" # consecutive failures in this session

hash_cmd="sha256sum"
command -v sha256sum >/dev/null 2>&1 || hash_cmd="shasum -a 256"
fingerprint=$(find . \( -name .git -o -name vendor -o -name node_modules \) -prune -o \
  -type f \( -name '*.go' -o -name go.mod -o -name go.sum \) -print0 2>/dev/null \
  | sort -z | xargs -0 $hash_cmd 2>/dev/null | $hash_cmd | cut -d' ' -f1)

if [ -r "$pass_file" ] && [ "$(cat "$pass_file")" = "$fingerprint" ]; then
  rm -f "$fail_file"
  exit 0
fi

fails=0
failed_tree=""
[ -r "$fail_file" ] && read -r fails failed_tree <"$fail_file"
if [ "$fails" -ge 3 ]; then
  # Claude was told to report to the user. Let the turn end, unless the code
  # has changed since, in which case the gate applies again from the start.
  [ "$failed_tree" = "$fingerprint" ] && exit 0
  fails=0
fi

output=$("$PROJECT_DIR/.claude/scripts/check.sh" --quick 2>&1)
status=$?

if [ "$status" -eq 0 ]; then
  printf '%s\n' "$fingerprint" >"$pass_file"
  rm -f "$fail_file"
  exit 0
fi

fails=$((fails + 1))
printf '%s %s\n' "$fails" "$fingerprint" >"$fail_file"
tail_out=$(printf '%s' "$output" | tail -n 60 | head -c 6000)

if [ "$fails" -ge 3 ]; then
  reason="The quick quality gate has now failed three times in a row. Stop trying to fix it. Report the failure below to the user exactly as it is, say what you tried, and end your turn.

$tail_out"
else
  reason="The quick quality gate failed (attempt $fails of 3), so this work is not finished. Fix the root cause: do not skip tests, add nolint directives, or weaken assertions.

$tail_out"
fi

jq -cn --arg reason "$reason" '{decision: "block", reason: $reason}'
exit 0
