# What was slow, and why

A log of what made Blaise programs, or the compiler, slower than they should
be. Each entry says what was measured, what turned out to be the cause, and
whose fault it is:

- **language**: any implementation of the rule as written pays it;
- **compiler**: the checker, the emitted C++ or the runtime did badly
  something the language allows to be done well;
- **program**: the port was written badly;
- **clang**: the C++ compiler, given reasonable code.

Speeds are the port's over the original's (`bench/libs`), on an Apple M4.
A cause is listed as found when removing it changed a number; where a fix was
not timed on its own, the entry says so.

## The verdict so far

Mostly the implementation. Of the thirty-two causes found on the M4, four belong
to the language, fourteen to the compiler, thirteen to the ports and std and one
to clang; of the twenty-three found later on x86, seventeen to the compiler and six to
std. The
language even helps in places: it proves that arguments never overlap and
that a failure cannot happen, which C cannot tell its compiler unasked.

## Language

| What | Measured | Why |
|---|---|---|
| A float becomes an integer only when it is proven to fit | `noise3` 0.85, now 1.08 | The proof needed `clamp(floor(v), ...)`, two comparisons and two selects per axis; the original casts and is undefined past 2^31. **Fixed** by `whole` in `std.math32` and `std.math`, which is held to the integer's range: on ARM one instruction floors, converts and holds. Elsewhere it is a branch, not timed on another machine. |
| A function took one capacity, so its caller copied | a function walking 4096 bytes by calling another on `xs[at..]`: 105,656 ns a call, 37 with a `View` | The parameter was `Bytes[max 4096]` and the argument a slice, so each call built a 4 KB list. No implementation of that rule avoids it. **Fixed** by a feature: `View[T]` parameters. |
| A growable list had no way to ask for room | QOI encoding of noise 0.97, now 0.99 | It was moved each time it doubled, though the program knew its size. **Fixed** by a feature: `xs.reserve(n)`, below. To decode in place a program still pushes one element and repeats it with `append_back`, so each byte is written twice; writing once needs a proof that every element is set. |

## Compiler, fixed

| What | Measured | Why |
|---|---|---|
| `append_back` on a growable list copied an element at a time | 2 to 4 GB/s | Only the bounded list had the fast path. |
| `to_int` kept a 128-bit path for ranges that fit 64 bits | part of `noise3` going from 0.68 to 0.87, with the next row | One template for every range. |
| Small records were passed by reference | as above | Written to memory and read back at every call; up to 16 bytes now go in registers. |
| The branch for a failure proven impossible was still emitted | not measured alone | The checker knew, and did not tell the emitter. |
| References were not marked as never overlapping | QOI decoding of a flat image, 1923 to 4280 Mpx/s | The language guarantees it (spec 6.1). The emitter did not say so. |
| `append` could turn into a call of `memcpy` for a few bytes | LZ4 decoding, 3229 to 2140 MB/s in one version | clang merged the common copy with the rare one; the rare one is now out of line. |
| `for x in xs[a..]` and `xs[a..b] == ys` copied the slice first | not timed; on a growable list it did not compile, as the copy could be 2 GB of stack | The checker typed every slice as a new list. It now looks at whether anything can change the base while the slice is read. |
| A slice's smallest capacity was searched for with the solver | not timed | Up to 31 queries a slice. None are needed where nothing is copied. |
| `/` of a value whose type allows a negative told the solver nothing | a binary search could not be proven | Not speed, but it made programs test what is always true. Division by a constant is now given exactly. |
| A position was kept in 32 bits | LZ4 decoding, 0.80 to 0.90 | An address has 64, so each step of the loop extended it again. A `var` used as a position is now 64 bits wide. The first version of this rule widened loop counters and small integers too and cost: FFT of 4096 went from 1.8 to 1.1, because the narrow type had told clang the range. |
| `append_back` was inlined whole at every use | LZ4 decoding of text, 0.85 to 0.95 | Its rare cases made the loop too long to lay out well. They are now one function, called. |
| `append` still became a call of `memcpy` for runs over 16 bytes | LZ4 decoding of a binary, 4% | clang recognised the loop of 32-byte copies. An empty `asm` in it stops that. |
| The proof cache was a file per answer | 618,728 files, 2.4 GB on disk for 4.7 MB of answers | A disk block each, and nothing was ever removed. It is now 256 files, at most 32 MB. |

## Programs, fixed

| What | Measured | Why |
|---|---|---|
| QOI's pixel hash took a pixel apart byte by byte | decoding noise 0.82, now 0.93 | The port keeps a pixel in one word, so it paid to split it; one multiplication does it. |
| A regex class filled its range a byte at a time | compiling 0.10, now 0.77 | A loop over 256 values for each range. |
| LZ4's decoder joined its fast path to the general one after the literals | 0.75 to 0.80 | The test that said "there is room" was forgotten where the paths met, and asked again. It is now a loop that is fast throughout and hands over to a careful one near either end. |
| QOI's encoder tested each colour's difference on its own | encoding photographs 0.97, now 1.51; noise 0.80, now 0.87 | `r < 16 && g < 64 && b < 16` is three branches, and in noise the first goes either way one time in sixteen. The three added up are one test, nearly always false. |
| QOI asked inside its loops whether four bytes were left | encoding two small images 0.80 and 0.87, now 1.07 and 1.27; the large ones 1.3, now 1.8 to 2.3; decoding up to a tenth faster | As the condition of the loop, the same test costs nothing more: only the last RGB pixel is done apart. |
| The HTTP parser tested eight bytes again at each of the last few of a line | a short request 0.95 to 0.98, now 1.05 | The lowest bit of the first test already says where the line ends. |
| A regex's class was read twice, to find its end and to build it | compiling 0.84, now 0.86 to 0.90 | The original reads it once, and so does the port now. |
| A regex keeps a set of 32 bytes for each item | compiling 0.86 to 0.90 | The original stores a byte and works out the class at every byte it matches. The set is why matching is 3 to 10 times faster. **Kept.** |
| Those sets were returned from function to function | compiling 0.88 to 0.94, now 0.91 to 0.98 | Each return copied 32 bytes. They are filled in place now. What is left is about 1 ns a pattern. |
| `std.crypto.sha256` moved its eight variables along at every round | 0.77 of a textbook C version, now 0.93 to 1.0 | Eight rounds at a time with the names rotated need no moves. For what the processor's own SHA instructions add, see below. |
| QOI encoding kept its output in a `List` | not kept | The list's length is in memory beside its data. An `Array` and a local index are faster there. In LZ4's decoder the same change gained nothing. |

