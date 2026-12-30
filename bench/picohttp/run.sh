#!/bin/sh
# bench/picohttp/run.sh compares the Blaise port of picohttpparser
# (bench/ports/picohttp) with the original: it builds bench/picohttp/bench.cpp
# against both, with the flags of `blaise build --release`, and runs it. The
# port also trusts its proofs; CHECKED=1 keeps the runtime test at each proven
# site.
#
#   bench/picohttp/run.sh             times both parsers
#   bench/picohttp/run.sh fuzz N [S]  compares them on N mutated inputs
#   bench/picohttp/run.sh tests       prints the port's tests, written from
#                                     what the original returns for the
#                                     cases of its own test.c
#
#   PICO     checkout of h2o/picohttpparser (required)
#   CC, CXX  compilers (default cc, clang++)
#   OLD      flags for the original in place of the same ones
#   ROUNDS   timed rounds (default 9)
#   CHECKED  1 to keep the runtime test at each proven site
set -eu
cd "$(dirname "$0")/../.."
: "${PICO:?set PICO to a checkout of https://github.com/h2o/picohttpparser}"
CC=${CC:-cc}
CXX=${CXX:-clang++}
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT

if [ "${1:-}" = tests ]; then
  python3 bench/picohttp/extract.py "$PICO/test.c" "$OUT/cases.h"
  $CC -O1 -w -I "$PICO" -I "$OUT" bench/picohttp/dump.c "$PICO/picohttpparser.c" -o "$OUT/dump"
  "$OUT/dump" >"$OUT/expected.txt"
  python3 bench/picohttp/tests.py "$OUT/expected.txt" /dev/stdout
  exit 0
fi

FLAGS=$(go run ./bench/flags "$CXX")
OLD=${OLD:-$(CHECKED=1 go run ./bench/flags "$CC")} # the same, but for the proofs
go run ./cmd/blaise build --release bench/ports/picohttp >/dev/null
GEN=bench/ports/picohttp/generated
# The words of OLD and FLAGS are separate on purpose.
# shellcheck disable=SC2086
$CC $OLD -c "$PICO/picohttpparser.c" -o "$OUT/pico.o"
# shellcheck disable=SC2086
$CXX -std=c++20 $FLAGS -w -I "$GEN" -I "$PICO" bench/picohttp/bench.cpp "$OUT/pico.o" -o "$OUT/bench"
rm -rf "$GEN"
if [ "${1:-}" = fuzz ]; then
  "$OUT/bench" "$@"
else
  "$OUT/bench" "${ROUNDS:-9}"
fi
