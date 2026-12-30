#!/bin/sh
# Runs one part of the tests, so that several machines share them:
#   tools/test-shard.sh K N
# The tests of internal/emit, which build and run C++, take nearly all the time.
# Part K of N has every Nth of them, and part 0 all other packages.
set -eu
cd "$(dirname "$0")/.."
k=$1 n=$2
if [ "$k" -lt 0 ] || [ "$k" -gt "$n" ]; then
  echo "part $k of $n?" >&2
  exit 2
fi
if [ "$k" = 0 ]; then
  # shellcheck disable=SC2046 # one word for each package
  go test -timeout 1200s $(go list ./... | grep -v '/internal/emit$')
  exit
fi
names=$(go test -list '.*' ./internal/emit | grep '^Test')
mine=$(echo "$names" | awk -v k="$k" -v n="$n" 'NR % n == k % n' | paste -sd '|' -)
[ -n "$mine" ] || { echo "part $k has no test" >&2; exit 1; }
go test -timeout 2400s ./internal/emit -run "^($mine)\$"