## Clang

SLP vectorisation joins the four lanes of XXH32 into vector operations and
halves the port's speed. `blaise build --release` turns it off. The original
is 9% faster with it on.

## Processor instructions (SIMD, SHA, AES)

Two questions, with different answers.

**Is their absence why a port is slower than its C original?** No. None of
qoi, tiny-regex-c, cJSON, LZ4, tiny-AES, stb_perlin, kissfft, tinyexpr and
inih names an intrinsic or has assembly. picohttpparser does for x86 only,
and xxHash for XXH3, which is not what is compared.

**Is it why Blaise is slower than the fastest code there is?** Yes, by far
the largest cause. SHA-256 of 1 MiB on an M4:

| | MB/s |
|---|---|
| `std.crypto.sha256` in plain Blaise | 430 |
| `std.crypto.sha256` with `std.simd` | 2,750 |
| The same block in C++ | 2,780 |
| Apple's CommonCrypto | 3,420 |

**Fixed** by `std.simd`: sixteen bytes at a time on ARM and x86-64, with a
loop where neither is. All of it is contracts, which take any C++ expression,
intrinsics and `asm` included; the language gained no syntax. An `asm`
instruction in a contract is inlined to that one instruction. On x86 the SHA
steps are the plain ones: no machine here has the instructions to test with.

Which instructions there are is asked when the program starts, where the
compiler was not told: on Linux it builds for any 64-bit ARM.

What it took to be as fast as C++:

| What | Measured | Why |
|---|---|---|
| Small arrays were returned by value | SHA-256 930 MB/s, now 2,750 | C++ gives 16 bytes back in two registers of 64 bits, and the next vector load waits for both to reach memory. Functions now write arrays of 16 bytes or less to the caller's. The implementation. |
| An array was filled a number at a time, then given to `std.simd` | SHA-256 910 MB/s, now 2,750 | The same wait. `load_words` and `add_words` do it in one step. The way the program was written. |
| `bytes.find` compared a byte at a time | 1.0 to 1.8 GB/s, now 3.3 to 4.9; `memmem` 1.0 to 1.9 | It looks at sixteen places for the first and last byte of what is sought. |
| On Linux for ARM, the CRC-32 and SHA-256 instructions were never used | `crc32` 2.4 GB/s, now 10.7; `sha256` 445 MB/s, now 2,180; unpacking gzip 1.2 GB/s, now 1.9 | Only a compiler flag turned them on, and nothing gave it. Named by a flag instead of asked for, SHA-256 would reach 2,390. |
| On x86-64, `crc32` had only its tables | 1.9 GB/s, now 36.7, under Rosetta on an M4 and not on an x86 processor | x86 has no instruction for this CRC. It multiplies without carries, 64 bytes at a time. |
| `bytes.count` held its count at a maximum | 2.2 GB/s, now 18.8 | The checker proves the count fits. The needless `min` kept clang from using vectors. |

Found while writing `std.compress.flate`, each in the implementation, none in the
language:

| What | Measured | Why |
|---|---|---|
| A growing list grew by half | encoding QOI noise 0.84, now 0.97 | Growing to 4 MB copied it about twice over. It now doubles. This log said that growth cost 3%: that was measured in a small program and was wrong for the benchmark, where a list of the right size from the start gives 0.99. |
| `append_back` on a growable list called `memcpy` for each match | unpacking text 270, now 335 MB/s, checksum included | Fixed lists had the copy in chunks that LZ4 needed; growable ones had been left out. |
| `hash.crc32` took a byte at a time | 540 MB/s, now 10,700 | ARM has an instruction for eight; elsewhere eight tables. It held `inflate.gzip` to 270 to 520 MB/s, now 780 to 5,400. |

`std.compress.flate` without a checksum is 1.3 to 1.6 times as fast as the
decompressor in stb_image, on five files of text, and about half as fast as
the zlib that macOS has, which Apple tuned. (Before the changes below.)

Then against libdeflate 1.27, on the same five files. `std.compress.flate` was 2.4 to
2.9 times slower; these brought it to about 2 times slower:

| What | Gain | Why |
|---|---|---|
| `x << n` and `x >> n` were done in 128 bits | with the entry below, 10 to 45% | Each took two instructions more, for a count of 64 or over, though the checker knew that n is at most 63. The compiler. |
| Each symbol took two shifts and two tables | with the shifts above | An entry now holds the value and all the bits it takes, as in libdeflate. How the module was written. |
| A copy's length chose how often a loop ran | about 10% | No one can predict it. 32 bytes are always copied first. How the module was written. |
| Room was asked for at every byte | little | The guess I began with. |

