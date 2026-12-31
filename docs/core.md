# The smallest language that cannot fail silently

Working list for the refactor. Consult it before adding or removing anything.

## The test every feature must pass

1. **No silent failure.** A problem is passed to the caller (`fail`, `?`),
   proven impossible by the solver, or leaves a trace (an effect the program
   can observe). Nothing else compiles. The cells of a game that stopped splitting
   were a `to_int(...) else return`: a failure turned into a quiet exit.
2. **One way to say each thing.** If two forms mean the same, keep one. An
   LLM picks between alternatives at random; fewer choices, fewer wrong ones.
3. **The meaning lives in the declaration.** Wrapping, counting and ranges
   are properties of a type, chosen once, not of each call site where a
   proof got hard.
4. **No escape list.** No allowlist, no approval file, no annotation that
   asserts a fact. Where an escape seems needed, give the language a way to
   state the fact so the honest version is provable.
5. **Cover what C++ programs do**: integers of every width, floats, bit
   twiddling, hashes and checksums, wire formats, counters, time, text,
   buffers, tables, sockets, threads, foreign calls.

## Theory it rests on

- **Two kinds of error** (Joe Duffy, Midori error model): bugs abandon,
  recoverable errors are typed and checked. Blaise has no abandonment, so a
  bug has to be ruled out by proof; recoverable errors are `T or E`.
- **Parse, don't validate** (Alexis King): strengthen the argument type
  instead of weakening the result. A check once at the edge becomes a range
  or a record invariant that the inside can rely on.
- **Make illegal states unrepresentable**: a counter that only goes up is a
  `Count`, a hash is a `Wrap[U32]`; neither can be used the wrong way.
- **Ada modular types / Rust `Wrapping<T>`**: modular arithmetic is a type,
  not a function. Rust's own pre-RFC notes that per-call functions hide the
  mode at the site; a type keeps it consistent.
- **Austral**: the whole language must fit in one head; no two readings of
  the same program.

## Decisions

| Was | Now | Why |
|---|---|---|
| `checked_add/sub/mul/div` | `narrow(a + b)` | narrow of an exact expression is the checked form; one function |
| `saturating_add/sub/mul` | gone; `Count` for counters, a guard + `fail` elsewhere | clamping is a silent wrong value |
| `wrapping_*`, `modular_*` | `Wrap[U8/U16/U32/U64]` | modular is the meaning of the value, declared once |
| `f32_bits` … `i64_from_bits` (12) | `bits(x)`, `from_bits(b)` | the types already say the width |
| `read_be_u16` … `write_le_u64` (12) | `read_be`, `read_le`, `write_be`, `write_le` | width from the expected or given type |
| `Stack[T, max N]` | `List[T, max N]` (`push`/`pop`) | same thing |
| `Secret` | gone | unused; a secret is `Text` that is not printed |
| `sqrt`, `sin`, `cos`, `exp`, `pow`, `atan2` | `std.math`, `std.math32` | the compiler knew nothing of them but their names; a module says the same in Blaise |
| `trailing_zeros`, `leading_zeros` | `std.math.bits` | what the prover knew of them fits in a contract's `ensures` |
| `distinct` | a record of one field | one port |
| `ceil` | `math.ceil`, which is `-floor(-x)` | one example |
| `defer`, `errdefer` | an owned handle, or a function that undoes what the one it calls did | no example, module or port used one |
| `else ignore`, a keyword kept to be refused | an unknown name | |
| `as`, a keyword that nothing read | a name like any other | |
| `pipeline`, with its sources, queues and policies; `IoError` | `go heavy`, channels, `std.os`, `std.net.udp` | tasks do the same with nothing of their own; its sources were the only way to read a file, and nothing could write one |
| one function per capacity, or a copy into the largest | `View[T]` parameters | nothing generic was possible without it, so no library either |
| site kinds `saturate`, `wrap` | gone | no form left that clamps or wraps by accident |

### Added since

| What | Why |
|---|---|
| `xs.append_filled(value, count: n)` | A list to be written by index was filled by a loop of `push`, each with its test of the room; three programs of twenty had one. No keyword. |
| `xs.reserve(n)` on a growable list | A program that knows a list's size had it moved each time it doubled, and `append_back` was the only way to room, filled. No keyword; base64 of 300 bytes is 1.8 times faster with it. |
| `inout` views in C++ contracts, and headers in `imports/` | AES in place by the processor's instructions, and what a system only says through structs of its own (`examples/pulse`). No syntax: two refusals less. |
| `inout` growable lists in C++ contracts | `std.simd` could read a growable list and not write one. No syntax: a refusal less. |

### Built-in functions kept, and why each is not in `std`

A module can hold a function when one signature says all of it. These stay
because none does:

