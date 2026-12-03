#!/usr/bin/env bash
# check.sh - run the same checks as CI's lint and test jobs, locally.
#
#   scripts/check.sh          full run (what the pre-push hook runs)
#   scripts/check.sh --fast   skip govulncheck and the race detector
#
# Dev tools are built from the pinned versions in tools/go.mod into .bin/.
# Covers the current OS only; CI still runs the macOS and Windows matrix.
set -euo pipefail

cd "$(dirname "$0")/.."

fast=0
case "${1:-}" in
--fast) fast=1 ;;
"") ;;
-h | --help)
	sed -n '2,8p' "$0"
	exit 0
	;;
*)
	echo "unknown option: $1" >&2
	exit 2
	;;
esac

step() { printf '\n==> %s\n' "$*"; }

step "gofmt"
unformatted="$(gofmt -l .)"
if [ -n "$unformatted" ]; then
	echo "$unformatted"
	echo "run: gofmt -w ." >&2
	exit 1
fi

step "go vet"
go vet ./...

# Rebuild the pinned tools when missing or when tools/go.mod changed.
tools=(staticcheck)
[ "$fast" -eq 1 ] || tools+=(govulncheck)
for t in "${tools[@]}"; do
	if [ ! -x ".bin/$t" ] || [ tools/go.mod -nt ".bin/$t" ]; then
		step "building $t (pinned in tools/go.mod)"
		case "$t" in
		staticcheck) go -C tools build -o ../.bin/ honnef.co/go/tools/cmd/staticcheck ;;
		govulncheck) go -C tools build -o ../.bin/ golang.org/x/vuln/cmd/govulncheck ;;
		esac
	fi
done

step "staticcheck"
./.bin/staticcheck ./...

if [ "$fast" -eq 0 ]; then
	step "govulncheck"
	./.bin/govulncheck ./...
fi

if command -v shellcheck >/dev/null 2>&1; then
	step "shellcheck"
	shellcheck -s sh install.sh
	shellcheck scripts/check.sh .githooks/pre-push
else
	step "shellcheck (skipped: not installed)"
fi

if [ "$fast" -eq 1 ]; then
	step "go test"
	go test ./...
else
	step "go test -race"
	go test -race ./...
fi

printf '\nAll checks passed.\n'
