#!/bin/sh
# Fails when the total coverage of a profile drops below the floor.
# Usage: check-cover.sh <coverprofile> <floor percent>
set -e
if [ -z "$2" ]; then
  echo "check-cover: no floor given" >&2
  exit 1
fi
total=$(go tool cover -func="$1" | tail -1 | awk '{print $NF}')
total=${total%\%}
if [ -z "$total" ]; then
  echo "check-cover: no total found in $1" >&2
  exit 1
fi
if ! awk -v t="$total" -v f="$2" 'BEGIN { exit (t+0 >= f+0) ? 0 : 1 }'; then
  echo "coverage $total% is below the floor $2%" >&2
  exit 1
fi
echo "coverage $total% (floor $2%)"
