#!/usr/bin/env bash
# PreToolUse(Bash): deterministic guard for commands that must never run, or
# must be approved by a human. Defence in depth on top of permission rules.
# Fails closed: if the command cannot be inspected, it is blocked.

# shellcheck source=lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

input=$(cat)
if ! have_jq; then
  echo "guard-bash: jq is required to inspect commands. Install jq." >&2
  exit 2
fi
cmd=$(jq -r '.tool_input.command // empty' <<<"$input")
[ -n "$cmd" ] || exit 0

matches() { grep -Eq -- "$1" <<<"$cmd"; }

# Start of a command: line start, or after ; & | ( and optional spaces.
SOC='(^|[;&|(][[:space:]]*)'

# --- never ---------------------------------------------------------------
matches "${SOC}sudo([[:space:]]|\$)" \
  && decide deny "sudo is not allowed. Ask the user to run privileged commands themselves."

matches "${SOC}(nmap|arp-scan|masscan)([[:space:]]|\$)" \
  && decide deny "Live network scanning is not allowed from a development session. Tests must use the fake runner and recorded fixtures in testdata/."

matches 'rm[[:space:]]+-[a-zA-Z]*[rR][a-zA-Z]*[[:space:]]+(-[a-zA-Z]+[[:space:]]+)*(/|~|\$HOME|\.|\.\.|\*)([[:space:]]|/?\*?$)' \
  && decide deny "Recursive delete of a root, home, or whole-tree path is blocked. Delete specific paths."

matches '(curl|wget)[^|;&]*\|[[:space:]]*(sudo[[:space:]]+)?(ba|z|da)?sh' \
  && decide deny "Piping a download into a shell is blocked. Download, read, then run."

matches 'git[[:space:]]+([^;&|]*[[:space:]])?push([[:space:]][^;&|]*)?[[:space:]](--force|--force-with-lease|-f([[:space:]]|$)|\+[A-Za-z])' \
  && decide deny "Force push is blocked. Ask the user if history really needs rewriting."

matches '(--no-verify|--no-gpg-sign)' \
  && decide deny "Skipping commit hooks or signing is blocked. Fix what the hook reports."

matches '(GONOSUMDB|GONOSUMCHECK|GOINSECURE|GOSUMDB=off|GOFLAGS=[^[:space:]]*-insecure|GOPROXY=direct)' \
  && decide deny "Disabling Go module verification is blocked: the checksum database protects the supply chain."

matches 'chmod[[:space:]]+(-R[[:space:]]+)?[0-7]?777' \
  && decide deny "World-writable permissions are blocked. Use the narrowest mode that works."

matches "${SOC}(cat|less|more|head|tail|xxd|od|base64|strings)[[:space:]][^;&|]*(\\.env([[:space:]]|\\.|\$)|\\.pem|\\.p12|id_rsa|id_ed25519|secrets/)" \
  && ! matches '\.env\.example' \
  && decide deny "Reading secret files is blocked. Configuration is documented in .env.example."

matches "${SOC}(env|printenv)[[:space:]]*(\$|[|>])" \
  && decide deny "Dumping the whole environment is blocked because it can print secrets. Read one named variable instead."

# --- ask a human ---------------------------------------------------------
matches 'git[[:space:]]+(reset[[:space:]]+--hard|clean[[:space:]]+-[a-zA-Z]*f|checkout[[:space:]]+(--[[:space:]]|\.)|restore[[:space:]]|stash[[:space:]]+(drop|clear)|branch[[:space:]]+-D)' \
  && decide ask "This discards uncommitted work or deletes a branch. Confirm with the user."

matches '(>|>>|tee[[:space:]]|sed[[:space:]]+-i|rm[[:space:]]|mv[[:space:]]|cp[[:space:]]|chmod[[:space:]])[^;&|]*\.claude/(settings|hooks|scripts|agents|rules)' \
  && decide ask "This changes the Claude Code harness (.claude/). The user should approve harness changes."

exit 0