That left it at 0.57 of libdeflate's speed, and this log called what remained
"in the loop, and no one thing in it". That was half right. libdeflate's
machine code shows what it does: it is compiled C, with a few vector
instructions for copies and none by hand, and one lookup of its table gives
two literals. That made it 0.71 to 0.73, the mean over seven files with the output's
memory used again (0.66 to 0.77 a file, leaving out one stored uncompressed):

| What | Mean after | Why |
|---|---|---|
| Before | 0.57 | |
| Two literals from one lookup, and the next lookup made before the copy | 0.50 | Slower: the table of pairs was made by looking at all 2,048 entries, with a branch no one can predict. How the module was written. |
| The table doubled for each length of code, each pair set once | 0.63 | As above. |
| A code turned round by one instruction and not a bit at a time; no `if` in the doubling, so that clang uses vectors; one more branch gone; copies of 16 bytes by `std.simd` | 0.73 | How the module was written. For the copies, `std.simd` had no `store`, as no contract could write to a growable list: the **language**. One may now, through an `inout` one, and not change its length. |

Then the processor's counters (`bench/inflate`, with `COUNT=1`), which ended
the guessing: wrong guesses of branches, long suspected, were a small part.
Blaise ran a third more instructions than libdeflate on every file. The mean
over six files is now about 0.85, 0.82 to 0.88 a file, from 0.70 with the same
program:

| What | Mean after | Why |
|---|---|---|
| Before | 0.68 to 0.70 | 1.33 to 1.38 times the instructions |
| Counts of bits masked by the shift itself, a whole entry taken from the count, four tests of an entry made one | 0.79 | 1.15 to 1.25 times the instructions. How the module was written. |
| The next entry looked up **before** more input is read, and not after | 0.84 | More instructions, fewer cycles: every lookup waited for the read. How the module was written. |
| Tables of seven bits for the lengths of codes, codes turned in one pass, zeros by `memset` | 0.85 | Files of many small blocks. How the module was written, and the last the runtime. |

Tried and left out, as they gained nothing:

- a literal and the copy after it in one entry, as libdeflate has: faster on
  text, slower on files of many tables or of machine code, 0.856 against 0.853;
- telling clang the range of every proven number: 1 to 3% fewer instructions, no fewer
  cycles; copies in C++ by hand: 5% fewer, the same;
- a third literal before reading more; no test for enough bits; hints of
  which branch is rare; tables sorted without a branch, which was slower.

That left some 15%, and one symbol after the other: each lookup waits for the
one before it, while most of the processor has nothing to do. Three changes of
2026-12-28 go around that:

| What | Why it was slow | Whose fault |
|---|---|---|
| A block is read in four places at once, by one thread (`std.internal.lanes`). A Huffman stream read from anywhere falls into step with the right reading after some symbols; what was read before that, 3 to 8%, is thrown away. | The processor waited for each lookup. | The design, libdeflate's too. |
| Nothing branches on what it reads: symbols become tokens, and literal or copy is one lookup of bytes. It takes `std.math.bits.pick`: clang turns an `if` for two numbers back into a branch, which made the writing 1.6 times slower. | Wrong guesses: in a trial in C++, 11 cycles a token, and 3 without. | **The language**, which had no way to say that no one can guess. |
| One write for each token. A copy of what two writes made waits until both are in the cache. | Two writes of 16 bytes, or 2 bytes and then 16. | How the module was written. |

A block after one that shrank to an eighth is still read in one place: those are
long copies, and the time is in copying. On eight files packed at level 6, all
of them one after the other, in GB/s (Apple M4, one thread, Apple clang 21,
`bench/inflate/run.sh`; a run differs by 2% or so):

| | libdeflate 1.27 | before | now |
|---|---|---|---|
| all of them, in ms | 7.9 | 9.5 | 7.1 |
| words | 1.25 | 0.80 of it | 1.31 |
| machine code | 1.04 | 0.91 | 1.21 |
| canada.json | 1.88 | 0.82 | 1.17 |
| prose, 172 KB | 1.56 | 0.77 | 1.00 |
| twitter.json | 4.85 | 0.84 | 0.93 |
| time zones, 107 KB | 2.23 | 0.74 | 0.88 |
| C source | 2.29 | 0.84 | 0.86 |
| citm_catalog.json | 18.1 | 0.79 | 0.76 |

The table is one run. Over 15 runs the whole set is 1.10 times as fast (median;
1.06 to 1.13) and the mean of the ratios is 0.96 (0.93 to 0.99). **It is faster
on three files of eight, slower on five**: canada.json 1.12, machine code 1.19,
words 1.31, prose 0.96, time zones 0.86, C source 0.83, twitter.json 0.81,
citm_catalog.json 0.77. Being 1.10 on each file was not reached. Where a file
is short copies and small blocks, a fifth of the reading is past the end of a
block and lost. When one file is unpacked over and over, the processor learns
its branches by heart, libdeflate gains up to 40% on the small ones, and the
mean is 0.91 (0.84 before).

That libdeflate is Homebrew's, which is compiled with `-Os` where its authors have
`-O2`. On a Ryzen 9950X, with libdeflate 1.23 built both ways by clang 19 and by GCC
14, `-O2` unpacks no more than 2% faster, so the table stands; not measured on an M4.

**On x86-64 it is slower than libdeflate on every file.** The same eight files on that
Ryzen, against libdeflate with `-O2`, one after the other (the middle one of three
runs, 30 December 2026):

