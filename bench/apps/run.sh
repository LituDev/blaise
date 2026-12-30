#!/bin/sh
# bench/apps/run.sh [APP]... builds the ten showcase programs of examples/ (or
# those named), checks what each answers, and times it: beside a rival where the
# machine has one. It takes about a minute, and 1.5 GB of disk for as long as it runs.
#
#   ROWS    rows for brc (default 50000000, 700 MB)
#   BLAISE  the compiler (default: built from this repository)
#   CC      C compiler (default clang)
set -eu
cd "$(dirname "$0")/../.."
CC=${CC:-clang}
ROWS=${ROWS:-50000000}
APPS=${*:-brc seek tally vault life chess glint kv dns pulse}
OUT=$(mktemp -d)
SERVER=""
finish() {
  if [ -n "$SERVER" ]; then kill "$SERVER" 2>/dev/null || true; fi
  rm -rf "$OUT"
}
trap finish EXIT
trap 'exit 1' INT TERM
if [ -z "${BLAISE:-}" ]; then
  BLAISE=$OUT/blaise
  go build -o "$BLAISE" ./cmd/blaise
fi

say() { printf '\n== %s\n' "$*"; }
has() { command -v "$1" >/dev/null 2>&1; }
# best LABEL COMMAND... is the shortest of five runs, in milliseconds.
best() {
  label=$1
  shift
  python3 - "$label" "$@" <<'PY'
import subprocess, sys, time
times = []
for _ in range(5):
    t = time.perf_counter()
    r = subprocess.run(sys.argv[2:], stdout=subprocess.DEVNULL)
    times.append(time.perf_counter() - t)
    if r.returncode > 1:
        sys.exit(f"{sys.argv[1]} failed")
print(f"  {sys.argv[1]:<34}{min(times) * 1000:9.1f} ms")
PY
}
same() {
  if cmp -s "$1" "$2"; then echo "  answers agree with $3"; else echo "  ANSWERS DIFFER from $3"; exit 1; fi
}
# serve PORT PROGRAM [ARGUMENT]... starts a server and waits until it is there.
serve() {
  port=$1
  shift
  PORT=$port "$@" >"$OUT/server" 2>&1 &
  SERVER=$!
  sleep 0.5
}
stop() {
  kill "$SERVER" 2>/dev/null || true
  wait "$SERVER" 2>/dev/null || true
  SERVER=""
}

for app in $APPS; do
  say "$app"
  "$BLAISE" build --release "examples/$app" >/dev/null
  bin=examples/$app/generated/$app
  case $app in
  brc)
    $CC -O3 -march=native -pthread -o "$OUT/brc_c" bench/apps/brc.c -lm
    "$bin" make "$OUT/rows" 1000000
    "$bin" "$OUT/rows" >"$OUT/a"
    python3 - "$OUT/rows" >"$OUT/b" <<'PY'
import math, sys
d = {}
for line in open(sys.argv[1], encoding="utf-8"):
    name, x = line.rstrip("\n").split(";")
    x = int(x.replace(".", ""))
    s = d.setdefault(name.encode(), [x, x, 0, 0])
    s[0] = min(s[0], x); s[1] = max(s[1], x); s[2] += x; s[3] += 1
def f(x):
    return f"{'-' if x < 0 else ''}{abs(x) // 10}.{abs(x) % 10}"
for k in sorted(d):
    a, b, t, n = d[k]
    print(f"{k.decode()}={f(a)}/{f(math.floor(t / n + 0.5))}/{f(b)}")
PY
    tr -d '{}' <"$OUT/a" | sed 's/, /\n/g' >"$OUT/a2"
    same "$OUT/a2" "$OUT/b" "Python's, on a million rows"
    "$bin" make "$OUT/rows" "$ROWS"
    best "brc, $ROWS rows, 10 tasks" "$bin" "$OUT/rows" 10
    best "C, 10 threads" "$OUT/brc_c" "$OUT/rows" 10
    best "brc, 1 task" "$bin" "$OUT/rows" 1
    best "C, 1 thread" "$OUT/brc_c" "$OUT/rows" 1
    rm -f "$OUT/rows"
    ;;
  seek)
    [ -f "$OUT/log" ] || { "$BLAISE" build --release examples/tally >/dev/null; examples/tally/generated/tally make "$OUT/log" 2000000; }
    "$bin" -c '"status":503' "$OUT/log" | sed 's/.*://' >"$OUT/a"
    grep -c '"status":503' "$OUT/log" >"$OUT/b"
    same "$OUT/a" "$OUT/b" "grep's"
    best "seek, 450 MB" "$bin" -c '"status":503' "$OUT/log"
    if has rg; then best "ripgrep" rg -c -F '"status":503' "$OUT/log"; fi
    ;;
  tally)
    [ -f "$OUT/log" ] || "$bin" make "$OUT/log" 2000000
    head -n 100000 "$OUT/log" >"$OUT/some"
    "$bin" "$OUT/some" by .service of .request.ms where .status '>=' 500 | awk 'NR > 1 { print $6, $1, $2, $5 }' | sort >"$OUT/a"
    python3 - "$OUT/some" >"$OUT/b" <<'PY'