| Function | Why |
|---|---|
| `narrow`, `to_int`, `to_f32`, `to_f64` | the result's type comes from where it is used |
| `read_be`, `read_le`, `write_be`, `write_le` | the same, for the width |
| `min`, `max`, `abs`, `clamp` | on every number type, and their ranges are what proofs rest on |
| `floor` | on both floats; the prover follows them into `to_int` |
| `bits`, `from_bits` | between types of one width |
| `filled`, `copy`, `describe`, `chan`, `tasks` | on any type |
| `utf8` | the only way from bytes to a `Text` |
| `embed` | reads a file while the program is compiled |

### Limits kept: six parameters, 500 lines a file

Revisited after porting a desktop client of 82 files, and kept.
The port's answers to six parameters made its code better: a point passed
as one `draw.Point`, and one text routine taking an `Align` in place of
three copies. 500 lines is what a person reviews in one sitting, which is
the point of the module split; tests no longer count, since they live in
the `.test.blz` beside the module. A module that outgrows it continues in parts.

### `Count`

- A `U64` that counts up. `c + n` with `n` a `Count` or an integer in
  `0..=U32` is a `Count` and needs no proof (`bz::count_add`).
- No failure to handle: 2^64 needs 2^32 additions of the largest amount; it
  is a physical limit like the hardware, checked at run time (the program
  stops) and listed in the guarantees (SPEC 1) as such.
- Everything else is ordinary `U64` arithmetic, proven as usual: a
  difference needs a guard; ordering comparisons are fine. Prefer
  `tick > stamp + K` to a subtraction.
- Converts both ways with `U64` by range; not a site.

### `Wrap[T]`, `T` one of `U8 U16 U32 U64`

- `+ - * | ^ <<` between two `Wrap[T]`, or a `Wrap[T]` and an integer
  whose range fits `T`, give a `Wrap[T]` modulo 2^n; exact where the exact
  result fits (the solver knows `3 + 4 == 7`). `& >> / %` give plain ranges.
- `==` and `!=` only; no `<` (order means nothing modulo 2^n). Compare a
  distance: `let d = bits(seq - next)`, then `d < 32768`.
- In: a value whose range fits `T` (nothing is reduced on the way in).
  Out: only `bits(w)`, or `& >> / %`, which give plain ranges. A `Wrap` is
  not accepted where a plain integer is expected.

### Plain integers, tightened

- `x << k` is exact like `*` (amount below 64, range times 2^k, i128 at
  run time); `x | y` and `x ^ y` range over `0..=2^bitlen(max) - 1`.
- Built-in type names (`Count`, `Wrap`, `Text`, `U32`, ...) cannot name a
  user type: a user `Count` once shadowed the built-in without a word.

### Handling a failure (V010, default-deny)

An `else` that does not `fail` must, on every path, either

- give or return a value that depends on the error (a match that decides
  per variant, or a call that uses it), or
- leave a trace: a call that acts (a capability, a table or state, an
  `inout` argument, a method that changes a place outside the function's
  locals) or a write to such a place.

A call to a pure function counts only if the function itself uses its
argument; `fn swallow(e) -> U8 { return 0 }` does not.

## Holes left (be honest)

- Overflow laundered through `Wrap`: closed as far as types can. `let y:
  U8 = w + 1` is a compile error; leaving `Wrap` takes `bits(w)` written at
  the site, and every `Wrap` operation that can wrap is a `modular` site
  that `blaise audit` lists (internal/testdata/unproven/always `launder`). What is
  left is someone writing `bits(...)` on a counter on purpose.
- `log(e); 0`: a trace, then a made-up value. It is not silent, which is
  the rule; it may still be wrong.
- `-> T?` returning `none` for bad input: optional used as an error.
- Clamp as a domain rule before a conversion: indistinguishable from a real
  rule; should live in the data model (ranged fields).
- Foreign contracts: outside what is proven. Ranges and `ensures` over
  integers and `Bool` are tested after every call; a lie stops the program
  naming the clause (internal/testdata/contract/liar). An `ensures` the wrapper
  cannot evaluate (a program function, a record field, a process
  library) is only covered by the proven sites keeping their run-time test
  in every build. A wrong C type or `nothrow` is still the contract
  writer's to get right.
- Windows-only code (internal/testdata/windows/events) is checked and cross-compiled
  with `--target windows` on the Mac; its 4 tests and the 366 of
  internal/testdata/run were run on a Windows 11 VM (all pass). Nothing reruns them
  automatically.
- Stack: the build checks the frames as compiled (`-fstack-usage`), so
  only the C library's and foreign code's stack is unmeasured; threads keep
  1 MiB for it, and the first thread is checked at startup against the
  system's limit.
- Wrong logic: contracts and mutation testing, not the type system.

## C++ use cases, and where each is exercised

Every row is a project whose tests pass (`blaise test`) after the refactor.