| | clang 19 | GCC 14 |
|---|---|---|
| all of them, for libdeflate's time | 0.75 | 0.50 |
| mean of the files | 0.72 | 0.50 |
| canada.json, the best | 0.90 | |
| C source, the worst | 0.60 | |

Until that day it was 0.40 and 0.30: see `pshufb` under "On x86, Linux and Windows".
What is left has not been looked into. libdeflate asks at run time for BMI2, which
a program built for any x86-64 goes without; allowing it did not help ours.

Tried and left out: literals and the copy after them in one entry of 64 bits
(the tables cost more than they save); tables of 10 and of 12 bits; guessing
the end of a block from the size of the last (knowing it would give 7%); five
places at once, and two or three.

What the language costs here was measured by taking it out of the C++ by hand.
Room not filled with zeros: 3 to 5% on citm_catalog.json, about 1% elsewhere.
The tables kept from one call to the next, as libdeflate's caller does: nothing
past the noise. So what is left is in the loops, which all of this together
would not bring to 1.10 on the five.

One thing in the loop did help. Where an entry of a table keeps what decides
what instructions a step takes: that the token is whole is now its sign, whether
to go on with the one before is read from the entry before, and the place in the
tokens is as wide as a register. 1% on nearly every file, and 1.12 over the set
where the same runs gave 1.10 before (medians of 7).

Nor would a better choice between one place and four. With each forced on whole
files (medians of 5 runs, MB/s), the better of the two is what is chosen now, to
within 3%: C source 1,873 and 1,869, twitter.json 3,853 and 3,521 (3,761 now),
citm_catalog.json 14,284 and 11,051 (14,489 now).

It gives what zlib does on 490,000 streams, half of them damaged beyond reading
(`bench/inflate/run.sh fuzz`). libdeflate reads one in a thousand that both
refuse.

A list can now be asked for room: `xs.reserve(n)`, which fills nothing. It was
the language's, for a program that knows its size:

| Program | Before | With `reserve` |
|---|---|---|
| QOI encoding of noise, against C | 0.97 | 0.99 |
| `base64.encode`, 300 bytes | 1,020 MB/s | 1,820 MB/s |
| `base64.encode`, 3 MB | 3,610 MB/s | 3,800 MB/s |
| `base64.decode`, 300 bytes | 380 MB/s | 470 MB/s |

One small image encodes at 1.43 times C's speed and no longer 1.51: as in C,
the room is for the worst case, and most of it goes unused.

`std.compress.flate` packed at 0.56 of libdeflate's speed for the same size
(`bench/inflate/run.sh pack`, the same eight files), and was then level with it,
until it was written anew to beat Go's (see "On x86, Linux and Windows"):
1.02 over the set and 0.89 as the mean of the files (0.66 to 1.7):

| What | Over the set | Why |
|---|---|---|
| Before | 0.56 | A chain of places for each hash, up to 32 followed one at a time. |
| The last 16 places of a hash in a row, and 8 more bits of the hash of each beside them, compared at once (`std.internal.repeats`) | 0.89 | How the module was written; as zstd does it. |
| Tokens written eight bytes at a time, with room made before | 0.97 | How the module was written. |
| Four places and not 16 for the look one byte on; a match has to take fewer bits than its literals | 1.02 | A choice: 1 to 2% larger on four files, smaller on two. |

Tried and left out: twice as many rows, places of 16 bits, matches of three
bytes, each slower for what it saves. What is left is guessing: a look takes some
75 cycles, most of them for branches guessed wrong.

- Without those branches (eight bytes compared at once, the longer match kept by
  `bits.pick`) it is 11% slower: each place then waits for the one before.
- Eight places of a row and not sixteen: 0.94 over the set, as it packs worse.
- Blocks cut where the content changes, as libdeflate does: not written. The
  best cuts there are, computed from the tokens, save 0.37% (2.2% at most, on
  citm_catalog.json), which is worth some 3 to 4% of speed at the same size.

It is compared at the same size because it stands between libdeflate's levels
2 and 7, by the file. zlib gives back what it packs, for 164,000 streams.

These too are against Homebrew's libdeflate. Built with `-O2` it packs 3% faster with
clang and 10% with GCC, on the Ryzen, where ours as it is now has 0.70 of its speed
over the set.

`std.encoding.json` was tried with it and is not faster: most strings are too short, and
one file went from 1.67 to 1.37 GB/s.

## Open: slow, cause not found

- **LZ4 decoding, 0.95 to 0.99** on an M4; 0.87 to 0.92 on a Ryzen with clang, and
  0.83 to 0.89 with GCC. It was 0.79 to 0.85; see the four entries
  above. A C++ body written by hand in the same function reaches 1.0, so the
  rest is `append_back`, which handles any distance and any room.

- **Proofs without the cache.** They are done one function after another. All of
  `std` and its test program take some 50 s, nearly all of it in the solver;
  functions do not depend on one another there, so they could be proven at the
  same time. Not tried.
- **`std.compress.lzw` packing, 0.78 of Go's.** See the table below.

## The formats of the library, against Go's

Milliseconds, the best of two runs, on one picture of 4000 by 3000 pixels, 2 MB
of text and 7.7 MB of XML. The programs do the same work, but Go's PNG of the
picture is 3.5% larger.

| | Blaise | Go |
|---|---|---|
| JPEG, read | 90 | 104 |
| JPEG, written | 146 | 151 |
| PNG, read | 114 | 234 |
| PNG, written | 637 | 800 |
| bzip2, read | 35 | 43 |
| LZW, written | 23 | 18 |
| LZW, read | 13 | 12 |
| XML, read | 22 | 79 |

