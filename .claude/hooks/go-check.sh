#!/usr/bin/env bash
# PostToolUse(Edit|Write): formats the Go file that was just written and vets
# its package, so problems surface on the edit that caused them.
# Never blocks on missing tooling: without Go or a go.mod it does nothing.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
have_jq || exit 0
path=$(jq -r '.tool_input.file_path // empty' <<<"$input")

case "$path" in *.go) ;; *) exit 0 ;; esac
[ -f "$path" ] || exit 0
command -v go >/dev/null 2>&1 || exit 0
[ -f "$PROJECT_DIR/go.mod" ] || exit 0

notes=""
if [ -n "$(gofmt -l "$path" 2>/dev/null)" ]; then
  if gofmt -w "$path" 2>/dev/null; then
    notes="gofmt reformatted $(basename "$path"); re-read it before editing it again."
  fi
fi

pkg_dir=$(dirname "$path")
# macOS has no timeout(1): fall back to gtimeout, then to a perl supervisor.
# The supervisor stays the parent and kills the child's process group, because
# Go binaries ignore a SIGALRM inherited across exec. Exit status 124 on expiry,
# matching timeout(1).
deadline() {
  local secs="$1"; shift
  if command -v timeout >/dev/null 2>&1; then
    timeout "$secs" "$@"
  elif command -v gtimeout >/dev/null 2>&1; then
    gtimeout "$secs" "$@"
  else
    perl -e '
      my $secs = shift;
      my $pid = fork;
      exit 127 unless defined $pid;
      if ($pid == 0) { setpgrp(0, 0); exec @ARGV or exit 127 }
      $SIG{ALRM} = sub { kill "KILL", -$pid; waitpid $pid, 0; exit 124 };
      alarm $secs;
      waitpid $pid, 0;
      exit($? & 127 ? 128 + ($? & 127) : $? >> 8);
    ' "$secs" "$@"
  fi
}

vet=$(cd "$pkg_dir" && deadline 60 go vet . 2>&1)
status=$?

if [ "$status" -eq 124 ]; then
  vet="go vet did not finish within 60 seconds and was killed."
fi

if [ "$status" -ne 0 ] && [ -n "$vet" ]; then
  reason="go vet failed for ${pkg_dir#"$PROJECT_DIR"/}. Fix this before moving on:
$(printf '%s' "$vet" | head -c 2500)"
  [ -n "$notes" ] && reason="$notes
$reason"
  jq -cn --arg reason "$reason" '{decision: "block", reason: $reason}'
  exit 0
fi

[ -n "$notes" ] && emit_context "PostToolUse" "$notes"
exit 0
