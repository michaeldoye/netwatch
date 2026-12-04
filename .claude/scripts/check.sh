#!/usr/bin/env bash
# Netwatch quality gate. One script for humans, hooks, the Makefile and CI.
#
#   check.sh --quick   format, build, vet, race tests          (Stop hook)
#   check.sh           everything: adds module hygiene, staticcheck,
#                      golangci-lint, gosec, govulncheck, coverage floor
#   check.sh --fuzz    full gate plus a short run of every fuzz target
#
# A missing tool fails the full gate. Tools are pinned as tool directives in
# tools/go.mod and run with "go tool -modfile=tools/go.mod <name>". Pin one with:
#   (cd tools && go get -tool <module>@<version>)

set -u
cd "$(dirname "${BASH_SOURCE[0]}")/../.." || exit 1

MODE="full"
case "${1:-}" in
  --quick) MODE="quick" ;;
  --fuzz) MODE="fuzz" ;;
  "") ;;
  *) echo "usage: check.sh [--quick|--fuzz]" >&2; exit 64 ;;
esac

COVERAGE_MIN="${NETWATCH_COVERAGE_MIN:-85}"
FUZZ_TIME="${NETWATCH_FUZZ_TIME:-10s}"
FAILED=0
TOOLS_MOD="tools/go.mod"
step() { printf '\n== %s\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }

if ! command -v go >/dev/null 2>&1; then
  echo "FAIL: go is not installed"; exit 1
fi
if [ ! -f go.mod ]; then
  echo "No go.mod yet: nothing to check."; exit 0
fi

# Run a Go-based tool from go.mod tool directives, or failing that from PATH.
tool() {
  local name="$1"; shift
  # The pin wins, so a stray binary on PATH cannot replace it. Tools are pinned
  # in tools/go.mod, apart from the main module, so their dependencies never
  # take part in version selection for the shipped binaries.
  if [ -f "$TOOLS_MOD" ] && go tool -modfile="$TOOLS_MOD" -n "$name" >/dev/null 2>&1; then
    go tool -modfile="$TOOLS_MOD" "$name" "$@"
  elif go tool -n "$name" >/dev/null 2>&1; then
    go tool "$name" "$@"
  elif command -v "$name" >/dev/null 2>&1; then
    "$name" "$@"
  else
    echo "$name is not installed (add it with: cd tools && go get -tool <module>@<version>)"
    return 127
  fi
}

step "gofmt"
unformatted=$(gofmt -l $(find . -name '*.go' -not -path './vendor/*' -not -path './.git/*') 2>&1)
if [ -n "$unformatted" ]; then
  echo "$unformatted"; fail "files need gofmt"
fi

step "go build"
go build ./... || fail "build"

step "go vet"
go vet ./... || fail "vet"

if [ "$MODE" = "quick" ]; then
  step "go test -race"
  go test -race -count=1 -timeout 180s ./... || fail "tests"
  [ "$FAILED" -eq 0 ] && echo && echo "QUICK GATE PASSED"
  exit "$FAILED"
fi

step "go mod tidy (must be a no-op)"
go mod tidy -diff >/dev/null 2>&1 || fail "go.mod or go.sum is not tidy: run 'go mod tidy'"

step "go mod verify"
go mod verify || fail "module verification"

if [ -f "$TOOLS_MOD" ]; then
  step "tools module (tidy and verify)"
  (cd tools && go mod tidy -diff >/dev/null 2>&1) || fail "tools/go.mod or tools/go.sum is not tidy: run 'go mod tidy' in tools/"
  (cd tools && go mod verify) || fail "tools module verification"
fi

step "go test -race with coverage"
profile=$(mktemp)
if go test -race -count=1 -timeout 300s -covermode=atomic -coverprofile="$profile" ./...; then
  total=$(go tool cover -func="$profile" | awk '/^total:/ {gsub("%","",$3); print $3}')
  echo "total coverage: ${total}% (floor ${COVERAGE_MIN}%)"
  awk -v t="${total:-0}" -v m="$COVERAGE_MIN" 'BEGIN { exit (t + 0 >= m + 0) ? 0 : 1 }' \
    || fail "coverage ${total}% is below ${COVERAGE_MIN}%"
else
  fail "tests"
fi
rm -f "$profile"

step "staticcheck"
tool staticcheck ./... || fail "staticcheck"

step "golangci-lint"
if [ -f .golangci.yml ] || [ -f .golangci.yaml ] || [ -f .golangci.toml ]; then
  tool golangci-lint run ./... || fail "golangci-lint"
else
  fail "no .golangci.yml: the lint configuration is part of the project"
fi

step "gosec"
tool gosec -quiet ./... || fail "gosec"

step "govulncheck"
tool govulncheck ./... || fail "govulncheck"

if [ "$MODE" = "fuzz" ]; then
  step "fuzz targets (${FUZZ_TIME} each)"
  while IFS= read -r file; do
    pkg="./$(dirname "$file")"
    for target in $(grep -Eo '^func (Fuzz[A-Za-z0-9_]+)' "$file" | awk '{print $2}'); do
      echo "-- $pkg $target"
      go test "$pkg" -run '^$' -fuzz "^${target}\$" -fuzztime "$FUZZ_TIME" || fail "fuzz $target"
    done
  done < <(grep -rl --include='*_test.go' '^func Fuzz' . 2>/dev/null | sed 's|^\./||')
fi

echo
if [ "$FAILED" -eq 0 ]; then echo "QUALITY GATE PASSED"; else echo "QUALITY GATE FAILED"; fi
exit "$FAILED"
