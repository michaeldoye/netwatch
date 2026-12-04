#!/usr/bin/env bash
# PreToolUse(Edit|Write): blocks writes to secret and protected paths, and
# blocks content that breaks a security rule that has no legitimate exception.
# Fails closed: if the call cannot be inspected, it is blocked.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
if ! have_jq; then
  echo "guard-files: jq is required to inspect edits. Install jq." >&2
  exit 2
fi

path=$(jq -r '.tool_input.file_path // empty' <<<"$input")
[ -n "$path" ] || exit 0
content=$(jq -r '.tool_input.content // .tool_input.new_string // empty' <<<"$input")
rel="${path#"$PROJECT_DIR"/}"
base=$(basename "$path")

# --- protected paths -----------------------------------------------------
case "$base" in
  .env.example) ;;
  .env | .env.*) decide deny "Secrets files are never written by Claude. Document the variable in .env.example instead." ;;
  *.pem | *.key | *.p12 | *.pfx | id_rsa | id_ed25519) decide deny "Key material is never written by Claude." ;;
  go.sum) decide deny "go.sum is never edited by hand. Use 'go mod tidy' after an approved dependency change." ;;
esac

case "$rel" in
  .git/* | */.git/*) decide deny "Do not write inside .git/." ;;
  secrets/* | */secrets/*) decide deny "The secrets/ directory is off limits." ;;
  .claude/settings.json | .claude/settings.local.json | .claude/hooks/* | .claude/scripts/*)
    decide ask "This changes the harness that enforces the project's rules. The user should approve it." ;;
esac

[ -n "$content" ] || exit 0
has() { grep -Eq -- "$1" <<<"$content"; }

# --- secrets in content --------------------------------------------------
has '-----BEGIN [A-Z ]*PRIVATE KEY-----' && decide deny "This content contains a private key."
has '(sk-ant-[A-Za-z0-9_-]{20,}|AKIA[0-9A-Z]{16}|gh[pousr]_[A-Za-z0-9]{36,}|xox[baprs]-[A-Za-z0-9-]{10,})' \
  && decide deny "This content looks like it contains an API credential. Load secrets from the environment."

# --- Go rules with no exceptions ----------------------------------------
case "$base" in
  *.go)
    has 'InsecureSkipVerify:[[:space:]]*true' \
      && decide deny "InsecureSkipVerify is forbidden. Fix the certificate trust instead."
    has 'exec\.Command(Context)?\([^)]*"(sh|bash|zsh|cmd|powershell)"' \
      && decide deny "Never run commands through a shell. Call the binary directly with a fixed argument list."
    has '(Sprintf|Sprint|Sprintln)\([^)]*"[^"]*(SELECT|INSERT|UPDATE|DELETE)[[:space:]]' \
      && decide deny "Never build SQL with string formatting. Use placeholders and pass values as arguments."
    has '"[^"]*(SELECT|INSERT|UPDATE|DELETE)[[:space:]][^"]*"[[:space:]]*\+' \
      && decide deny "Never build SQL by concatenation. Use placeholders and pass values as arguments."
    has '//[[:space:]]*nolint[^ ]*[[:space:]]*$' \
      && decide deny "A nolint directive needs a reason on the same line: //nolint:<linter> // why this is safe."
    has '#nosec[[:space:]]*$' \
      && decide deny "A #nosec directive needs the rule id and a reason: // #nosec G204 -- why this is safe."
    case "$base" in
      *_test.go) ;;
      *)
        has '"math/rand(/v2)?"' && has '([Tt]oken|[Ss]ecret|[Nn]once|[Kk]ey)' \
          && decide deny "Use crypto/rand for tokens, keys and nonces, not math/rand."
        has 'panic\(' && ! has 'recover\(\)' \
          && decide ask "panic() in non-test code. Return an error instead, unless this is a programmer-error invariant the user accepts."
        ;;
    esac
    has 't\.Skip(f|Now)?\(' \
      && decide ask "Skipping a test hides a failure. The user should approve any skipped test."
    ;;
esac

exit 0
