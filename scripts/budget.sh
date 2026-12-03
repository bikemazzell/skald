#!/bin/sh
set -eu

top=$(git rev-parse --show-toplevel)
cd "$top"

lang=${1:-}
limit=${2:-}

case "$lang" in
go)
	list() { find . -path ./.git -prune -o -path ./archive -prune -o -name testdata -prune -o -name '*.go' ! -name '*_test.go' -print0; }
	;;
kotlin)
	list() { find android/app/src/main -name '*.kt' -print0; }
	;;
*)
	echo "usage: scripts/budget.sh go|kotlin LIMIT" >&2
	exit 2
	;;
esac

case "$limit" in
'' | *[!0-9]*)
	echo "usage: scripts/budget.sh go|kotlin LIMIT" >&2
	exit 2
	;;
esac

# A pipeline returns the status of its last command, so run find once alone.
list > /dev/null
list | xargs -0 -r wc -l
total=$(list | xargs -0 -r cat | wc -l)

if [ "$total" -gt "$limit" ]; then
	echo "budget: $lang: $total lines, limit $limit: OVER" >&2
	exit 1
fi

echo "budget: $lang: $total lines, limit $limit: ok"
