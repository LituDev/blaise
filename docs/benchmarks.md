# Measurements

Ten small C and C++ libraries were ported, each in a different area, and
compared with the originals: for behaviour by a fuzzer that feeds both the
same inputs, and for speed. Numbers are from an Apple M4, clang -O2, the
port built as `blaise build --release` builds it. They move by a few
percent from run to run.

**To be measured again** (30 December 2026): the times of picohttpparser, cJSON
and LZ4 below. Their scripts have changed since: the port now gets every flag of
a release build, and picohttpparser and cJSON the same ones instead of `-O2`.

## All ports on one machine

**2.0 means twice as fast as the original, 0.5 half as fast.** Ryzen 9 9950X, Linux, the same compiler on
both sides, the originals with -O3 (tinyexpr with -O2), December 2026. The sections on single
ports below are older and from the M4. To do it again: `sh bench/table.sh`.

| Program | Beside | clang 19 | g++ 14 |
|---|---|---|---|
| [Regular expressions](../bench/ports/regex) | tiny-regex-c | 4.1 | 3.4 |
| [INI files](../examples/ini) | inih | 3.9 | 4.1 |
| [Formulas](../examples/tinyexpr) | tinyexpr | 2.0 | 2.0 |
| [AES](../bench/ports/aes) | tiny-AES-c | 1.9 | 2.0 |
| [QOI images](../examples/qoi) | qoi | 1.9 | 1.2 |
| [JSON](../bench/ports/cjson), reading | cJSON | 1.6 | 1.4 |
| [JSON](../bench/ports/cjson), writing | cJSON | 1.1 | 0.7 |
| [xxHash](../examples/xxhash) | xxHash, scalar | 1.0 | 1.0 |
| [Fourier transform](../examples/fft) | kissfft | 0.96 | 0.96 |
| [HTTP requests](../bench/ports/picohttp), reading | picohttpparser | 0.93 | 0.80 |
| [LZ4](../examples/lz4), packing | LZ4 | 0.89 | 0.95 |
| [LZ4](../examples/lz4), unpacking | LZ4 | 0.84 | 0.82 |
| [Perlin noise](../examples/perlin) | stb_perlin | 0.82 | 1.4 |

Where a port is much faster, that is its design more than the language: the same could be
written in C. Every cause of slowness found so far is in [slow.md](slow.md).

## picohttpparser ([bench/ports/picohttp](../bench/ports/picohttp), 530 lines)

Requests, responses, headers and chunked bodies.

On 2,000,000 mutated inputs (953,000 accepted, 449,000 partial, 598,000
invalid) the two return the same result, fields and headers every time.

| ns per request, three runs | original | Blaise |
|---|---|---|
| The request of the original's `bench.c` (703 bytes) | 172 | 164–165 |
| 256 generated requests (1.4 kB on average) | 310–314 | 263–266 |

About 5% faster on the one short request, and 18% on the longer ones.

## cJSON ([bench/ports/cjson](../bench/ports/cjson), 1,600 lines)

Parsing, printing (formatted or not), minifying, and the functions that
build and edit a tree: add, insert, detach, delete, replace, duplicate,
compare. Where the original links structs with pointers, the port keeps the
values in a table whose rows name each other by ID. A handle that is stale,
forged, or already attached somewhere is an error the caller gets back; in
the original the first two are undefined behaviour.

Not ported: references to values and constant names, raw values,
`cJSON_Utils`, and the shorthands that are two calls.

Behaviour:

| Check | Inputs | Differences |
|---|---|---|
| Parse and print, files of JSONTestSuite and nativejson-benchmark | 321 files | 0 |
| Parse, print and minify, mutated inputs | 2,100,000 | 0 |
| Sequences of edits applied to both trees, then compared and printed | 630,000 inputs, 498,000 trees edited | 0 |

The parse and edit fuzzers were also run with the address and
undefined-behaviour sanitizers on (100,000 and 30,000 inputs).

Throughput, MB/s:

| | parse, original | parse, Blaise | print, original | print, Blaise |
|---|---|---|---|---|
| twitter.json | 504–572 | 1079 | 647–697 | 767–784 |
| citm_catalog.json | ~700 | 1236–1270 | ~385 | 571–586 |
| canada.json | 246 | 375 | 42 | 42 |

Going through the C header instead of calling the generated C++ directly
costs 1 to 5%: arguments are tested and lists copied at the boundary.

The port is faster mostly because of its layout, not the language: one
table of nodes and one buffer of strings instead of an allocation per value
and per string. `canada.json` is numbers, and printing a number is the same
work in both.

One regression is known and not fixed. Splitting the port into modules made
printing about 5% slower than when the printer sat in the module that owns
the tree (citm 617 to 583 MB/s, twitter 810 to 784): the printer now reads
each node through a function of the tree module. Lazily committed tables
were suspected first and measured not to be the cause.

## Eight more

Each driver in [bench/libs](../bench/libs) first checks that the port gives the
same results as the original, then times the two in turn, compiled alike.
The ratio is the port's speed over the original's: the geometric mean of the
driver's rows, then the slowest and the fastest row.

| Port | Original | Compared on | Ratio | Rows |
|---|---|---|---|---|
| [regex](../bench/ports/regex) | kokke/tiny-regex-c | 381,604 searches | 3.6 | 0.77–11.3 |
| [tinyexpr](../examples/tinyexpr) | codeplea/tinyexpr | 300,000 expressions | 1.8 | 1.3–2.7 |
| [fft](../examples/fft) | mborgerding/kissfft | 576 transforms, to 1e-7 | 1.7 | 1.5–2.1 |
| [ini](../examples/ini) | benhoyt/inih | 300,000 texts | 1.6 | 1.6–1.7 |
| [aes](../bench/ports/aes) | kokke/tiny-AES-c | 3,000 keys, all modes | 1.6 | 1.1–2.6 |
| [qoi](../examples/qoi) | phoboslab/qoi | 8 images, 20,000 damaged files | 1.7 | 0.84–3.8 |
| [perlin](../examples/perlin) | nothings/stb, stb_perlin | 65,536 points, bit for bit | 1.4 | 1.1–1.7 |
| [xxhash](../examples/xxhash) | Cyan4973/xxHash, scalar | 670 lengths | 1.0 | 0.99–1.03 |

What the means hide:

- The ports are not the same programs line for line, and where one is much
  faster it is by design, not by language: regex turns a class into a set of
  256 bits, tinyexpr runs a list of instructions where the original walks a
  tree through function pointers, aes works on whole columns. The same could
  be written in C.
- The slow rows are real. qoi loses 15% encoding noise and 7% decoding it,
  and compiling a regex up to 9%.
- xxHash is compared with XXH32 and XXH64, not with XXH3 and its vector code.
  Its long XXH32 inputs would be 9% faster with clang's SLP pass, which
  `blaise build --release` turns off because it halves the port's speed.
- [docs/slow.md](slow.md) lists every cause of slowness found so far, and
  whether the language, the compiler or the port was at fault.
- LZ4 is ported too: 1 to 6% slower than liblz4 decompressing, and from 4%
  slower to 3% faster compressing. On a Ryzen 9950X, against liblz4 1.10.0 with its own
  `-O3`, it is 8 to 13% slower decompressing with clang 19 and 11 to 17% with GCC 14, and 6 to
  7% compressing with clang (30 December 2026).
- The regex fuzzer found that the original reports a wrong match length for
  some patterns (4,339 of 90,656 checked against `std::regex`).

## Loops on several threads ([bench/parallel](../bench/parallel))

Three `parallel for` loops, and the same in C++ with the same parts: on one
thread a plain loop, on several a small pool that takes parts from an atomic
counter. Apple M4 with 4 fast and 6 slow cores. The machine was in use, with a
load of 4 to 5. The middle one of three runs, in microseconds, on 1, 4 and 10
threads:

| Loop | Numbers | Blaise 1 | 4 | 10 | C++ 1 | 4 | 10 |
|---|---|---|---|---|---|---|---|
| 100 dependent steps for each number, parts of 64 | 256 | 14 | 13 | 12 | 15 | 11 | 23 |
| | 1,024 | 57 | 31 | 31 | 57 | 25 | 34 |
| | 4,096 | 227 | 82 | 70 | 227 | 68 | 74 |
| | 16,384 | 906 | 281 | 180 | 906 | 258 | 180 |
| | 1,048,576 | 58,000 | 16,000 | 8,500 | 58,000 | 15,500 | 8,750 |
| One multiplication and addition, parts of 1,024 | 4,096 | 0.2 | 1.6 | 5.9 | 0.3 | 7.6 | 21 |
| | 65,536 | 5.4 | 15 | 22 | 6.8 | 18 | 29 |
| | 1,048,576 | 86 | 102 | 164 | 109 | 113 | 105 |
| A sum, with a second block, parts of 4,096 | 65,536 | 2.4 | 7.3 | 17 | 2.6 | 10 | 23 |
| | 1,048,576 | 39 | 39 | 53 | 39 | 32 | 45 |

- A dear body gains from about 20 µs of work in all: for 900 µs, 3.2 times
  faster on 4 threads and 5 times on 10; for 58 ms, 3.6 and 6.8 times.
- A cheap body with these parts is no faster on several threads, and in C++ hardly:
  a part takes a tenth of a microsecond, less than handing it out. With parts of
  16,384 the second loop takes 35 to 39 µs on 4 threads for 1,048,576 numbers,
  2.4 times faster than one thread, and 45 to 49 on 10. It gains from about
  262,144 numbers, and with 65,536 it is still slower.
- The sum gives one number for each part. Up to 256 of them wait for the second
  block. With 32, whatever their size, it took 113 to 160 µs on 10 threads where
  it now takes 51 to 55: parts this small had filled the places before the one
  whose turn it was had ended.
- The table is from when loops had threads of their own. Now they share those of
  the light tasks. The two were timed in turn, seven times each at a load of 6 to 11:
  1,048,576 numbers summed on 10 threads took 57 µs before and 55 after. Loops of
  over 100 µs of work differ by less than the runs do; short ones begin 2 to 4 µs
  later, so the sum of 65,536 took 16 µs and takes 21.