| What C++ programs do | Blaise form | Exercised in |
|---|---|---|
| Integers of every width, signed and unsigned | ranges, `U8`..`I64` | internal/testdata/run/features, juliet (211 CWE cases) |
| Checked arithmetic | `narrow(a + b) else fail` | crunch, logscan, juliet |
| Modular arithmetic, hashes, PRNGs | `Wrap[T]`, `bits` | lz4, xxhash, kv |
| Counters, timestamps | `Count` | udpcount, echo, ratelimit |
| Floats, math | `F32`/`F64`, `std.math`, `to_int` | drift, glint, cjson |
| Bit twiddling, reinterpretation | `& | ^ << >>`, `bits`/`from_bits`, `std.math.bits` | lz4, picohttp, features |
| Wire formats, endianness | `read_be`/`write_le` | tlv, dns, spec/rtp |
| Compression | `append_back`, slices | lz4 |
| Parsing text and JSON | `Text`, `Bytes`, `match` | cjson, picohttp, logscan |
| Containers: vector, stack, deque, map | `List`, `Array`, `Queue`, tables | features, lrucache, planner |
| Heap growth where no bound exists | `List[T]`, `Bytes` | grow |
| Records, enums, optionals, errors | `type`, `enum`, `T?`, `T or E` | every project |
| Recursion with bounded stack | `recurses max N` | spec/tree, cjson |
| Cleanup (RAII) | owned handles; a function that holds, and one that uses | drift (SDL), voice (Opus) |
| Shared state without races | tables, `reads`/`writes` | kv, planner |
| Reading and writing gzip, zlib, deflate | `std.compress.flate`, `std.compress.gzip` | net/unpack (against Go) |
| Vector instructions, assembly | `std.simd`, contracts | std.crypto.sha256, std.bytes |
| JSON, SHA-256, UTF-8, numbers as text | `std.encoding.json`, `std.crypto.sha256`, `std.unicode.utf8`, `std.strconv` | net/formats, against Go's library on 20,000 lines |
| TCP, UDP, clock | `net`, `std.net.udp`, `std.net.dns`, `clock`, `std.time` | echo, dns, udpcount, net/loop |
| Threads and queues | `go heavy`, `Chan`, `select` | crunch, sigwatch, tasks |
| Environment, files, directories, other programs | `env.parse`, `std.os`, `std.os.exec` | spec/config, logscan, net/stdio, net/system |
| Calling C/C++ libraries | `import cpp` contracts | cabi, callback, drift (SDL3), contract/liar |
| Being called from C | `kind = "lib"` C API | capi |
| Drivers, code with no operating system | `os = "none"`, `std.mmio` | uart (against memory in place of the device) |
| Untrusted code isolated | `process` imports | process |
| Windows APIs | `import cpp "windows.h"` | windows/events (cross-built, 4 tests run on a Windows VM) |
| A real server | all of the above | kv (Redis clients talk to it), dns, web |

Not covered, by design: inheritance and virtual dispatch (enums and
callbacks instead), exceptions (results), pointers and references (row IDs, `inout`), macros,
operator overloading, functions kept as values (one written where it is passed
may read what is around it).

Generic functions came after the rest, once a library needed them: `std.slices`
ordered `I64` and nothing else. No keyword was added: brackets after the
function's name, and `fn(T, T) -> Bool` as the type of a parameter. A `T` can be asked
to have `==`, an order, arithmetic or a hash, and no more: there are no traits or
interfaces to declare, and what else a body does with one, it is given as a
function, by name or written there. Sorting a million integers runs the same number of
instructions through the generic function as it did through the one for `I64`.
Generic types (SPEC 7.5) use the same brackets and the same rules, so that a
pair, a small map or a tree is written once.

## Size, before and after

- Types: `Secret` and `Stack` out, `Count` and `Wrap[T]` in: the same
  number, but each new one replaces a family of functions and makes the
  meaning part of the declaration, where it cannot be forgotten at one site.
- Standard library: 37 functions out (`checked_*` 4, `saturating_*` 3,
  `wrapping_*` 3, `modular_*` 3, `read_*`/`write_*` 12, `*_bits`/`*_from_bits`
  12), 6 in (`read_be`, `read_le`, `write_be`, `write_le`, `bits`,
  `from_bits`). Site kinds: `saturate` and `wrap` out, `modular` in.

- Later: 5 float functions out of the language into `std/`, one parameter
  type (`View[T]`) in. The library is nine modules of Blaise, and a program
  carries only those it names.

## Progress

- [x] V010 default-deny trace rule
- [x] `Count`
- [x] `Wrap[T]`
- [x] `narrow` of an exact expression replaces `checked_*`
- [x] `bits`/`from_bits`, `read_*`/`write_*` merged
- [x] `import wasm` removed: about 1,100 lines and two outside tools, used by no program; `import process` isolates any library, and `wasm2c` can be run by hand
- [x] `Stack`, `Secret` removed
- [x] examples, testdata ported; SPEC, context.md updated (the grammar
  names no types, so it is unchanged)
- [x] foreign `ensures` tested at the call; `modular` audit sites; `Wrap`
  leaves only through `bits`
- [x] all tests pass: `go test ./...`, check/fmt/test of every project,
  example release builds