Two functions were slow to prove, not to run: a loop that spread bits into
lanes and one that found runs did so inside a longer function. On their own,
bzip2's module went from 12.9 to 2.9 s and flate's from 22 to 15.5 s.

## Ruled out

- Private functions being visible outside their file: they are `static`
  already, and forcing it changed nothing.
- Ordering of the runs in a benchmark: interleaved runs give the same ratios.
- A record assigned a literal is built first and copied (`re = Regex {...}`,
  1.3 KB). Writing it field by field instead changed nothing: clang does it
  already.
- A regex's one-byte set, made of a cleared one and one word written over,
  then copied in halves. Writing each word once changed nothing.
- A clamp of floats as ARM's `fminnm` and `fmaxnm`: `noise3` 0.85 to 0.88,
  which is noise, and they turn a NaN into a bound where Blaise keeps it.

## The HTTP server

The first `examples/hello`, with its clients in a table, was 13% behind nginx at 1000 connections, and `poll`, which
goes over every socket at each call, was blamed and replaced by kqueue and
epoll. Timed again, the servers in turn and in both orders, four runs of 2 s,
one thread each:

| req/s | 50 connections | 1000 |
|---|---|---|
| Blaise | 251k | 243k |
| The same system calls in 40 lines of C | 242k | 251k |
| nginx | 261k | 258k |
| hyper | 287k | 274k |

- `poll` was part of it, and the runtime's fault: 13% behind nginx at 1000
  is now 6%. The two were measured on different days.
- The language is not at fault. 97% of the time is in `recv` and `send`, one
  of each a request, as few as it takes, and C making the same calls is
  within 4% either way.
- hyper is faster because it does more work between its calls. It makes the
  same `recv` and `send`, and macOS spends some 30% less time in them. The C
  server, made to waste time at each request, catches up most of the way (50
  connections, four runs of 2 s, in turn and in both orders):

  | | req/s | CPU of the client, a request |
  |---|---|---|
  | C, no delay | 247k | 15.4 us |
  | C, 0.3 us wasted | 249k to 260k | 13.3 to 13.9 us |
  | C, 0.8 us wasted | 304k to 309k | 4.6 to 4.9 us |
  | Blaise | 250k | 14.6 us |
  | hyper | 319k | 5.7 us |

  Against a server that answers at once, wrk's four threads never rest: they
  take 3.7 cores, against 1.4 to 1.8. That client and server then get in each
  other's way inside the kernel is the likely reason, and was not looked at
  directly. The guess written here before, that a slower server keeps the
  client awake, was the wrong way round.
- So it comes from having client and server on one machine, and is nothing to
  fix in Blaise. It was not measured over a network.
- No difference past the noise in the C server: watching for writes too,
  answering in the order of the sockets, a longer answer, `write` or `writev`
  for `send`, `read` for `recv`, and leaving `TCP_NODELAY` off.

`bench/http/run.sh` runs each server once, ours first, and the machine drifts:
it gave a gap of 16 to 20% to nginx minutes before. Only runs taken in turn
can be compared.

On Linux, on the Ryzen below, it is ahead of nginx with one worker, which writes
no log. The two in turn, two runs of 4 s:

| req/s | 50 connections | 200 | 1000 |
|---|---|---|---|
| Blaise | 490k, 598k | 582k, 552k | 604k, 614k |
| nginx | 411k, 417k | 408k, 375k | 424k, 418k |

hyper was not run there.

## On x86, Linux and Windows

Measured on a Ryzen 9 9950X: Linux in a container (Debian 13, clang 19, GCC 14), and
Windows in a virtual machine (MinGW-w64, GCC 16 and clang 21).

| What | Measured | Why |
|---|---|---|
| Comparing two U64 went through 128 bits | `brc` 576 ms, now 425 with the next two | **Compiler**: what fits an unsigned register is compared, and combined bit by bit, in one. |
| `min`, `max`, `clamp` and `abs` took 128 bits | part of the above | **Compiler**: they take the narrowest width that holds all their arguments. |
| `bits.trailing_zeros` branched on 0 | part of the above | **Compiler**: `bsf` leaves its result alone for 0, so the 64 is put there first. |
| An integer became a float by a call of the compiler's library | `perlin` 0.85 of the original, now 0.9 to 1.0 | **Compiler**: the call is what a conversion from 128 bits takes. |
| `floor` is a call without SSE4.1 | `perlin`, the same | **Compiler**: it is made of the conversion that every x86-64 has. Compared with the library's on 400 million values. |
| Small functions were not inlined | mean of `bench/libs` 10% on the Ryzen, 6% on an M4; up to 3 times | **Compiler**: each thing that can fail is a function, so there are more than C++ written by hand has. A release build raises clang's limit to 1,000. At 2,000 the Ryzen gains one percent more and the M4 loses up to half in places. |
| `simd.repeat` was a loop over 16 bytes | `std.compress.flate` 0.40 of libdeflate's speed, now 0.75; with GCC 0.30, now 0.50; unpacking gzip 1.8 times as fast | **Compiler**: a program for any x86-64 cannot count on `pshufb`. It is asked for when the program starts. |
| GCC's code | clang's is 16% faster, the mean of `bench/libs`; `glint` 2.2 times | **Compiler**: a release takes clang where it is installed, and `-O3` with GCC, worth 6%. |
| SHA-1, SHA-256, AES-CBC and SHA-512 (ARM) without the processor's instructions | SHA-256 530 MB/s, now 2,740; SHA-1 660, now 2,900; AES-CBC 200, now 1,470 | **Compiler**: `std.simd` had them for ARM, or not at all. They are asked for at run time. |
| AES-GCM took 16 bytes to a register | 4.8 GB/s, now 9.7 | **Compiler**: it takes 32 where the processor can. |
| `utf8.valid`, `bytes.compare` and the decoders of hex and base64 went byte by byte | UTF-8 770 MB/s, now 17,500; compare 5.5 GB/s, now 72; hex 580 MB/s, now 1,540; base64 370, now 1,710 | **Program**: the library was written so. |
| SHA-3, SHA-512 and MD5 moved their words along in each round | SHA-3 154 MB/s, now 716; MD5 768, now 908 | **Program**: the rounds are written out, each with the names one place on. |
| `var x = f()` of a large record made it twice | a task of `brc` touched 7.5 MB, now 2.7 | **Compiler**: the result was a temporary, then copied. The temporary now is the variable, and `filled` and `[]` in a record are made where they belong. |
| On Windows a message between tasks took 50 us | 100,000 rows of `brc` with 20 tasks 950 ms, now 210 | **Compiler**: MinGW's `std::mutex` is slow, and who lost a race for a lock went to sleep. The runtime uses Windows' own locks, tries a while first, and wakes only who sleeps. |