- How long a light task waits behind parts is in
  [light-tasks.md](light-tasks.md#the-parts-of-loops).

## An HTTP server of light tasks ([examples/hello](../examples/hello), 44 lines)

"Hello, World!" over keep-alive from `std.net.http.server`, one light task for each client, on
Linux (Ryzen 9 9950X, clang 19), against nginx 1.26, hyper 1.13 on tokio 1.54 and
Go 1.27's `net/http` (30 December 2026).

What is alike, and what is not:

- All use epoll, read the whole request, and send a Date, a type and a length. An answer
  has 115 bytes; nginx's has 154, as it adds Server and Connection.
- One request at a time on each connection: no pipelining. Nobody writes a log.
- Blaise has a deadline for each read and write, and nginx has its timeouts; this server
  of hyper has none. nginx does much more than these few lines, in what is not asked of it.
- Each server is bound to 1 core or to 4, and the clients to 12 other hardware threads,
  none on a core of the server. wrk used at most 5.7 of its 12, so the server was the limit.
- On four cores hyper and nginx are timed as they start by default and in the best setup we
  found. *Pinned* is each worker bound to a core of its own. hyper *per core* is a
  current_thread runtime of tokio for each core with a listener of its own (`SO_REUSEPORT`),
  and *one runtime* the multi-thread one. On one core hyper has the current_thread runtime.

Requests a second, wrk, runs of 3 s, the servers taken in turn: the median, the least and the
most. One core has five runs and four have seven:

| 1,000 connections | 1 core | 4 cores |
|---|---|---|
| Blaise | 306k (273k to 383k) | 1.13M (1.09M to 1.18M) |
| hyper, per core, pinned | 306k (282k to 340k) | 1.08M (1.06M to 1.14M) |
| hyper, one runtime | | 1.02M (0.97M to 1.06M) |
| nginx, pinned | 255k (244k to 347k) | 1.02M (0.97M to 1.05M) |
| Go | 143k (139k to 149k) | 0.49M (0.47M to 0.53M) |

How long an answer takes, at the same rate for each server, with 1,000 connections that
stand before the clock starts. [bench/http/load.cpp](../bench/http/load.cpp) sends at a fixed rate
and counts each request from when it was due, as wrk2 does, so a server that stops for a moment
pays for all that waited; wrk leaves those out. Four cores, in microseconds, seven runs of 4 s: the
median, and for the p99 also the least and the most:

| 500,000 requests a second | p50 | p99 | p99.9 |
|---|---|---|---|
| Blaise | 12 | 111 (57 to 653) | 2,875 |
| nginx, pinned | 12 | 113 (89 to 590) | 2,204 |
| nginx, pinned, `reuseport` | 13 | 124 (90 to 1,457) | 2,741 |
| hyper, per core, pinned | 12 | 161 (73 to 1,644) | 2,676 |
| hyper, one runtime | 16 | 2,442 (1,712 to 2,674) | 3,343 |

The same in the race before, where nothing was pinned:

| 500,000 requests a second | p50 | p99 | p99.9 |
|---|---|---|---|
| Blaise | 11 | 66 (58 to 80) | 2,662 |
| hyper, one runtime | 16 | 2,467 (2,037 to 2,884) | 3,303 |
| hyper, per core | 13 | 5,946 (423 to 8,073) | 9,934 |
| nginx, `reuseport` | 14 | 11,469 (8,146 to 22,770) | 17,316 |
| nginx | 20 | 11,780 (6,877 to 30,611) | 15,473 |
| nginx, `multi_accept on` | 15 | 16,623 (8,586 to 32,662) | 31,001 |

- Pinned, all three are level: the runs of one differ by more than what is between them.
- No worker of nginx was full: each used 53 to 70% of a core. What pinning ends is most
  likely two workers on one core for some milliseconds, while the clients of both wait. In
  Blaise a connection belongs to no worker, so another one takes it, and there is nothing to pin.
- With 200,000 a second the p99 is 41 µs for Blaise, 42 for hyper with one runtime, 79 to 91 for
  the others pinned, and 819 for Go, which cannot do 500,000.
- The p99.9 moves by up to ten times from run to run for all of them, as other work ran on
  the machine, on other cores: it orders nothing.
- This measurement found a fault of ours: a server had 128 places for clients that accept
  has not taken yet, so of 1,000 that came at once some waited a second or two. It has 4,096 now.
- The answers are tiny: most of the time is the system's. This says nothing of large bodies
  or of HTTP/2, which Blaise does not have.

## A WebSocket server ([examples/wsecho](../examples/wsecho))

It sends each message back, one light task for each client. Timed on loopback with the
load tester of uWebSockets against uWebSockets' own echo server (December 2026, no TLS, no
compression), on Linux (Ryzen 9 9950X, clang 19). Each server is bound to one core and
the tester to another; Blaise has one worker. The servers taken in turn, the median of
five runs of 8 s:

| messages/s, 50 connections | Blaise | uWebSockets | |
|---|---|---|---|
| 20 bytes | 292k | 317k | 8% behind |
| 1,000 bytes | 293k | 309k | 5% behind |
| 16,000 bytes | 192k | 214k | 10% behind |

`std.net.websocket` passes the Autobahn test suite but for its sections on
compression, which it does not have. `wsecho` itself takes messages of 64 KiB at
most, and refuses the 40 cases with larger ones as it should, with code 1009.

## A store for Redis clients ([examples/kv](../examples/kv))

Half SET and half GET of 100,000 keys with values of 32 bytes, from
[bench/apps/kvload.c](../bench/apps/kvload.c), on the same machine and in the same way: one core for
the server, another for the client, five runs of 2 s in turn, the median. redis-server
writes nothing to disk here. It can do far more than `kv`.

