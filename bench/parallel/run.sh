#!/bin/sh
# Times the loops of src/main.blz and of same.cpp on 1, 4 and all threads, and
# puts the nanoseconds side by side. Usage: BLAISE=path/to/blaise ./run.sh
set -e
cd "$(dirname "$0")"
blaise=${BLAISE:-blaise}
"$blaise" build --release . >/dev/null
out=generated
"${CXX:-c++}" -std=c++20 -O2 -fno-tree-slp-vectorize same.cpp -o $out/same -pthread
all=$(getconf _NPROCESSORS_ONLN)
echo "load before: $(uptime | sed 's/.*load/load/')"
for n in 1 4 "$all"; do
  BLAISE_WORKERS=$n $out/parts >$out/b$n
  BLAISE_WORKERS=$n $out/same >$out/c$n
done
echo "loop length | Blaise 1, 4, $all threads | C++ 1, 4, $all threads (ns)"
paste -d' ' $out/b1 $out/b4 "$out/b$all" $out/c1 $out/c4 "$out/c$all" |
  awk '{ printf "%-4s %8d | %9d %9d %9d | %9d %9d %9d\n", $1, $2, $3, $7, $11, $15, $19, $23 }'
echo "load after: $(uptime | sed 's/.*load/load/')"
