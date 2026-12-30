#!/bin/sh
# Fuzzes with a blaise built for coverage, then reports how much of the
# checker and the emitter the mutants reached, and the functions they never
# entered. Code no mutant reaches is code the fuzzer says nothing about: a
# seed that uses it is the next thing to add.
#
#   tools/fuzz-coverage.sh [minutes] [out dir]
#
# Seeds are every project under examples/, internal/testdata/proven/, internal/testdata/run/,
# internal/testdata/spec/ and internal/testdata/net/. Findings go to <out dir>/findings, the
# report to <out dir>/coverage.txt.
set -eu

minutes=${1:-15}
out=${2:-fuzz-coverage}
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

rm -rf "$out"
mkdir -p "$out/covdata"
out=$(cd "$out" && pwd)

# main is instrumented too: a binary whose main package is not writes no
# counters when it exits.
pkgs=./cmd/blaise,./internal/check,./internal/emit
go build -cover -coverpkg="$pkgs" -o "$out/blaise-cover" ./cmd/blaise

seeds=$(for d in examples/*/ internal/testdata/proven/*/ internal/testdata/run/*/ internal/testdata/spec/*/ internal/testdata/net/*/; do
  [ -f "$d/project.toml" ] && echo "${d%/}"; done)

# The binary writes its counters to GOCOVERDIR when it exits. A finding
# makes it exit 1; the report is wanted all the same.
# shellcheck disable=SC2086 # the seeds are one word each
GOCOVERDIR="$out/covdata" "$out/blaise-cover" fuzz -for "${minutes}m" -reduce=false \
  -out "$out/findings" $seeds || status=$?

go tool covdata textfmt -i "$out/covdata" -o "$out/cover.out"
{
  echo "Coverage after ${minutes} minutes of fuzzing"
  echo
  go tool covdata percent -i "$out/covdata"
  echo
  echo "Functions no mutant entered (internal/check and internal/emit):"
  go tool cover -func="$out/cover.out" |
    awk '$NF == "0.0%" && $1 ~ /internal\/(check|emit)\// { print "  " $1 " " $2 }'
} > "$out/coverage.txt"
go tool cover -html="$out/cover.out" -o "$out/coverage.html"

head -6 "$out/coverage.txt"
echo "$(grep -c '^  ' "$out/coverage.txt") functions never entered; see $out/coverage.txt and $out/coverage.html"
exit "${status:-0}"