| requests/s | kv | kv before | redis-server |
|---|---|---|---|
| 50 clients, 1 request at a time | 272k | 273k | 249k |
| 50 clients, 16 at a time | 2.75M | 3.01M | 2.25M |
| 50 clients, 64 at a time | 4.94M | 5.57M | 3.85M |
| 256 clients, 1 at a time | 273k | 278k | 251k |
| 256 clients, 16 at a time | 2.66M | 2.99M | 2.30M |
| 256 clients, 64 at a time | 4.82M | 5.59M | 3.76M |
| memory after 256 clients | 51 MB | 44 MB | 30 MB |

*kv before* is an older `kv`: one thread that did everything, with one loop that waited for
all sockets at once and a buffer for each. In the `kv` of now one light task keeps the data,
and each client is a task that hands its commands over and waits for the answers. No two
tasks ever have the data at the same time, and each client reads as a program for
one client does. This is what it costs:

- With one request at a time nearly nothing: the time is the system's.
- With 16 or 64 at a time it is 9 to 14% behind the older one. With 16, about half of
  that is that each command is read twice: by the client's task, to know where it ends, and
  by the task with the data. The first reading stays, so that a client that sends a large
  command in small pieces costs its own task time and not the others. The rest is
  the handing over.
- With 8 workers on 8 cores instead of one it answers 3.37M with 50 clients and 16 at a
  time, but 247k with 1 at a time, less than on one core. One task has the data, so more
  cores help only with the reading and sending. The client has one thread, which
  may be the limit there.

## A dashboard for many viewers ([examples/pulse](../examples/pulse))

On the same machine, one core for the server and one for the viewers of
[bench/apps/pulseload.c](../bench/apps/pulseload.c), five runs of 4 s, the median. *Before* is an
older `pulse` with one loop over all sockets; now each viewer is a light task. Others
compiled on the machine meanwhile, on other cores.

| | pulse | before |
|---|---|---|
| 200 viewers, a sample each millisecond | 186k samples/s | 198k |
| 3,500 viewers, 4 samples a second | all 14,000 a second arrive | the same |
| memory with 3,500 viewers | 59 MB | 37 MB |

To run these:

```bash
PICO=/path/to/picohttpparser sh bench/picohttp/run.sh
```

```bash
PICO=/path/to/picohttpparser sh bench/picohttp/run.sh fuzz 2000000
```

```bash
CJSON=/path/to/cJSON sh bench/cjson/run.sh
```

```bash
LIBS=/path/to/checkouts sh bench/libs/run.sh
```

```bash
sh bench/http/run.sh
```

```bash
sh bench/apps/run.sh kv pulse
```

That one binds nothing to a core, so its figures differ from those above.

```bash
sh bench/std/run.sh
```

Each script lists its other modes at the top.

## Ten programs

[docs/showcase.md](showcase.md) has ten programs, 300 to 1,300 lines each:
the billion-row challenge, a text search, a JSON-lines tool, a Redis-compatible
store, a DNS server, a path tracer, Life, a chess engine, a post-quantum file vault
and a live dashboard. `sh bench/apps/run.sh` checks what they answer and times
them.

## The compiler, fuzzed

On a Ryzen 9950X in December 2026, `blaise fuzz` tried 125,000 random changes of the
examples and the tests, half of the last 67,000 with GCC and the rest with clang. What
still checked, about a third, ran under the sanitizers, and again as a release where its
output does not depend on timing. None read or wrote out of bounds, overflowed or
answered differently as a release. There were two findings:

- A driver that is told of a device where there is none stops at its first read. That
  is as it should be, and no longer counted.
- A program with tables of 13 GB did not link, since x86-64 code does not reach so far
  by default. It does now, and on Windows and ARM, where nothing helps, the build says so.

The library was compared with Go's on 430 sets of random inputs, up to 3,000 for each
function in a set. That found four faults, all fixed: PEM blocks that OpenSSL reads were
refused, and one that is none was taken; a cookie lost the blanks before its value; an
HTTP request was taken that writes its length twice in different ways; and glibc gives
the wrong sign to some remainders of 0, which `std.math` now corrects. The other
differences were Go's own ways, which its test leaves out.
