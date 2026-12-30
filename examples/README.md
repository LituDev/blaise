# Examples

Small projects written against [the spec](../SPEC.md). Each is a complete
project in the layout the spec requires, and each passes `blaise check` and
`blaise test`.

| Project | Module | What it exercises |
|---|---|---|
| `ratelimit` | `limit.bucket` | Integer ranges, facts from `if`, constants, `remove_where`, `edit_at` |
| `lrucache` | `cache.lru` | A linked list built from row IDs, module `state`, `sink` parameters |
| `tlv` | `wire.tlv` | Proving byte offsets, slices, `set` parameters, bit operations |
| `planner` | `plan.graph`, `main.blz` | A table with private columns, capabilities, a cross-module `main` |
| `voice` | `voice`, `opus` | Foreign code: a contract for libopus, owned handles |
| `crunch` | `main.blz` | A sum split between two tasks |
| `sigwatch` | `main.blz`, `sig` and `os` contracts | Worker threads plus a thread that waits for signals sent with `kill` (USR1, USR2, HUP, INT, TERM, QUIT) and prints what each one does |
| `logscan` | `main.blz` | A log file read a line at a time with `std.os`, bad lines counted apart |
| `udpcount` | `main.blz` | Datagrams received with `std.net.udp`, the ones too long counted apart |
| `lz4` | `lz4.block` | The LZ4 block format written from its description: a decoder and an encoder whose blocks liblz4 decodes, proven offsets into `Bytes` |
| `qoi` | `image.qoi` | A port of the QOI image format: growable buffers written in place, constant arrays |
| `perlin` | `noise.perlin` | A port of stb_perlin's noise, bit for bit: floats, `to_int` proven by clamping |
| `xxhash` | `hash.xx` | XXH32 and XXH64: `Wrap` arithmetic, unaligned reads |
| `fft` | `signal.fft` | A port of KISS FFT for any length up to 4096: products of variables in `requires` |
| `tinyexpr` | `expr.calc` | A port of TinyExpr: a compiler to a list of instructions, a module in two files, `std.math` |
| `ini` | `config.ini` | A port of inih that returns places in the text instead of calling a handler |
| `uart` | `serial.port` | A driver for the 16550 serial port with no operating system under it: `os = "none"`, `std.mmio`, an interrupt handler; `use.c` drives it with memory in place of the device |
| `browse` | `browse.folder`, `main.blz` | Looks through folders and files in the terminal, with `std.term` and `std.term.screen` |
| `skim` | `skim.mat`, `skim.world`, `skim.scene`, `gpu contract`, `main.blz` | A 3D game on SDL3's GPU interface, bound by `imports/gpu.contract` and its header, which another project can copy: a ship between towers, with shadows, fog and boxes drawn by the thousand; it can play itself and draw without a window |
| `notes` | `main.blz` | Notes in a SQLite database with a full-text search, by `std.database.sqlite` |
| `echo` | `main.blz` | A TCP server that sends back what it gets: a light task for each client, which waits in a `select` for its socket or for the server to stop |
| `hello` | `main.blz` | An HTTP/1.1 server answering "Hello, World!": one light task for each client in a group, on every core, with `std.net.http.server`; timed against nginx, hyper and Go in [docs/benchmarks.md](../docs/benchmarks.md) |
| `web` | `main.blz` | A small web server on `std.net.http.server`: a function answers each request, and the tasks of the clients share a number through a channel |
| `wsecho` | `main.blz` | A WebSocket server that sends every message back, on `std.net.websocket.line`: a light task for each of up to 256 clients |
| `drift` | `drift.game`, `sdl`, `main.blz` | A native game on SDL3 with no C++ of its own: a contract for SDL, tables of rocks, sparks and particles, floats, tests of the game logic |
| `ink` | `ink.fluid`, `ink.flies`, `sdl`, `main.blz` | Ink in water, 921,600 cells moved at each frame by `parallel for`, and 20,000 fireflies that leave ink where they pass, each a light task in a group. Space gives the work to one core or to all: build it with `--release` |
| `brc` | `brc.stations`, `main.blz` | The billion-row challenge: temperatures per station from a file of any size, on all cores |
| `seek` | `seek.needle`, `seek.search`, `main.blz` | Finds a text in a file or a tree of files, by its two rarest bytes and `std.simd` |
| `tally` | `tally.groups`, `tally.line`, `tally.query`, `main.blz` | Groups and measures files of JSON lines, reading only the fields the question needs |
| `kv` | `kv.commands`, `kv.resp`, `kv.store`, `main.blz` | A key-value store that Redis clients talk to, in fixed memory: one light task has the store, and those of the clients ask it |
| `dns` | `dns.answers`, `dns.names`, `dns.zone`, `main.blz` | An authoritative DNS server for a zone file |
| `glint` | `glint.paint`, `glint.scene`, `glint.vec`, `main.blz` | A path tracer that gives the same picture on any number of tasks |
| `life` | `life.field`, `main.blz` | Conway's Life on 4096 × 4096 cells, 64 to a word, drawn as a GIF |
| `chess` | `chess.attacks`, `chess.board`, `chess.search`, `main.blz` | A chess engine on bitboards that speaks UCI |
| `vault` | `vault.keys`, `vault.pieces`, `main.blz` | Seals files for someone's public key with ML-KEM-768 and X25519 together |
| `pulse` | `host contract`, `main.blz` | A live dashboard of the machine in the browser, over WebSocket: `main` makes the samples, and a light task for each viewer asks for the next one |

The last ten are put to use and timed in [docs/showcase.md](../docs/showcase.md).

## Origin

`qoi`, `perlin`, `xxhash`, `fft`, `tinyexpr` and `ini` are ports of C libraries,
checked against the originals and timed by `bench/libs/run.sh`. `lz4` is checked
against liblz4 by `bench/lz4/run.sh`. Four more ports, of things `std` also has,
are in [bench/ports](../bench/ports): `cjson`, `picohttp`, `aes` and `regex`. The
numbers are in [docs/benchmarks.md](../docs/benchmarks.md), and the licenses of
the originals in [THIRD_PARTY.md](../THIRD_PARTY.md).

`ratelimit`, `lrucache`, `tlv` and `planner` come from an experiment: a model was
given only draft 0 of the spec and asked to write five programs. It also reported
20 places where the spec was unclear, which draft 1 resolves. The programs here
are that output, updated by hand as the spec and the compiler moved on.
