#!/bin/sh
# bench/cjson/run.sh compares the Blaise port of cJSON (bench/ports/cjson) with
# the original: it builds bench/cjson/bench.cpp against both, with the flags
# of `blaise build --release`, and runs it. The port also trusts its proofs;
# CHECKED=1 keeps the runtime test at each proven site.
#
#   bench/cjson/run.sh FILE...            times parsing and printing each file
#   bench/cjson/run.sh check FILE...      compares the two on each file
#   bench/cjson/run.sh fuzz N S FILE...   compares them on N inputs mutated
#                                         from the files, from seed S
#   bench/cjson/run.sh edits N S FILE...  parses N such inputs with both and
#                                         makes the same random changes to
#                                         both trees
#   bench/cjson/run.sh tests              rewrites the port's tests
#                                         (src/json/cases.test.blz) from the
#                                         original's tests/inputs
#
#   CJSON    checkout of DaveGamble/cJSON (required)
#   CC, CXX  compilers (default cc, clang++)
#   OLD      flags for the original in place of the same ones
#   ROUNDS   timed rounds (default 7)
#   CHECKED  1 to keep the runtime test at each proven site
#   SANITIZE 1 to build with the address and undefined-behaviour sanitizers
set -eu
HERE=$(pwd)
cd "$(dirname "$0")/../.."
: "${CJSON:?set CJSON to a checkout of https://github.com/DaveGamble/cJSON}"
CC=${CC:-cc}
CXX=${CXX:-clang++}
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT

if [ "${1:-}" = tests ]; then
  python3 -I bench/cjson/tests.py "$CJSON" bench/ports/cjson/src/json/cases.test.blz
  go run ./cmd/blaise fmt bench/ports/cjson
  exit 0
fi

if [ "${SANITIZE:-0}" = 1 ]; then
  OLD="-O1 -g -fsanitize=address,undefined" FLAGS=$OLD
else
  FLAGS=$(go run ./bench/flags "$CXX")
  OLD=${OLD:-$(CHECKED=1 go run ./bench/flags "$CC")} # the same, but for the proofs
fi
go run ./cmd/blaise build --release bench/ports/cjson >/dev/null
GEN=bench/ports/cjson/generated
# The words of OLD and FLAGS are separate on purpose.
# shellcheck disable=SC2086
$CC $OLD -w -c "$CJSON/cJSON.c" -o "$OUT/cjson.o"
# The original's directory comes first: on a file system that ignores case,
# generated/cjson.h would answer for cJSON.h.
# shellcheck disable=SC2086
$CXX -std=c++20 $FLAGS -w -I "$CJSON" -I "$GEN" bench/cjson/bench.cpp "$OUT/cjson.o" -o "$OUT/bench"
rm -rf "$GEN"
cd "$HERE"
case "${1:-}" in
  check | fuzz | edits) "$OUT/bench" "$@" ;;
  *) "$OUT/bench" "${ROUNDS:-7}" "$@" ;;
esac
