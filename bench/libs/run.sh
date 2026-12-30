#!/bin/sh
# bench/libs/run.sh LIB... builds bench/libs/LIB/bench.cpp against a small C
# or C++ library and against its Blaise port in examples/ or bench/ports/, with the same
# compiler and flags, the port as `blaise build --release` builds a program.
# Each driver first checks that the two give the same results, then times
# them in turn. With no LIB, all of them.
#
#   LIBS     directory holding a checkout of each original, named below
#   CC, CXX  compilers (default clang, clang++)
#   ROUNDS   timed rounds (default 15)
#   COUNT    1 to count instructions instead (macOS)
#   CHECKED  1 to keep the runtime test at each proven site
#   EXTRA    more flags for all of them, to see what they are worth
#   KEEP     directory to leave the built drivers in
#   OLD      flags for the originals in place of the same ones. One that is only a
#            header is then timed in a driver of its own, built with them.
set -eu
cd "$(dirname "$0")/../.."
: "${LIBS:?set LIBS to a directory with checkouts of the originals}"
CC=${CC:-clang}
CXX=${CXX:-clang++}
OUT=${KEEP:-$(mktemp -d)}
[ -n "${KEEP:-}" ] || trap 'rm -rf "$OUT"' EXIT
# What `blaise build --release` compiles with; the originals get the same. It
# costs one of them something: XXH32 on long inputs is some 9% faster with SLP
# vectorisation left on.
FLAGS="$(go run ./bench/flags "$CXX") -w ${EXTRA:-}"
go build -o "$OUT/blaise" ./cmd/blaise

# one LIB INCLUDE [C-SOURCE...]
one() {
  lib=$1 inc=$2
  shift 2
  port=examples/$lib
  [ -d "$port" ] || port=bench/ports/$lib
  "$OUT/blaise" build --release "$port" >/dev/null
  objs=""
  for c in "$@"; do
    o=$OUT/$lib-$(basename "$c" .c).o
    # The words of FLAGS are separate on purpose, here and below.
    # shellcheck disable=SC2086
    $CC ${OLD:-$FLAGS} -w -c "$LIBS/$c" -o "$o"
    objs="$objs $o"
  done
  driver() {
    # shellcheck disable=SC2086
    $CXX -std=c++20 $2 -w -I"$LIBS/$inc" -I"$LIBS/stb" -I"$port/generated" \
      "bench/libs/$lib/bench.cpp" $objs -o "$OUT/$1"
  }
  driver "$lib" "$FLAGS"
  echo "== $lib"
  if [ -z "${OLD:-}" ] || [ -n "$objs" ]; then
    run "$lib" "$lib"
    return
  fi
  driver "$lib-old" "$OLD"
  run "$lib" "$lib-old" >"$OUT/$lib.theirs"
  run "$lib" "$lib" >"$OUT/$lib.ours"
  # The port's speed is from the one, the original's from the other.
  awk '$NF !~ /^[0-9.]+$/ || $(NF - 1) !~ /\/s$/ { next }
    FNR == NR { theirs[FNR] = $(NF - 3); next }
    { printf "%-34s %10.1f %10.1f %-9s %6.2f\n", substr($0, 1, 34), theirs[FNR], $(NF - 2), $(NF - 1), $(NF - 2) / theirs[FNR] }
  ' "$OUT/$lib.theirs" "$OUT/$lib.ours"
}

# run LIB DRIVER
run() {
  case $1 in
    qoi) "$OUT/$2" "$LIBS"/stb/data/map_0*.png "$LIBS"/stb/data/*font*.png ;;
    ini) "$OUT/$2" "$LIBS"/inih/tests/*.ini "$LIBS"/inih/examples/*.ini ;;
    *) "$OUT/$2" ;;
  esac
}

[ $# -gt 0 ] || set -- qoi perlin xxhash aes fft tinyexpr ini regex
printf '%-34s %10s %10s %-9s %6s\n' "" original blaise "" ratio
for l in "$@"; do
  case $l in
    qoi) one qoi qoi ;;                    # phoboslab/qoi
    perlin) one perlin stb ;;              # nothings/stb
    xxhash) one xxhash xxhash ;;           # Cyan4973/xxHash
    aes) one aes aes aes/aes.c ;;          # kokke/tiny-AES-c
    fft) one fft kissfft kissfft/kiss_fft.c ;;  # mborgerding/kissfft
    tinyexpr) one tinyexpr tinyexpr tinyexpr/tinyexpr.c ;;  # codeplea/tinyexpr
    ini) one ini inih inih/ini.c ;;        # benhoyt/inih
    regex) one regex regex regex/re.c ;;   # kokke/tiny-regex-c
    *) echo "unknown library $l" >&2; exit 2 ;;
  esac
done
