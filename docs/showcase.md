# Ten programs in Blaise

Each is a whole program of 300 to 1,300 lines with its tests, proven never to
read or write out of bounds, overflow or run out of stack. The numbers are from
an Apple M4 (4 fast and 6 slower cores) and a Ryzen 9950X, December 2026. To check the answers and
time all ten, which takes about a minute:

```bash
sh bench/apps/run.sh
```

Build one with `blaise build --release examples/NAME`; the program is then
`examples/NAME/generated/NAME`.

| Program | What it does | On the M4 | Beside it |
|---|---|---|---|
| [brc](../examples/brc) | temperatures per station, from a file of rows | 50 million rows (700 MB) in 67 ms; 0.33 s on one task | the same approach in C, written for this: 100 ms; 0.63 s |
| [seek](../examples/seek) | finds a text in files | 450 MB in 15 ms | ripgrep: 49 ms |
| | | 133,000 files in 2.5 s | ripgrep: 2.8 s |
| [tally](../examples/tally) | groups and measures JSON lines | 100,000 lines in 8 ms; 2 million in 92 ms | jq: 100,000 in 279 ms |
| [kv](../examples/kv) | a store for Redis clients | timed on the Ryzen only, below | |
| [dns](../examples/dns) | an authoritative DNS server | 214,000 answers/s | a C program that only echoes: 283,000 |
| [glint](../examples/glint) | a path tracer | 64 million rays/s; 9.5 million on one task | |
| [life](../examples/life) | Conway's Life, 16.8 million cells | 67 billion cells/s on one core | |
| [chess](../examples/chess) | a chess engine | 411 million moves/s counted; 6.5 million positions/s searched, one core | |
| [vault](../examples/vault) | seals files against quantum computers | 450 MB sealed in 0.14 s, opened in 0.21 s | `openssl enc`, one thread and no proof of the contents: 0.27 s |
| [pulse](../examples/pulse) | a live dashboard in the browser | timed on the Ryzen only, below | |

The same on Linux, in a container with 24 of the 32 threads of a Ryzen 9 9950X, which
other work shared, built with clang 19 for any x86-64:

| Program | On the Ryzen | Beside it |
|---|---|---|
| brc | 45 ms on ten tasks; 0.38 s on one | C: 48 ms; 0.36 s |
| seek | 450 MB in 11 ms | ripgrep: 43 ms |
| | 52,000 files in 38 ms | ripgrep: 36 ms |
| tally | 100,000 lines in 4 ms; 2 million in 46 ms | jq: 100,000 in 183 ms |
| kv, on one core | 272,000 requests/s; 4.9 million 64 at a time | redis-server, which can do far more, on one core: 249,000; 3.8 million |
| dns | 684,000 answers/s | the echo in C: 817,000 |
| glint | 84 million rays/s | |
| life | 66 billion cells/s; about three times that with `--cpu native` | |
| chess | 390 million moves/s counted | |
| vault | sealed in 74 ms, opened in 76 ms | `openssl enc`: 239 ms |
| pulse, on one core | 3,500 viewers live; 186,000 samples/s to 200 viewers | |

The rivals were run once or a few times on one machine, with the file already in
memory. ripgrep does more than `seek`: patterns, and skipping what git ignores
(turned off here). jq is a whole language and runs on one core.

## What each shows

**brc** splits a file between tasks at whatever byte, finds where lines start
again, and merges what they find. The inner loop reads three lines at once and has
no branch that depends on the data.

```bash
examples/brc/generated/brc make rows.txt 10000000
```

```bash
examples/brc/generated/brc rows.txt 10
```

**seek** looks for the two rarest bytes of the text, sixteen places at a time, and
compares only where both are. Each task walks through folders, opens
what it finds, and gives folders to whoever has none.

```bash
examples/seek/generated/seek -c TODO src
```

**tally** answers a question about a log without reading what the question does not
need: values that nobody asked for are skipped sixteen bytes at a time.

```bash
examples/tally/generated/tally make log.jsonl 1000000
```

```bash
examples/tally/generated/tally log.jsonl by .service of .request.ms where .status '>=' 500
```

**kv** speaks Redis's protocol: strings, counters, expiry, pipelines. All of its
memory is there from the start, so it cannot run out of it later. One light task keeps
the data, and each client is another that hands its commands over.
[benchmarks.md](benchmarks.md#a-store-for-redis-clients-exampleskv) has what that costs
beside an older `kv` that did all in one loop: nearly nothing with one request at a
time, 9 to 14% with many.

```bash
PORT=6379 examples/kv/generated/kv
```

**dns** serves a zone file: wildcards, chains of CNAME, EDNS. Its tests give it
20,000 broken packets.

```bash
examples/dns/generated/dns examples/dns/zone.txt
```

**glint** traces light through a tree of boxes. Each row has its own random numbers,
so the picture is the same, byte for byte, on one task or ten.

![Spheres of glass, metal and colour, drawn by glint](pictures/glint.jpg)

```bash
examples/glint/generated/glint picture.png 64
```

**life** keeps 64 cells in a word and adds up neighbours with logic alone. It reads
patterns in RLE and writes a GIF.

```bash
examples/life/generated/life gun.gif examples/life/patterns/gun.rle 120
```

**chess** counts the 119,060,324 games of six half-moves exactly, finds mates, and
plays in any program that speaks UCI.

```bash
examples/chess/generated/chess best 1000
```

**vault** makes each file's key from two exchanges, ML-KEM-768 and X25519, so that
who wants it has to break both. A file is sealed in pieces, each proven with its
place: a changed byte, a piece moved or an end cut off is found, and nothing is left
under the name asked for. It needs OpenSSL 3.5 or later. Nobody but its author has
looked for mistakes in it, so do not trust it with what matters.

```bash
examples/vault/generated/vault new me
```

**pulse** shows each core, the memory and the network four times a second. A sample
is made once, and the same bytes go to everyone; who comes later gets the last
minute first, and who reads slowly holds up nobody.

![Pulse while glint runs on one task, then four, then ten](pictures/pulse.jpg)

In the picture, `glint` runs on one task, which wanders over the four fast cores,
then on four, which fill them, then on ten.

```bash
PORT=8090 examples/pulse/generated/pulse
```

## What they changed in Blaise

Writing them found one bug in the compiler (a record could not hold channels of a
type declared after it) and some gaps, all closed: AES by the processor's own instructions
in `std.crypto`, 35 times faster; channels that wake only who can go on;
`os.update`; C++ headers of a project's own in `imports/`; and C++ that may change a
buffer in place. [slow.md](slow.md) has what each was worth.
