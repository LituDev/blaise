#!/bin/sh
# bench/http/run.sh times four HTTP/1.1 servers giving the same 13-byte
# "Hello, World!" over keep-alive, with wrk on loopback:
#   hello   examples/hello, `blaise build --release`: one light task for each
#           client, on 1 worker (BLAISE_WORKERS), then on LIGHT_WORKERS
#   bare    bench/http/bare, the same without std.net.http, on 1 worker
#   nginx   return 200 from nginx.conf, 1 worker, then NGINX_WORKERS
#   hyper   bench/http/hyper on tokio: current_thread, then HYPER_THREADS
# The rows of one worker compare the servers like for like, but for this: hello
# has two threads beside its worker, one that accepts and one that looks for held
# workers, and they sleep nearly always. Bind each server to one core to be exact.
# The other rows show what those that can use more cores get from them. wrk shares
# the machine.
#
#   CONNS          connection counts (default "50 200 1000")
#   DURATION       wrk -d per run (default 10s)
#   WRK_THREADS    wrk -t (default 4)
#   LIGHT_WORKERS  hello's multi-worker row (default: the core count)
#   NGINX_WORKERS  nginx's multi-worker row (default: the core count)
#   HYPER_THREADS  hyper's multi-thread row (default: the core count)
set -eu
cd "$(dirname "$0")/../.."
CONNS=${CONNS:-"50 200 1000"}
DURATION=${DURATION:-10s}
WRK_THREADS=${WRK_THREADS:-4}
CORES=$(getconf _NPROCESSORS_ONLN)
LIGHT_WORKERS=${LIGHT_WORKERS:-$CORES}
NGINX_WORKERS=${NGINX_WORKERS:-$CORES}
HYPER_THREADS=${HYPER_THREADS:-$CORES}
OUT=$(mktemp -d)
PID=""
stop() {
  if [ -n "$PID" ]; then kill "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; fi
  PID=""
}
trap 'stop; rm -rf "$OUT"' EXIT
ulimit -n 65536 2>/dev/null || ulimit -n "$(ulimit -Hn)"

go run ./cmd/blaise build --release examples/hello >/dev/null
go run ./cmd/blaise build --release bench/http/bare >/dev/null
(cd bench/http/hyper && cargo build --release -q)

# free_port asks the system for a port no one listens on.
free_port() { python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])'; }

wait_up() {
  i=0
  until curl -s -o /dev/null "http://127.0.0.1:$1/"; do
    i=$((i+1)); [ $i -lt 100 ] || { echo "server on $1 did not start" >&2; exit 1; }
    sleep 0.05
  done
}

# bench NAME PORT runs wrk at each connection count against the server.
bench() {
  wait_up "$2"
  curl -s "http://127.0.0.1:$2/" | grep -q '^Hello, World!$' || { echo "$1: wrong body" >&2; exit 1; }
  for c in $CONNS; do
    t=$WRK_THREADS; [ "$c" -lt "$t" ] && t=$c
    r=$(wrk -t"$t" -c"$c" -d"$DURATION" --latency "http://127.0.0.1:$2/")
    rps=$(echo "$r" | awk '/Requests\/sec/ {printf "%.0f", $2}')
    p50=$(echo "$r" | awk '$1=="50%" {print $2}')
    p99=$(echo "$r" | awk '$1=="99%" {print $2}')
    errs=$(echo "$r" | awk '/Socket errors|Non-2xx/ {print}' | tr '\n' ' ')
    printf '| %-22s | %5s | %9s | %8s | %8s | %s\n' "$1" "$c" "$rps" "$p50" "$p99" "${errs:-}|"
  done
}

printf '| %-22s | %5s | %9s | %8s | %8s | %s\n' server conns req/s p50 p99 'errors |'
printf '|%s|\n' '---|---|---|---|---|---'

L=examples/hello/generated/hello
p=$(free_port); PORT=$p BLAISE_WORKERS=1 $L >/dev/null & PID=$!
bench "hello (1 worker)" "$p"; stop
p=$(free_port); PORT=$p BLAISE_WORKERS=$LIGHT_WORKERS $L >/dev/null & PID=$!
bench "hello ($LIGHT_WORKERS workers)" "$p"; stop
p=$(free_port); PORT=$p BLAISE_WORKERS=1 bench/http/bare/generated/bare >/dev/null & PID=$!
bench "bare (1 worker)" "$p"; stop

nginx_run() {
  mkdir -p "$OUT/ngx/logs" "$OUT/ngx/tmp"
  sed -e "s/WORKERS/$1/" -e "s/PORT/$2/" bench/http/nginx.conf >"$OUT/ngx/nginx.conf"
  nginx -p "$OUT/ngx" -c nginx.conf & PID=$!
}
p=$(free_port); nginx_run 1 "$p"; bench "nginx (1 worker)" "$p"; stop
p=$(free_port); nginx_run "$NGINX_WORKERS" "$p"; bench "nginx ($NGINX_WORKERS workers)" "$p"; stop

H=bench/http/hyper/target/release/hello-hyper
p=$(free_port); PORT=$p THREADS=1 $H & PID=$!
bench "hyper (current_thread)" "$p"; stop
p=$(free_port); PORT=$p THREADS=$HYPER_THREADS $H & PID=$!
bench "hyper ($HYPER_THREADS threads)" "$p"; stop
