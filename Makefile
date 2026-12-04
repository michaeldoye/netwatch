# One definition of "passing": every target calls .claude/scripts/check.sh.

.PHONY: check quick fuzz

check:
	.claude/scripts/check.sh

quick:
	.claude/scripts/check.sh --quick

fuzz:
	.claude/scripts/check.sh --fuzz