`bench/std/run.sh` compares the library with Go's, whose hot loops are in assembly.
On the Ryzen 8 of its 23 jobs were behind; now all are level or faster, from 0.93 to
10.7 times Go's speed. What made those eight slow (MB/s on 1 MiB, with clang):

| Job | Before | Now | Go 1.27 | Why |
|---|---|---|---|---|
| CRC-32 | 0.48 of Go's | 43,900 | 45,700 | **Compiler**: `std.simd` multiplied without carries in registers of 16 bytes. It takes 32 where the processor can, and 256 bytes at a time. |
| SHA-512 | 0.60 | 1,380 | 1,370 | **Compiler**: x86 had no path of its own. The words of two blocks are made in wide registers during the rounds of the first, so the second is only rounds. |
| MD5 | 0.73 | 1,223 | 1,234 | **Compiler**: each round waits for the last, so what matters is how much of it hangs on that. clang rewrites the best order into a shorter one that waits longer; the runtime keeps it from doing so. Only on x86: an M4 is 15% faster with the shorter one. |
| Unpacking base64 | 0.74 | 6,480 | 2,250 | **Program**: digits were looked up one at a time in a table. 16 at once are compared with the ranges they may lie in (`simd.base64_digits`). |
| Unpacking hex | 0.75 | 8,370 | 2,170 | **Program**: the same (`simd.hex_digits`). |
| Sorting | 0.83 | 471 | 172 | **Program**: it was a heapsort, which jumps through all of memory. It is a quicksort now that divides without a branch to guess, and heapsort only for a part that divides badly. |
| Packing gzip | 0.77 | 332 | 243 | **Program**: below. |
| JSON, built with g++ | 0.57 | 1,607 | 1,573 | **Compiler**: below. With clang it is 0.93; Go's only checks, Blaise's gives each token. |

**A record that is returned, with g++.** It made a small record in memory, field by
field, and loaded it into two registers at once to return it, for which the
processor waits until every field is written. That was 28% of the time of
`json.next`. `T or E` with a record in it is now returned through memory with g++;
clang makes it in the registers.

**The same with three bytes: LZ4 with g++.** What `append` gives back is three bytes, and
g++ wrote them one at a time and loaded two at once, for each run of literals. LZ4
decoded at 0.32 to 0.45 of liblz4's speed. `append` is now always inlined, as clang had
it, and the record is never made: 0.83 to 0.89. On `bench/std` nothing changed.

**The same in AES.** `simd::set` put a register of 16 bytes in memory by `memcpy`. g++ wrote it
to the stack, loaded one half back and stored two halves, and each block of CBC waits for the
one before: 1,258 MB/s in place of 1,450. It is one assignment now, and 1,450 again.

