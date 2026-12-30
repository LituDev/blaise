#!/bin/sh
# bench/table.sh times each port beside its original, and some of the standard
# library beside Go's, with the run.sh of each, and prints one line for each row and
# compiler, with tabs between: name, original, compiler, ratio, low, high.
#
# A ratio is the port's speed over the original's: above 1, the port is faster. A
# round gives one for each row: the geometric mean of what the row's run.sh times. The
# table has the median of the rounds, and the lowest and the highest of them. Each
# round goes through all rows and compilers before the next begins.
#
# The port is built as `blaise build --release` does it. The original has the same
# compiler and its own flags: -O3, or -O2 for tinyexpr, whose Makefile says so.
# picohttpparser, cJSON, kissfft, inih and stb_perlin name no level, and tiny-AES-c
# asks for a small program (-Os): they have -O3 too, which is quicker. No side is told
# the processor, so picohttpparser leaves its SSE4.2 out.
#
# Of cJSON's two ways of printing, each file has the quicker one: the port has only
# one. Go's Json only checks a text, where Blaise's gives each token.
#
#   UP         directory with a checkout of each original: pico, cjson, lz4, and those
#              of bench/libs/run.sh (qoi, stb, xxhash, aes, kissfft, tinyexpr, inih, regex)
#   FILES      directory of files: LZ4 packs each, cJSON reads those named *.json
#   ROUNDS     how many rounds (default 5)
#   COMPILERS  default "g++ clang++"
#   RAW        directory to leave what each run.sh printed in
set -eu
: "${UP:?set UP to a directory with checkouts of the originals}"
: "${FILES:?set FILES to a directory of files to pack, some of them JSON}"
UP=$(cd "$UP" && pwd)
FILES=$(cd "$FILES" && pwd)
cd "$(dirname "$0")/.."
TIMES=${ROUNDS:-5}
unset ROUNDS OLD CHECKED EXTRA KEEP COUNT FLAGS SANITIZE
OUT=$(mktemp -d)
trap 'rm -rf "$OUT"' EXIT
RAW=${RAW:-$OUT/raw}
mkdir -p "$RAW"
RAW=$(cd "$RAW" && pwd)
go build -o "$OUT/blaise" ./cmd/blaise

# row NAME ORIGINAL adds a line for this round: the geometric mean of the ratios on
# its input, one on each line.
row() {
  awk -v name="$1" -v original="$2" -v cxx="$CXX" '
    { sum += log($1); n++ }
    END {
      if (n == 0) { print name ": nothing was timed" >"/dev/stderr"; exit 1 }
      printf "%s\t%s\t%s\t%.4f\n", name, original, cxx, exp(sum / n)
    }' >>"$OUT/rows"
}

ports() {
  OLD=-O3 PICO=$UP/pico sh bench/picohttp/run.sh >"$RAW/$at-pico"
  awk '$1 == "original" { o = $2 } $1 == "blaise" { print o / $2 }' "$RAW/$at-pico" | row picohttp picohttpparser

  OLD=-O3 CJSON=$UP/cjson sh bench/cjson/run.sh "$FILES"/*.json >"$RAW/$at-cjson"
  if grep -E 'differ|skipped|MISMATCH' "$RAW/$at-cjson" >&2; then exit 1; fi
  awk '$2 == "original" { o = $3 } $1 == "blaise" && NF == 3 { print $2 / o }' "$RAW/$at-cjson" | row "cjson parse" cJSON
  awk '$2 == "original" { o = $4 > $5 ? $4 : $5 } $1 == "blaise" && NF == 3 { print $3 / o }' "$RAW/$at-cjson" | row "cjson print" cJSON

  lib=$OUT/lz4-$CXX
  if [ ! -d "$lib" ]; then
    mkdir -p "$lib/include" "$lib/lib"
    cp "$UP/lz4/lib/lz4.h" "$lib/include"
    "$CC" -O3 -c "$UP/lz4/lib/lz4.c" -o "$lib/lz4.o"
    ar rcs "$lib/lib/liblz4.a" "$lib/lz4.o"
  fi
  for f in "$FILES"/*; do LZ4=$lib sh bench/lz4/run.sh "$f"; done >"$RAW/$at-lz4"
  awk '$1 == "liblz4" { o = $4 } $1 == "blaise" { print $4 / o }' "$RAW/$at-lz4" | row "lz4 decompress" LZ4
  awk '$1 == "liblz4" { o = $3 } $1 == "blaise" { print $3 / o }' "$RAW/$at-lz4" | row "lz4 compress" LZ4

  while read -r l original flags; do
    LIBS=$UP OLD=$flags sh bench/libs/run.sh "$l" </dev/null >"$RAW/$at-$l"
    awk '$NF ~ /^[0-9.]+$/ && $(NF - 1) ~ /\/s$/ { print $NF }' "$RAW/$at-$l" | row "$l" "$original"
  done <<X
xxhash xxHash -O3
regex tiny-regex-c -O3
tinyexpr tinyexpr -O2
fft kissfft -O3
ini inih -O3
aes tiny-AES-c -O3
qoi qoi -O3
perlin stb_perlin -O3
X
}

std() {
  BLAISE=$OUT/blaise sh bench/std/run.sh >"$RAW/$at-std"
  while read -r job name; do
    awk -v job="$job" '$1 == job { print $3 / $2 }' "$RAW/$at-std" | row "$name" Go
  done <<X
Gzip deflate
Gunzip inflate
Crc32 crc32
Sha256 sha256
Sha512 sha512
Json json
X
}

r=1
while [ "$r" -le "$TIMES" ]; do
  for CXX in ${COMPILERS:-g++ clang++}; do
    case $CXX in
      *clang++*) CC=$(echo "$CXX" | sed 's/clang++/clang/') ;;
      *) CC=$(echo "$CXX" | sed 's/g++/gcc/') ;;
    esac
    export CC CXX
    at=$r-$CXX
    echo "round $r of $TIMES, $CXX" >&2
    ports
    std
  done
  r=$((r + 1))
done

printf 'name\toriginal\tcompiler\tratio\tlow\thigh\n'
awk -F '\t' -v OFS='\t' '
  { k = $1 OFS $2 OFS $3; if (!(k in n)) order[++rows] = k; v[k, ++n[k]] = $4 }
  END {
    for (i = 1; i <= rows; i++) {
      k = order[i]; m = n[k]
      for (a = 2; a <= m; a++)
        for (b = a; b > 1 && v[k, b] + 0 < v[k, b - 1] + 0; b--) { t = v[k, b]; v[k, b] = v[k, b - 1]; v[k, b - 1] = t }
      mid = m % 2 ? v[k, (m + 1) / 2] : (v[k, m / 2] + v[k, m / 2 + 1]) / 2
      printf "%s\t%.2f\t%.2f\t%.2f\n", k, mid, v[k, 1], v[k, m]
    }
  }' "$OUT/rows" | sort -s -t "$(printf '\t')" -k3,3r
