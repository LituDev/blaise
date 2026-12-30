#!/bin/sh
# bench/lz4/run.sh CORPUS compares the Blaise LZ4 port (examples/lz4) with
# liblz4 on CORPUS: it builds bench/lz4/bench.cpp against both, the port as
# `blaise build --release` builds a program (trusting its proofs, as it uses no
# contracts; CHECKED=1 keeps the runtime test at each proven site), and runs it.
#
# liblz4.a is not built here. Homebrew's is made by the library's own makefile,
# but with -Os for its -O3: Homebrew's compiler puts its own level in place of
# any other. LZ4 1.10.0 built here with -Os, -O2 and -O3 was no faster for -O3.
#
#   LZ4      prefix of an LZ4 install, with include/lz4.h and lib/liblz4.a
#            (default: pkg-config's, else /opt/homebrew/opt/lz4)
#   CXX      C++ compiler (default clang++)
#   ROUNDS   timed rounds over the corpus (default 9)
set -eu
CORPUS=${1:?usage: bench/lz4/run.sh CORPUS}
cd "$(dirname "$0")/../.."
LZ4=${LZ4:-$(pkg-config --variable=prefix liblz4 2>/dev/null || echo /opt/homebrew/opt/lz4)}
CXX=${CXX:-clang++}
FLAGS=$(go run ./bench/flags "$CXX")
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT
go run ./cmd/blaise build --release examples/lz4 >/dev/null
GEN=examples/lz4/generated
# The words of FLAGS are separate on purpose.
# shellcheck disable=SC2086
$CXX -std=c++20 $FLAGS -w -I "$LZ4/include" -I "$GEN" bench/lz4/bench.cpp "$LZ4/lib/liblz4.a" -o "$OUT/bench"
rm -rf "$GEN"
"$OUT/bench" "$CORPUS" "${ROUNDS:-9}"