**Where else.** Every load and store of a run was printed (valgrind's `lackey`) and each
load counted that overlaps one of the last stores without lying in it. Over `bench/std`
and the ports of `bench/libs`, cJSON, picohttpparser and LZ4, built with g++:

| Where | Per call or block | What it is |
|---|---|---|
| cJSON: `quote`, `unquote`, `name` | 1 | `Unit or E`, the three bytes again |
| cJSON printing: `info` and its caller | up to 9 | a record filled field by field, then copied 16 bytes at a time |
| AES-GCM: the counter | 1 | two halves of 64 bits, loaded as 128 |
| SHA-1, SHA-256 without the processor's instructions | many | g++ makes the message words four at a time |
| regex: `attempt`, each place a match is tried | 1 | its answer, a length or none |
| tinyexpr, ini, picohttpparser, LZ4, FFT, Perlin, QOI, xxHash, the rest of `bench/std` | none that count | |

A `Unit` now has no byte of its own, so that the result is two bytes and is made in a
register: cJSON prints in 12% less time with g++ on the Ryzen, `bench/std` as before.
With the counter made in a register AES-GCM is no faster.

**Still to do: the record of `info`.** It is why cJSON prints at 0.71 of the original
with g++ and at 1.12 with clang, for almost the same number of instructions. g++ makes
the record, copies it into the result and copies that out again, and waits some ten
times for each value. Nothing in the runtime helps, nor does an option of g++: it does
not take apart a record with a `std::optional` in it. Changed by hand in the generated
C++, seconds for 1,000 prints on the Ryzen, the middle of five:

| | citm_catalog | twitter |
|---|---|---|
| As it is, g++ | 1.50 | 0.79 |
| The caller reads the result where it is, and does not copy it | 1.29 | 0.72 |
| And the record is made in the result | 1.31 | 0.72 |
| And the function has one result, given back by each `return` | 0.91 | 0.61 |
| clang, nothing changed | 0.66 | 0.53 |

It takes the third: with a second result for the failure, g++ copies the first after
all. picohttpparser with g++ (0.80) has no such wait: its code is some 20% more
instructions than clang's.

Filling such results up to four bytes was tried first and gained LZ4 nothing more.

**Packing.** `std.internal.repeats` kept the last sixteen places of each hash and went
through them, and at each the processor had to guess. It looks at three places at
most now, from a table by four bytes and one by seven, as Go 1.27 does. That was
said to be level with libdeflate at the same size above, and is not any more: 0.74
over a set of six files on an M4, where the old one reached 1.25, all of it from a
list of words that it packed 5% smaller. It is a choice:

| MB/s, one thread | Old, M4 | New, M4 | Go, M4 | Old, Ryzen | New, Ryzen | Go, Ryzen |
|---|---|---|---|---|---|---|
| this repository's SPEC.md | 70 | 81 | 72 | 111 | 125 | 119 |
| C++ source | 86 | 97 | 91 | 142 | 160 | 150 |
| machine code | 78 | **60** | 57 | 114 | 109 | 105 |
| a list of words | 63 | 80 | 68 | | | |
| time zones | 95 | 147 | 139 | | | |
| JSON | 252 | 380 | 256 | | | |

The sizes are Go's within 1%. Its tables are as large as the input needs: 100 bytes
take 10 us and not 20.

Tried and left out: no look past the end of a match for a longer one (10% faster, 2
to 12% larger); leaving out matches that take more bits than their bytes would (1%
smaller on words, 3 to 5% slower); JSON strings eight bytes at a time (a quarter
slower on this text, whose strings are short and always the same).

**Frames without a window took all memory.** `examples/skim`, drawing 240 frames on
Direct3D 12's software renderer, stopped with an access violation: it records frames
faster than they are drawn, each takes some 50 MB until then, and SDL does not look
whether it got what it asked for. `gpu.submit` now waits once two are on their way
where no window makes it wait; the same run takes 174 MB. On a Mac and on Linux the
frames were drawn in time, so only the slowest device showed it.

`--cpu x86-64-v3` or `--cpu native` allows newer instructions everywhere, for a
program that needs to run on such processors only: `life` is 1.9 and 3 times as
fast, `chess` 10%, the others about the same.

Tried without effect on `brc`: no conditional moves, `-O3` with clang, SLP
vectorising, tuning for Zen 5. On Windows, promising a task's whole stack at once
instead of page by page: 5%, not kept.

## Ten programs

What was found while writing the programs of [showcase.md](showcase.md):

| What | Measured | Why |
|---|---|---|
| Every send and receive on a channel woke every task that waited on any | `seek` over 133,000 files: 8.7 s of system time, now 3.6; 4.2 s to wait, now 3.4 | One condition variable for all channels. **Compiler**: each waiting task now has its own, and only one that can go on is woken. |
| AES looked bytes up in a table, and GCM multiplied four bits at a time | AES-256-GCM 95 MB/s, now 3.3 GB/s | **Compiler**: `std.simd` had no way to the processor's instructions for either. It has `aes_ctr` and `ghash` now, on ARM and x86-64. OpenSSL does 9.8 GB/s: it does both in one pass and more blocks at a time. |
| `vault` sent pieces of 64 KB from task to task | 3.6 s of processor time for 675 MB, now 0.17 | **Program**: a list with a `max` is moved by copying it, a dozen times for each piece. Each task now reads and writes its own stretch of the files. |
| `brc` found the end of each name and number with branches | 0.32 s for 100 million rows, now 0.17 | **Program**: they go either way, so the processor guesses wrong. It now computes both without, on three lines at once. |
| `life` summed each row three times | 35 billion cells a second, now 51 | **Program**: the sums of a row serve the row above it and the one below. |
| `seek` opens files on one thread | 3.4 s for 133,000 files on the M4, now 2.5; ripgrep takes 2.8. On the Ryzen, 52,000 files in 38 ms, ripgrep 36 | **Language**: a task was given no `Fs`, so only `main` could open. A task may now have an `FsRead`, and each of 16 walks through folders and gives some away. |
| `seek` asked for the size of each name in a folder | 67,000 calls for 57,000 files | **Library**: `os.next_entry` gives the kind that the folder itself records. |
| `seek` searched the parts of large files that are no text | 0.24 s of processor time on the Ryzen, now 0.12, and 63 lines too many | **Program**: only the first part has the zero byte that tells. It looks before it splits. |

## Loops of a light task

What a light task needs after a wait lives in its frame, a `struct` elsewhere in
memory. A loop pushing bytes to a list there took 0.30 ns a byte, against 0.019 in
an ordinary function: as far as C++ knows, each byte written may be the list's
length. **Compiler**: a loop with no wait in it that touches the frame becomes a
function of its own, given the list. A loop that fills a list of 4,096 bytes
50,000 times now takes 323 to 366 ms in a light task and 305 to 308 in a heavy
one, on the M4: the light one is still 5 to 20% behind.

## A call on a thread

What `heavy f(x) within: ms` costs beside `f(x)`, for an `f` that only adds (Apple M4,
the machine in use):

| | One call |
|---|---|
| `f(x)` | too short to measure this way |
| `heavy f(x) within:` from `main`, one after another | 1.7 to 1.9 us |
| from a light task, one after another | 5.0 us |
| from `main`, with a sleep of 1 ms before each | 7 to 23 us |
| `go heavy` and `join`, with a new thread each time | 5.6 to 6.8 us |

One after another, the thread and `main` still look for work when it comes. After a
sleep the system has to wake the thread. A light task pays for that and for its worker,
which goes to sleep meanwhile. So it is for what takes far longer than 20 us: a file, a
name to look up, a password to hash.

## Light tasks that waited behind a busy worker

With one worker and 1,000 connections, the hello server answered half of its requests
in 0.9 ms and one in a hundred in 180 (Linux, epoll). **Runtime**: a worker took from
the shared queue one task in 61, and its own was never empty, since its sockets
filled it again. Tasks in the shared queue had a 61st of the turns, and those
started from outside begin there. A worker now takes its part of that queue at
once ([light-tasks.md](light-tasks.md#the-scheduler)): half are answered in 3.3 ms
and all but one in a hundred in 3.5, with as many requests per second.

Two simpler ways were tried. To take a batch and still send away the older half
of a full queue made some tasks wait for 8 turns of the others. To send each new task to
the shared queue by itself was fair, but its lock made 4 workers with 1,000
tasks of 1 us 2.3 times slower. On the M4, old and new in turn, with 1,000 to 5,000
tasks: with 1 to 2 us of work for each turn they differ by less than the runs do.
A thousand tasks that do nothing but give way are slower: a turn took 35 ns with 1
worker and takes 48, and with 4 workers together 14 and now 51. With 10, whose
queues hold them all, nothing changed. Part of it is that the old way ran the same
few again and again.

## A WebSocket echo server

`examples/wsecho` was 20% behind uWebSockets with messages of 16,000 bytes (232k
a second against 288k), and is 12% behind now. An eighth of its time went to
copying: it built its answers in one buffer and copied them to the client's,
to send them from there. It now sends them at once and keeps only what the system
does not take. What is left copies a message twice, into the reader and out of
it, where uWebSockets undoes the mask in place and sends from there. With 20 and
1,000 bytes it is 1 to 5% behind, about as much as two runs differ. That was on a Mac, with a
`wsecho` of one loop; [benchmarks.md](benchmarks.md) has the one of light tasks, on Linux.

With a light task for each client it is 5 to 10% behind on Linux, where the `wsecho` of one
loop was 1 to 7% behind. All three make one `recv` and one `send` for a message. Around them,
in instructions of the program for a message (callgrind, clang 19, one core, 50 clients):

| | uWebSockets | one loop | light tasks |
|---|---|---|---|
| 20 bytes | 927 | 1,109 | 2,068 |
| 16,000 bytes | 21,463 | 25,446 | 26,703 |

Of the 2,068, about 700 put the task aside and wake it, about 1,000 are the module's reading
and writing, which are functions that may wait and so go through a frame, and 200 are
memory: a buffer is allocated and freed for each message, and uWebSockets allocates none. With
16,000 bytes the mask costs 8,300 where uWebSockets takes 4,700. To do: keep that buffer, and
have a function that finds what it needs in the buffer return without a frame.

Reading faster also showed a fault: a client that was refused in the middle of
sending was cut off, in one run out of three, before it was told why. The runtime
kept a closed connection for a while only when unread bytes were there at that very
moment. It does now also when some came in this wait or the last.

## Checking a program

Found while writing `skim`, a game full of floats. All times are of a first check,
with nothing in the cache, on the M4:

| What | Measured | Why |
|---|---|---|
| Each guess about a loop was a proof of its own | `skim` 115 s, now 11; the library 133 s, now 24 | **Compiler**: it asks for all guesses at once. The solver's counterexample shows which are wrong, so a few questions settle hundreds. |
| Floats slowed proofs about integers tenfold | part of the above: 5 ms for a proof, now 0.5 | **Compiler**: for a guess about integers, a comparison of floats is a yes or no of which nothing is known. |
| Loops within loops are guessed about again each time round | four deep, most of the 11 s that are left | **Compiler**: the inner loop's guesses start from nothing in each round of the outer. Not fixed. |

## A profile of the program (PGO), measured and left out

clang can record which branches a program takes and compile it again with that.
Speed with such a profile over speed without, 2026-12-29, Apple M4, Apple clang
21, the flags of `blaise build --release` otherwise. The C originals had the same.

| What | Blaise | C original |
|---|---|---|
| The 23 jobs of `bench/std`, mean | 1.00 (0.90 to 1.11) | |
| `tally`, `chess`, `glint`, `brc`, each trained on a smaller input | 0.95, 1.03, 1.00, 0.99 | |
| tinyexpr, mean | 2.61 | 1.01 |
| regex, mean | 1.06 | 1.42 |
| ini, mean | 0.98 | 1.11 |
| qoi, mean | 0.84, decoding down to 0.31 | 0.91 |
| fft, mean | 0.64 | 1.18 |

The libraries were trained on what they were then timed on, which flatters the
profile. The losses are not noise: the FFT of 1024 points runs 78 instructions a
point with a profile and 48 without. Neither clang's own inlining limit in place of
ours nor leaving the blocks where they are gets them back; why is not known. So a
release build takes no profile. For one program it may be worth trying, by
setting `CXX` to a script that adds `-fprofile-instr-generate` and then
`-fprofile-instr-use=FILE`. Of several programs' profiles, make one each: merged,
the busiest makes the others look idle.
