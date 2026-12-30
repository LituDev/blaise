#!/bin/sh
# bench/std/run.sh times functions of Blaise's standard library and the same ones
# of Go's, whose hot loops are in assembly, on 1 MiB: MB/s, and Blaise's over
# Go's. Go's Json is json.Valid, which only checks; Blaise's gives each token.
#
#   BLAISE  the compiler (default: built from this repository)
#   FLAGS   more flags for blaise build, such as "--cpu native"
set -eu
cd "$(dirname "$0")/../.."
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT
if [ -z "${BLAISE:-}" ]; then
  BLAISE=$OUT/blaise
  go build -o "$BLAISE" ./cmd/blaise
fi
# The words of FLAGS are separate on purpose.
# shellcheck disable=SC2086
"$BLAISE" build --release ${FLAGS:-} bench/std >/dev/null
go build -o "$OUT/rival" ./bench/std/rival
bench/std/generated/stdbench >"$OUT/a"
"$OUT/rival" >"$OUT/b"
printf '%-14s %8s %8s %6s\n' "" Go Blaise ratio
paste -d' ' "$OUT/a" "$OUT/b" | awk '{ printf "%-14s %8d %8d %6.2f\n", $1, $4, $2, $2 / $4 }'
