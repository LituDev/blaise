#!/bin/sh
# bench/inflate/run.sh FILE... times std.compress.flate against libdeflate on what
# each file unpacks from. `run.sh fuzz SECONDS FILE` compares it with zlib on
# random and damaged streams instead, in four processes, and what std.compress.flate
# packs with what zlib makes of it. `run.sh pack FILE...` times std.compress.flate.
#
# libdeflate.a is not built here. Homebrew's is made by the library's own CMake
# files, but with -Os: Homebrew's compiler puts its own level in place of any other.
# On x86-64 that costs it 2% at most unpacking, and 3 to 10% packing.
#
#   CHECKED     1 to keep the runtime test at each proven site
#   LIBDEFLATE  where libdeflate is installed (default: Homebrew's)
#   KEEP        directory to leave the program in: bench or fuzz
set -eu
cd "$(dirname "$0")/../.."
L=${LIBDEFLATE:-/opt/homebrew}
OUT=${KEEP:-$(mktemp -d)}
[ -n "${KEEP:-}" ] || trap 'rm -rf "$OUT"' EXIT
go run ./cmd/blaise build --release bench/inflate/port >/dev/null
if [ "${1:-}" = fuzz ]; then
  "${CXX:-clang++}" -std=c++20 -O1 -g -w -fsanitize=address,undefined -fno-sanitize-recover=all \
    -I"$L/include" -Ibench/inflate/port/generated bench/inflate/fuzz.cpp "$L/lib/libdeflate.a" -lz -o "$OUT/fuzz"
  pids=""
  for seed in 1 2 3 4; do "$OUT/fuzz" "$seed" "$2" "$3" & pids="$pids $!"; done
  for p in $pids; do wait "$p"; done
  exit
fi
MAIN=bench
if [ "${1:-}" = pack ]; then
  MAIN=pack
  shift
fi
FLAGS=$(go run ./bench/flags "${CXX:-clang++}")
# The words of FLAGS are separate on purpose.
# shellcheck disable=SC2086
"${CXX:-clang++}" -std=c++20 $FLAGS -w \
  -I"$L/include" -Ibench/inflate/port/generated bench/inflate/$MAIN.cpp "$L/lib/libdeflate.a" -o "$OUT/$MAIN"
"$OUT/$MAIN" "$@"