import json, sys
d = {}
for line in open(sys.argv[1]):
    x = json.loads(line)
    if x["status"] >= 500:
        d.setdefault(x["service"], []).append(x["request"]["ms"])
for k in sorted(d):
    print(k, len(d[k]), f"{sum(d[k]) / len(d[k]):.2f}", f"{max(d[k]):.2f}")
PY
    same "$OUT/a" "$OUT/b" "Python's, on 100,000 lines"
    best "tally, 2,000,000 lines" "$bin" "$OUT/log" by .service of .request.ms where .status '>=' 500
    best "tally, 100,000 lines" "$bin" "$OUT/some" by .service of .request.ms where .status '>=' 500
    if has jq; then best "jq, 100,000 lines" jq -n 'reduce (inputs | select(.status >= 500)) as $l ({}; .[$l.service] |= [(.[0] // 0) + 1, (.[1] // 0) + $l.request.ms])' "$OUT/some"; fi
    ;;
  vault)
    [ -f "$OUT/log" ] || { "$BLAISE" build --release examples/tally >/dev/null; examples/tally/generated/tally make "$OUT/log" 2000000; }
    if ! "$bin" new "$OUT/me"; then
      echo "  left out: OpenSSL here has no ML-KEM (3.5 has)"
      continue
    fi
    best "seal, 450 MB" "$bin" seal "$OUT/me.pub" "$OUT/log" "$OUT/sealed"
    best "open" "$bin" open "$OUT/me.key" "$OUT/sealed" "$OUT/again"
    same "$OUT/log" "$OUT/again" "what was sealed"
    printf x | dd of="$OUT/sealed" bs=1 seek=1000000 conv=notrunc 2>/dev/null
    rm -f "$OUT/again"
    if "$bin" open "$OUT/me.key" "$OUT/sealed" "$OUT/again" 2>/dev/null || [ -e "$OUT/again" ]; then
      echo "  A CHANGED FILE WAS OPENED"
      exit 1
    fi
    echo "  a changed byte is found"
    best "openssl enc, not proven" openssl enc -aes-256-ctr -pbkdf2 -k x -in "$OUT/log" -out "$OUT/sealed"
    rm -f "$OUT/sealed" "$OUT/again"
    ;;
  life) "$bin" bench ;;
  chess)
    "$bin" count 6 | tail -n 1 | tee "$OUT/a"
    grep -q '119,\{0,1\}060,\{0,1\}324' "$OUT/a" || { echo "  WRONG: there are 119060324"; exit 1; }
    "$bin" best 1000
    ;;
  glint)
    "$bin" "$OUT/a.png" 8 1 >/dev/null
    "$bin" "$OUT/b.png" 8 10
    same "$OUT/a.png" "$OUT/b.png" "those of one task"
    ;;
  kv)
    $CC -O2 -o "$OUT/kvload" bench/apps/kvload.c
    serve 7391 "$bin"
    for pipeline in 1 16 64; do "$OUT/kvload" 7391 50 $pipeline 2; done
    stop
    if has redis-server; then
      echo "  redis-server:"
      LC_ALL=C redis-server --port 7392 --save '' --appendonly no >/dev/null &
      SERVER=$!
      sleep 0.5
      for pipeline in 1 16 64; do "$OUT/kvload" 7392 50 $pipeline 2; done
      stop
    fi
    ;;
  dns)
    $CC -O2 -o "$OUT/dnsload" bench/apps/dnsload.c
    serve 7393 "$bin" examples/dns/zone.txt
    "$OUT/dnsload" 7393 16 2
    stop
    echo "  a bare UDP echo in C:"
    "$OUT/dnsload" 0 7394 0 &
    SERVER=$!
    sleep 0.5
    "$OUT/dnsload" 7394 16 2
    stop
    ;;
  pulse)
    $CC -O2 -o "$OUT/pulseload" bench/apps/pulseload.c
    for every in 250 1; do
      EVERY=$every
      export EVERY
      serve 7395 "$bin"
      echo "  a sample every $every ms:"
      "$OUT/pulseload" 7395 200 2
      stop
    done
    ;;
  *)
    echo "  there is no such program here"
    exit 1
    ;;
  esac
done
