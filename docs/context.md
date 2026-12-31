# Blaise for models

This page teaches you enough Blaise to read and change a project. It is
short on purpose: the full rules are in SPEC.md, and the tools below answer
questions about a project without opening files. `blaise context` prints
this page; `blaise grammar` prints the grammar as GBNF.

## How to work on a project

1. `blaise summary` prints the public surface of every module: types,
   tables, function signatures with their clauses and documentation, and the
   names of the examples. Start here. `blaise summary <module>` prints one.
2. `blaise doc <symbol>` prints one declaration without its body. A symbol
   is `name`, `module.name` (the module's full dotted path or its last
   segment, as in `lru.put` or `cache.lru.put`), or `Type.Variant`.
3. `blaise refs <symbol>` lists every place a declaration is named, with the
   enclosing function or test: callers, effect clauses, patterns, record
   literals. Read it before you change a signature, a type or a table.
4. Edit only the files of the modules you change. Do not read the `.blz` of
   a module you only call: its `.api.blz` (what `summary` prints) is the whole
   contract, and the compiler proves your calls against it.
5. `blaise fmt <dir>` formats; unformatted code does not compile.
   `blaise check` proves; `blaise test` runs the tests and examples. Fix
   every diagnostic: each has a stable code (table at the end), a range, and
   usually the fact that was missing.

`summary`, `doc` and `refs` take `--dir <project>`; `check`, `test`,
`build` and `audit` take the project directory as their argument. All take
`--json`.

## The shape of a project

```
project.toml          name, kind ("bin" or "lib"), stack_max (bytes; 262144 will do), all three required; heap_max and net_max (optional; net_max, 256 if left out, is how many connections and listeners are open together: say more for a larger server), commit ("startup" or "on_use", bin only), loop_max (optional)
src/main.blz          entry point of a bin; no .api.blz
src/a/b.api.blz       public surface of module a.b: reviewed by a person
src/a/b.blz           its implementation
src/a/b.test.blz      its tests: `use` lines, helper functions, then `test` blocks
imports/<lib>.contract  declarations of a C or C++ library: module <lib>
```

Each file has its own `use` lines, for what that file names.
`use a.b` imports module `a.b`; its items are then always written
`b.name` (the last segment), never unqualified. No cycles between modules.

Items appear in a fixed order. In a `.api.blz`: `use`, `const`, `type`/`enum`/
`error`, `table`, `state`, function signatures with clauses,
`example` blocks. In a `.blz`: the same, then public function bodies **in
`.api.blz` order**, then private functions. Tests are never in a `.blz`: they are in
the `.test.blz` beside it, which sees the module's private items.

A public function's `.blz` copy repeats only its first line (name,
parameters, return type), identical to the `.api.blz`. Its clauses live in the
`.api.blz` only. Private functions carry theirs in the `.blz`, and need no
`reads` and `writes`: the compiler finds them.

A module with state and a function that can fail, whole. What callers name in
their clauses (a `state` with its type and first value, a `table`) is in the
`.api.blz` and is not written again in the `.blz`:

```
// src/tally.api.blz
type Sum {
  cents: I64
  rows:  Count
}

error TallyError { TooLarge }

/// Everything added so far.
state sum: Sum = Sum { cents: 0, rows: 0 }

/// Adds one amount, in cents.
fn add(cents: I64) -> or TallyError
  writes sum
```

```
// src/tally.blz
fn add(cents: I64) -> or TallyError {
  sum.cents = narrow(sum.cents + cents) else fail TooLarge
  sum.rows = sum.rows + 1
}
```

```
// src/tally.test.blz
test "amounts add up" {
  add(250) else fail
  add(-50) else fail
  expect sum.cents == 200 && sum.rows == 2
}

test "a sum past the range is refused" {
  add(9_223_372_036_854_775_807) else fail
  add(1) else |e| {
    expect e == TooLarge
    return
  }
  fail
}
```

`main` then has `use tally` and `writes tally.sum`.

## Syntax in one screen

```
use plan.graph

const LIMIT: U32 = 1_000
const HEX: Array[U8, 4] = [0x30, 0x31, 0x32, 0x33] // an Array, never a List

/// A doc comment: `///` before an item.
type Point {
  x: Int in 0..=4095
  y: Int in 0..=4095
}

enum Shape {
  Circle(F64)
  Rect(F64, F64)
}

error ParseError { Short, BadTag }   // an enum that `fail` can use

type Meters { raw: F64 }            // keeps a unit apart

fn area(s: Shape) -> F64 {
  return match s {
    Circle(r)  -> 3.14 * r * r
    Rect(w, h) -> w * h
  }
}

fn tag(buf: Bytes[max 64], at: Int in 0..=63) -> U8 or ParseError
  requires at < buf.len
{
  let t = buf[at]                   // proven by requires
  if t > 9 { fail BadTag }
  return t
}
```

- One statement per line, no semicolons. `//` comments.
- Names: `snake_case` for values, functions, fields, tables, modules;
  `PascalCase` for types and variants (`Id`, not `ID`); `UPPER_SNAKE` for
  constants.
- Keywords, which cannot be names: `break const continue else ensures enum error
  expect fail false fn for go if import in inout is let match none old or reads
  recurses requires result return select set sink some state table true type use
  var while writes`.
- `&`, `|` and `^` beside a comparison need parentheses: `(b & 0xC0) == 0x80`.
- Booleans: `&&`, `||`, `!`. There is no `and`, `or` or `not`: `or` is
  only used in types (`T or E`).
- Calls: the first argument is positional, every later one is labelled
  with the parameter name (`graph.depend(ship, on: build)`). A label may be
  left out when the argument is a variable of that name. Built-ins
  (`min(a, b)`, `read_be(buf, at: 2)`) accept either.
- Records: `Point { x: 1, y }` (a field named like its variable stands
  alone). In the head of `if`, `while`, `for`, `match`, parenthesise a record
  literal: `if p == (Point { x: 0, y: 0 }) { ... }`.
- `if` is also an expression and then needs `else`. `else` stays on the
  line of the `}`.
- Text literals have no interpolation: `"${x}"` is an error (L007). Turn a
  value into text with `describe(x)` (integers, `Bool`, enums and errors)
  and write the parts on separate lines or as separate calls, or build one
  text with `t.append(describe(x)) else ...`.
- Array literals fill any collection: `let v: Bytes[max 256] = [7, 8]`,
  `var xs: List[U8, max 4] = []`.
- Loops: `for i in 0..n`, `for x in list`, `while cond`, `break`,
  `continue`; `parallel for` over parts of lists, below. Assign with `=`, `+=`, `-=`, `*=`.
- Clauses go between the header and `{`, which then sits on its own line,
  in this order: `requires`, `ensures`, `reads`, `writes`, `recurses max N
  else Variant`.

## Types

- Integers are ranges: `Int in 0..=255`, `Int in -5..5` (excludes 5).
  `U8`..`U64`, `I8`..`I64` are abbreviations. A smaller range fits a larger
  one; never the other way without `narrow`.
- `Count`: a `U64` that counts up (ticks, totals, bytes seen). `c + n` with
  `n` a `Count` or an integer up to `U32` needs no proof; anything else on it
  is ordinary `U64` arithmetic. Use it for every counter and timestamp that
  only grows: `tick > c.born + DELAY`, not a subtraction.
- `Wrap[U8/U16/U32/U64]`: arithmetic modulo 2^n (`+ - * | ^ <<`), for
  hashes, checksums, random number generators and sequence numbers. No
  `<`/`>` on it. `let w: Wrap[U32] = x`, then `return bits(w * 2654435761)`
  into a `U32`: `bits(w)` is the only way out (a mask or a shift also gives
  a plain range). Built-in type names cannot be reused for your own types.
- `Bool`, `F32`, `F64`. A float literal is `F64`.
- Collections all have a fixed capacity: `Array[T, N]`, `List[T, max N]`,
  `Bytes[max N]` (= `List[U8, max N]`), `Text[max N]`, `Queue[T, max N]`
  (a `List` is the stack: `push`/`pop` at its end). Members: `.len`, `.cap`, `x[i]`
  (index must be proven), `x.get(i)` (optional), `x[a..b]` (bounds proven),
  `push(v)` (`or Full`), `pop()` (optional). `xs.append(s)` adds a text to
  a text, or a list, array or slice (even of `xs` itself) to a list, all or
  nothing (`or Full`). `xs.append_back(d, count: n)` appends `n` elements
  copied from `d` back, repeating when `d < n` (an LZ77 match; needs
  `1 <= d <= xs.len`). `xs.append_filled(0, count: n)` appends `n` times one
  value. `xs.truncate(n)` keeps the first `n` elements
  (needs `n <= xs.len`). `let t: Array[U16, 64] = filled(0)` fills an array.
  `embed("pages/index.html")` is a `View[U8]` of a file of the project, put in
  the program when it is compiled.
- Growable lists: `List[T]` and `Bytes` with no `max` live on the heap. Use
  one only when no bound can be written. `[]` is the only literal; `push`,
  `append`, `append_back`, `append_filled` are `or NoMemory` (a failure says nothing about
  the length). `xs.reserve(n)` (`or NoMemory`) makes room for `n` more and
  fills nothing: use it when the size is known. To write by index, give the
  list its size with `append_filled`, not with a loop of `push`. Read like a bounded list; no
  `.cap`. A `for x in xs` may not change `xs`: count over `0..xs.len`. One owner: moved by
  `let`/`=`/`sink`/`return`, never copied (`copy` is refused; `append` into
  another list). Only a local, a parameter or a result: never a field, a
  column, an element or an optional. Not the same type as a bounded list:
  `append` copies between them. `heap_max` in `project.toml` bounds them all.
- Bytes: `let n: U32 = read_be(buf, at: i)` (`read_be`/`read_le`; the
  width is the expected type, `U16`/`U32`/`U64`) and
  `write_le(buf, at: i, value: v)` (the width is `v`'s declared type: put a
  literal in a typed `let` first) need `at + width <= buf.len`; a write keeps
  the length and the other elements known. `bits(x)` gives the bit pattern
  of an `F32`/`F64` (IEEE 754) or `I8`..`I64` (two's complement) as the
  unsigned type of its width; `let x: I16 = from_bits(b)` goes back.
- Bytes become text only through `utf8(b)`: a `Text[max N]?` of the
  bytes' capacity, `none` when they are not UTF-8, with `.len == b.len`.
- Integers and floats convert only by name: `to_f64(n)`, `to_f32(n)` (from an
  integer or the other float type), and `let n: I32 = to_int(x) else fail E`
  (cut towards zero; an `I32 or OutOfRange`, failing for a NaN or a value
  outside the type). The solver knows comparisons, `abs`, `floor`, `min`,
  `max`, `clamp` and int-to-float ranges, not `+ - * /` or `math.sqrt`: guard or
  clamp the value you convert,
  `to_int(clamp(t * 255.0, lo: 0.0, hi: 255.0)) else return` is proven.
  `to_f32` of an `F64` is an `F32?`: `let f = to_f32(x) else ...` (none when
  x is finite and past the largest F32).
- A function that only reads a list takes a `View[T]`: `fn sum(xs: View[U8])`
  accepts any `Bytes`, `Array[U8, N]`, slice, literal or `Text`, and copies
  nothing. Taken `inout`, its elements can be changed in place, and its
  length cannot: `fn reverse[T](xs: inout View[T])`, `reverse(xs[1..4])`. Only a
  parameter can be one: `let part = xs[a..b]` is a copy, as large as `xs` may be, so
  pass `xs[a..b]` to a function instead (C023).
- `use std.math` (then `math.sqrt(x)`, `math.pow(x, y: e)`): the library, in
  Blaise, with the names and the behaviour of Go's. What you know as
  `strings.ToUpper` is `strings.to_upper(xs, out)`: what a function makes is
  added to `out: inout Bytes`, and it takes a `View[U8]`, so text or bytes.
  Unlike Go's `Args`, `os.arg(sys.args, at: 0, into: b)` is the first argument.
  - text: `std.bytes` (`index`, `has_prefix`, `trim_space`, `split_seq`),
    `std.strings`, `std.strconv` (`atoi`, `parse_float`, `format_int`),
    `std.fmt` (`fixed`, `hex`, `column`), `std.regexp`, `std.unicode`,
    `.utf8`, `.utf16`, `std.html`, `std.text.tabwriter`, `.scanner`
  - lists: `std.slices` (`sort`, `contains`, `reverse`, `map`), `std.maps`,
    `std.cmp`, `std.container.{heap,list,ring,sets}`, `std.index.suffixarray`
  - formats: `std.encoding.{json,xml,csv,base64,base32,hex,pem,asn1,binary,ascii85}`,
    `std.compress.{gzip,zlib,flate,bzip2,lzw}`, `std.archive.{tar,zip}`,
    `std.image`, `.{png,jpeg,gif,color}`, `.color.palette`, `std.mime`, `.multipart`,
    `.quotedprintable`. A reader gives a token or a part at a time: `new`,
    then `next` until it says that nothing is left.
  - network: `std.net.http` (messages), `.server` (a whole server), `.session`
    (one connection, for a light task), `.client`,
    `.cookie`, `.cookiejar` (sends back the cookies that servers set),
    `std.net.websocket` (`.line`: one of them, for a light task),
    `.url`, `.netip`, `.udp`, `.dns`, `.mail`, `.smtp` (sends mail), `.textproto`
  - TLS: `tls.serve(sys.net, listener, chain, key)` or `tls.connect(sys.net,
    conn, host, roots: "", within: 5000)`, then `net.read` and the rest as
    before; `client.get(net, clock, link, limits, message)` of
    `std.net.http.client` takes https links. These,
    and `std.crypto.{rsa,ecdsa,ecdh,ed25519,x509,hpke}`, need OpenSSL installed;
    `.{mlkem,mldsa}`, safe from quantum computers, need 3.5 or later.
  - secrets: `std.crypto.{sha256,sha512,sha3,sha1,md5,hmac,aes,gcm,hkdf,pbkdf2,rand,subtle}`,
    `std.hash.{crc32,crc64,adler32,fnv,maphash}`, `std.uuid`
  - numbers: `std.math`, `std.math32`, `std.math.{bits,rand,big,cmplx}`
  - the system: `std.os` (files, directories, `arg`), `std.os.exec`,
    `.files` (whole files and trees), `.user`, `.signal`, `std.path`, `std.flag`,
    `std.log`, `std.log.slog` (JSON lines), `std.time`, `std.time.zone`
  - a database: `std.database.sql` (prepare, bind, step, read columns, transactions),
    opened by `sqlite.connect` of `std.database.sqlite`
  - the terminal: `std.term` (each key as it is pressed, the window's size;
    it is put back however the program ends) and `std.term.screen` (draw all of it
    between `screen.begin(sys)` and `screen.show(sys)`; only changes are sent).
    A function that reads keys `writes term.typed`, one that draws `writes screen.drawn`
  - close to the machine: `std.simd` (16 bytes at a time), `std.mmio` (device
    registers; a driver is a lib with `os = "none"`, SPEC 14.2)

  `blaise summary std` lists the modules; `blaise summary std.strconv` prints
  one, used by the project or not, with how to use it where that needs saying.
  Look a function up there instead of guessing its name.
- Float functions: `floor` (`ceil` and `whole` are in std),
  and `min`, `max`, `abs`, `clamp` take floats as well as integers. All
  arguments have one float type; a literal takes it (`max(x, 0)`). They never
  fail; `math.sqrt(-1.0)` is a NaN.
- C013 (a range wider than 64 bits) goes away when a test before the
  expression bounds it: `if x > 1000 { return 0 }` then `x * x * x`.
- `T?` is an optional: `some(v)` or `none`. It is a value; store it, pass it.
- `T or E` is a result. It is not a value: handle it where it appears.
  `or E` alone means "nothing, or fails with E". `T? or E` is not a type.
- A function can be generic: `fn least[T](xs: View[T], before: fn(T, T) -> Bool) -> T?`,
  called `least(jobs, before: earlier)` or
  `least(jobs, before: fn(a, b) -> a.at < b.at)`, or with statements,
  `fn(x) { ... return y }`. A passed function reads the variables around it, never
  changes them, and knows nothing proven of them outside. The types are found in
  the arguments and the expected result. Nothing is known of a `T` but what is
  asked: `[T: Equal]` has `==`, `Ordered` also `<`, `Number` also `+ - * /`, `Key`
  has `==` and `hash_of`, `[E: Error]` is an error. `[T, max N]` takes a capacity:
  `xs: List[T, max N]`. `fn(T) -> U or E` is a function that can fail.
- `slices.sort_func(xs, before: f)` sorts a list of any kind, an array, or a part
  of one. `std.slices` has `map`, `filter`, `fold`, `contains_func`, `all_func`,
  `index_func` and more; `std.maps` `Map[K, V, max N]`
  (`var m: maps.Map[U32, U8, max 64] = maps.new()`, `maps.put(m, key: k, v: x)?`,
  `maps.get(m, key: k)`), `std.container.sets` and `std.container.heap` a set and
  a priority queue.
- So can a record or an enum: `type Pair[A, B] { first: A  second: B }`, always
  written `Pair[U8, Bool]` as a type and `Pair { first: a, second: b }` as a
  value. Declare the type when the values do not say it:
  `let p: Pair[U8, U8] = Pair { first: 1, second: 2 }`. An error is not generic.
- Types of another module: `graph.TaskId`. There are no references, pointers,
  classes or exceptions.

## Arithmetic is proven

The type of `a + b` is the exact range of its results. Storing it in a
narrower type must be proven; a literal inside arithmetic is the one-value
range of itself.

```
let a: U8 = x               // x: U8
let c = a + 1                // Int in 1..=256
let d: U8 = a + 1            // V001: 256 does not fit, unless a < 255 is known
```

The checker learns facts from `if`, `while`, `match`, `requires`, called
functions' `ensures`, and loop invariants it infers. It reasons about linear
relations (sums of variables, `.len`, constants), so this compiles:

```
if buf.len - at < 3 { fail Truncated }
let kind = buf[at]                       // at < buf.len is known
let len: U16 = read_be(buf, at: at + 1) // needs at + 3 <= buf.len
```

When a proof fails, **add a check, not an annotation**: there is no
`assume` or cast. Ways out, in the order to prefer them:

1. An `if` that fails, returns or narrows: `if n > MAX { fail TooBig }`.
2. A tighter declared range on a parameter, field or `var`.
3. A type that says what the value is: `Count` for something that only
   counts up, `Wrap[T]` where wrapping is the meaning (4.1.1 of the spec).
4. `narrow(a + b) else fail E`: `narrow` computes its argument exactly and
   is `T or OutOfRange`, so it is also the checked `+ - *`; it needs an
   expected type (`let s: I64 = narrow(a + b) else fail E`). A fallback is
   rejected, `match e { OutOfRange -> 0 }` too: say what an out-of-range
   value means before converting (`if x > 255 { return none }`,
   `clamp(x, lo: 0, hi: 255)`), so the conversion is proven and its `else`
   never runs.

There is no saturating or wrapping function: a value that must stop at a
limit tests it (`if n < 255 { n = n + 1 }`), and a clock that may go back
is a guard that fails (`if now < start { fail ClockBackwards }`).

A `let` of an all-literal integer needs a type: `let k: U8 = 5`. So does a `var`
set from arithmetic: `var end: Int in 0..=4096 = min(at + 64, 4096)`. A `var`
of integer type keeps its declared range as an invariant; every assignment
is proven to stay inside it.

Facts about a **state field** are kept like those about a variable, until
the state may have changed: a call to a function that `writes` it, or a
loop that changes it.

```
if counter.n < LIMIT { counter.n = counter.n + 1 }
```

A variable larger than `stack_max` is an error (C023): keep large buffers
in a `state`. Passing a literal or a short list to a parameter of large
capacity is fine.

## Failure

Every result and every optional used where a plain value is needed is
handled at once:

```
let a = f(x) else fail Short             // fail with another error
let e = f(x) else |err| fail Io(err)     // bind the error
let g = f(x)?                            // same error type: propagate
let b = f(x) else |err| return code(err) // leave, having looked at the error
let d = f(x) else |err| default_for(err) // a value chosen from the error
let n = q.pop() else 0                   // optional: none is a value, any else works
if q.pop() is some(v) { ... }            // test without leaving
while todo.pop() is some(id) { ... }
```

- `?` right after a call belongs to that call, inside an expression too:
  `10 * digit(c)? + n`. An `else` ends the whole expression: give it a `let`.
- Built-in failures are errors of their own (`Full`, `NoMemory`, `OutOfRange`): in a
  function whose error has a variant `NoMemory`, write
  `out.append(x) else fail NoMemory`, not `?`. `env.parse` fails with `Absent` or
  `Invalid`.
- `fail V` ends the function with `V`, a variant of its declared error.
- A variant is written bare where the type is known, even one of another
  module's error: `e == Miss`, `fail Short`, `match e { Miss -> ... }`.
  Neither `lru.Miss` nor `lru.CacheError.Miss` is a value.
- To branch on the error of a call:

  ```
  let v = lru.get(k) else |e| {
    if e == Miss { continue }      // or return a default, count it, ...
    return Exit.Failure
  }
  ```
- `return e` forwards `e` unchanged when its type is exactly the return type.
- A function returning `T?` writes `return some(v)` or `return none`.
- A value computed as a statement must be used: `let _ = f(x)`.
- Ignoring, falling back and leaving on a failure are counted at run time
  and listed by `blaise audit`. One that is proven to happen every time is
  an error (V009), as is a second `remove` of the same row ID.
- A failure (`T or E`) cannot be discarded. An
  `else` that gives a value or leaves must bind the error and something must
  follow from it (`else |e| ...`): on some path it fails, is used in a value,
  or the branch acts (a call statement, an `expect`, a write to state).
  Testing `e` only to give a value on every variant is still a fallback:
  `match e { OutOfRange -> 0 }` and `match e { Full -> return }` are
  rejected; `match e { Absent -> 80, Invalid -> fail Bad }` is not. The
  exception is an `else` the checker proves is never taken (V010). Write
  `?` or `else fail ...` when the function can fail.
  `x else 0`, `else return`, `else break` on a result are rejected. This
  covers `narrow` and `to_int` (`or OutOfRange`) and
  `t.insert` (`or Full`). Where a full table should just skip the row,
  say so first: `if t.len < CAP { let _ = t.insert(r) else return }`
  proves the `else` never runs.
- When the row or socket may be gone already, `t.drop(id)` and `net.drop(s)`
  make sure it is gone and have no failure.
- With `loop_max = N` in `project.toml`, a `for` over a range must be proven
  to run at most N times (V011).

## Parameters

Value semantics everywhere. The convention comes before the type:

| | callee may | caller afterwards |
|---|---|---|
| (none) | read | unchanged |
| `inout` | read and modify | modified |
| `sink` | take ownership | cannot use the value again |
| `set` | initialise | initialised |

`var steps: List[TaskId, max 128]` declares without a value; only passing
it to a `set` parameter initialises it (a `push` on it is C019). To start
empty or with elements, give a literal: `var xs: List[U8, max 8] = []`. `copy(x)` copies a non-scalar explicitly.
What one part of an expression reads, a later part may not change (C035):
`xs[i + bump(i)]` needs a `let` for the first `i`; `next(r)? + next(r)?` is fine.
A label differing from the name: `fn depend(task: TaskId, on dep: TaskId)`,
called `depend(a, on: b)`.

## Tables and state

All program state lives in tables (fixed-capacity rows) and `state` (one
record per module).

```
table entries: Entry[max 4] {      // row type Entry, ID type EntryId
  key:   U64
  value: Bytes[max 256]
  next:  EntryId?
}

state order: Order = Order { head: none, tail: none }   // must be a record
```

| Operation | Type |
|---|---|
| `t.insert(Row { ... })` | `RowId or Full` |
| `t.get(id)`, `t.edit(id)` | row view, optional (none when stale) |
| `t.at(id)`, `t.edit_at(id)` | row view; `id` must be proven live |
| `t.remove(id)` | `or Stale` |
| `t.find(.col == v)` | `RowId?` |
| `t.remove_where(pred)` | count |
| `for id, row in t`, `for row in t`, `for r in edit t` | views |

- `.col` is a column of the current row inside a table operation.
- Count rows with a loop: `var k: Count = 0`, then
  `for r in t { if r.n > 3 { k = k + 1 } }`, and `min(k, t.len)` where the
  bound matters.
- An ID is live after `insert`, `find`, a successful `get`/`edit`, or as
  the loop ID, until the next remove or call to a function that writes the
  table.
- A row view is not a value: it cannot be returned, stored or passed to
  `sink`. While an `edit` view is live the table is otherwise untouchable.
  Copy what you need into locals first.
- A public function names every table and state it touches: `reads t` or
  `writes t` (writes implies reads). Its clauses must cover everything its
  callees touch. Another module's table or state: `writes graph.tasks`,
  `writes lru.order`. Leave `reads` and `writes` out of private functions and
  of `main`: the compiler finds them. One that has either is held to it.
- Only the declaring module may touch a table. Others hold its IDs and name
  it in clauses. A `.api.blz` may declare `table tasks: Task[max 128]` and leave
  the columns to the `.blz`.

## Contracts

```
fn clamp_to(x: I32, hi: I32) -> I32
  requires hi >= 0
  ensures result <= hi
```

`requires` is proven at every call site from the facts there; `ensures` at
every `return` (`result` is the value, `old(e)` the entry value). Clauses
may call pure functions (no effects, no capabilities); only the name and
arguments of such a call are known, not its body. A clause the solver
cannot prove is rejected even when true: restructure so a check
establishes it.

## Capabilities, main, recursion

```
fn main(sys: System) -> Exit
  writes graph.tasks
{
  let port: U16 = sys.env.parse("PORT") else return Exit.Failure
  sys.stdout.write_line("ready")
  return Exit.Success
}
```

The outside world is reachable only through `sys.env`, `sys.args`,
`sys.clock`, `sys.net`, `sys.fs`, `sys.stdout`, `sys.stderr`, passed down as
parameters (`out: Out`). `out.write_line(t)` and `out.write(t)` print
text, or bytes as they are: build long output in one `var out: Bytes = []`
(`out.append("a")?`, with `inout Bytes` parameters and `-> or NoMemory`) and write it
at the end. `describe(x)` renders an integer in decimal, a `Bool`, or an enum or
error value (with its payload) as `Text[max 128]`, which counts as up to 128 bytes when
it is appended to a bounded text:

```
sys.stdout.write_line("hits")
sys.stdout.write_line(describe(hits.count()))
```

`clock.millis()` is a `U64` of milliseconds that only goes forward.

TCP goes through `net: Net`. A `Listener` and a `Conn` are plain values
like row IDs; a closed one is `Stale`. What waits has a deadline, `within:` in ms, and
fails with `Wait` when it passes:

```
let l = net.listen(7000, address: "127.0.0.1") else |e| ... // reached from this machine only
let l = net.listen(7000) else |e| ...           // from the whole network; port 0: the system chooses, net.port(l)
let c = net.accept(l, within: 1000) else |e| ...            // Wait: nobody; Full: no slot (net_max)
let n = net.read(c, into: buf, within: 30000) else |e| ...  // appends to a Bytes[max N] place; Wait, Closed
let m = net.write(c, bytes: out, within: 5000) else |e| ... // m may be less than out.len; Wait, Closed
let d = net.connect("127.0.0.1", port, within: 5000) else |e| ... // numeric IPv4 only
net.drop(c)                                     // net.close(c) fails with Stale when closed already
```

`error NetError { Wait, Closed, Full, Stale, Denied, InUse, Invalid, Failed }`. Tests
have no `Net`. A server has a light task for each client (`examples/echo` is a whole
one); a state they share belongs to one task, which the others ask through a channel
(`examples/kv`). For a socket or a channel, whichever comes first: `select` with
`c ready ->`.

HTTP is `std.net.http.server`, one session for each client's task; `next_head`, `read`,
`begin`, `send` and `finish` are for bodies larger than memory. `std.net.http.client`
asks others.

Recursion needs `recurses max N else Variant`; recursive calls are then
fallible. No mutual recursion.

## Tests and examples

`example "..." { }` blocks go at the end of a `.api.blz`; `test "..." { }`
blocks in `x.test.blz`, beside `x.blz` (`main.test.blz` for `main.blz`), after its
helper functions. `expect cond` checks; `fail` with no value fails the test, in
the test itself only: a helper returns a `Bool`. `expect` too is for the test itself. A
test has no `sys`: no files, no network. `?` is not for tests: `let v =
f(x) else fail`. Each test starts with empty tables and fresh state. To test an
error:

```
let _ = get(2) else |e| {
  expect e == Miss
  return
}
fail
```

## Files and datagrams

```
use std.os

fn count_lines(fs: Fs) -> Count or os.OsError {
  var f = os.open(fs, path: "access.log")?
  var line: Bytes[max 4096] = []
  var n: Count = 0
  while true {
    let _ = os.read_line(f, into: line) else |e| match e {
      End -> return n
      _   -> fail e
    }
    n = n + 1
  }
}
```

`os.create`, `create_new`, `append`, `update` (to read and write), `read` (65536 bytes at a time: keep
that buffer in a `state`), `write(f, bytes: "text")`, `seek`, `close`,
`remove`, `rename`. `std.net.udp`: `bind(net, port)`, `receive(s, into:, from,
within:)`, `send(s, to: peer, bytes:)`. Text from bytes is `utf8(line)`, a
`Text?`; `t[i]` reads a byte of text as `U8`.

## Tasks and channels

```
let jobs: Chan[Job, max 8] = chan() else |e| fail Start(e)
let worker = go heavy fetch(jobs, replies) else |e| fail Start(e)
let r = replies.take()                       // T?, never waits
replies.send(x, within: 1000) else |e| ...   // ChanError: Timeout, Closed
let v = jobs.recv(within: 60000) else |e| ...
jobs.close()
worker.join(within: 2000) else |e| ...       // TaskError: Timeout, Full
select within: 100 {
  jobs -> |job| handle(job)
  jobs closed -> return
  replies <- pending -> { sent = true }
  replies closed -> return
  timeout -> report(Idle)
}
```

`go heavy f(args)` runs `f` (no result, no failure) on its own thread; the
kind is always written. `go light f(args)` runs it on a few threads shared by
all light tasks, for one that mostly waits: a long calculation in it holds up
others, C whose contract does not say `never blocks` (files, databases, `dns.lookup`) is
refused (C036), and a function that waits may not call itself there (C027).
Arguments
move in, taken as `let` or `sink`; `Out`, `Clock`, `Env`, `Args`,
`FsRead` (what of `Fs` only reads: an `Fs` is one) are shared, `Net` with light tasks,
and with heavy ones that use no socket; `Fs`, `System` refused. Join every task on every path
(C027). A task function's tables, states and libraries are touched by no
other code, and one that touches any is started by one `go`, not in a loop
(C028); a library is touched too through a helper that both call, and by who
drops its owned value. `std` may be used by all. For many tasks, a group: `var g: Tasks[max 100] = tasks()`, then
`go light f(x) in g else |e| ...` (`Full`: no room; a task that ends makes room),
and `g.join(within: ms)` joins them all, on every path (C027). Lend a group as
`inout` to a function that starts tasks in it. Every wait has `within: ms`.
`let n = heavy f(x) within: 2000 else |e| ...` runs a blocking or long `f` on a
thread and waits for its result, from any task or `main`: `Full` (no thread came free,
`f` never ran) or `Timeout` (it runs on, its result is dropped). `f` cannot fail
itself: it returns an optional or an enum. A
`select` has a `timeout` arm and a `closed` arm per channel (C029); `c ready -> ...`
waits for a `Conn` or `Listener`, which the arm then reads or accepts itself.
`task_max` (heavy, 16), `light_max` (1024), `chan_max` in project.toml.

## Lists cut into parts

```
parallel for part in split(world.x[0..n], world.dx[0..n], size: 1024) {
  move(part.x, dx: part.dx)                  // changes its own piece only
}
parallel for part in split(0..n, size: 256) {  // a range: whole lists stay readable
  var found: List[Hit, max 256] = []
  meet(part.at, end: part.end, found)?
  found                                      // what the part gives
} in order |found| {                         // once for each part, in their order
  log.hits.append(found) else fail Full
}
```

`part` has a view of each list by its last name (`part.x`; `split(a.x, other:
b.x, size: n)` for two alike), `part.at`, `part.end`, `part.number`, and is
no value itself. Lists are proven of one length (V002), `size` at least 1.
Parts may run at the same time, so the first block changes nothing from
outside, prints nothing, reads no clock, uses no channel, starts no task, makes
no growable list and calls no C library (C037, also through calls): it gives a
value, and the second block does the rest. The second may not change what the
first reads, nor wait. No `return`, `break` or `continue` of the loop. `fail`
and `?` end the function once every part has run: the split lists are changed
by all parts, and the second block has run only for the parts before the first
failure. In a test, `expect` goes in the second block. The values that wait for it are in
the frame: 4 KiB, or 32 of them if that is more (C023: give smaller lists). The answer never depends on the
number of threads. Light tasks share these threads, and one that is ready waits for
a part to end: keep parts under a millisecond where they matter. It pays when a part takes some microseconds and the loop 20 or
more: for a body of one multiplication, parts of 16,384 numbers.

## Foreign code

`imports/opus.contract` declares a C library as module `opus`; see
`blaise summary opus` in examples/voice. Contracts are trusted and reviewed
like `.api.blz` files: do not edit them unless asked. In a contract, F32/F64
cross as float/double, `$t.cstr` passes text NUL-terminated (with
`nul -> E.V`), a `-> Text[max N]` result is copied from a `const char*`, and
`type T = struct "c_type" { ... }` mirrors a C struct (`$p` or `$p.ptr`).
`callback T(params) -> R = "<C pointer type>"` takes a function by name; below it
`x = "$1->field"` or `xs.ptr = "$1"`, `xs.len = "$2"` say what a parameter is made
of, and `during call`, `during library` or `on thread` when C calls it: without
one of those it touches no table or state. `state c: Chan[T, max N] = chan()` is a
channel to one `on thread`.
`never blocks` below a function, or after `release "f"`, lets light tasks use it: only
for what waits for nothing and is done in about a millisecond.
`import process "lib.h"` runs C++ calls in a child process, with an optional
`timeout N ms -> E.V`. It needs `traps -> E.V`, the variant a call fails
with when the library crashes; handle it like any other error.

## Diagnostics you will meet

| Code | Meaning | Usual fix |
|---|---|---|
| F001 | not formatted | run `blaise fmt` |
| P001, P005 | syntax: often a keyword used as a name | the message says what was expected |
| P007 | `go` without its kind | `go heavy f(...)` |
| S001 | item out of section order | move it (public bodies first; in a `.test.blz`, helpers before tests) |
| S002 | item in the wrong kind of file | `test` goes in the `.test.blz`, `example` in the `.api.blz` |
| S004 | `.blz` header differs from `.api.blz` | copy the `.api.blz` first line |
| S006 | clauses repeated in the `.blz` | keep them in the `.api.blz` only |
| C001 | unknown name | qualify with the module's last segment; `use` it |
| C002 | wrong type | the message gives both; `error`, not `enum`, after `or` |
| C003 | wrong arguments | label every argument after the first |
| C004 | result or optional not handled | add `else ...` or `?` |
| C005 | `?` or `else` where it cannot be | `?` needs the same error type: else `else fail E` or `else |e| ...` |
| C009 | value dropped | `let _ = ...` |
| C010 | literal without a type | `let k: U8 = 5` |
| C023 | too much stack | a slice of a `View` in a `let`: pass it to a function; large buffers go in a `state` |
| C030, C031 | a value or a `use` that nothing uses | remove it, or name it `_x` |
| C035 | read, then changed in the same expression | `let` for the value read first |
| C034 | type or function parameter misused | give `T` through a typed argument; pass a plain named function |
| C036 | a light task reaches C code that may block | `heavy f(...) within: ms` for that part, or `go heavy`; in a contract of your own, `never blocks` if its documentation says so |
| C037 | a block of a `parallel for` does what depends on the other parts | give the value to the second block: `} in order |v| { ... }` |
| C020 | table or state not in `reads`/`writes` | add it to the clauses in the `.api.blz`; the message names the calls that lead there |
| C021 | table touched while a view is live | copy into locals, end the view first |
| V001 | value may not fit its range | check first, `Count`/`Wrap` if that is the meaning, or `narrow(...) else fail` |
| V002 | index or slice not proven | `if i >= xs.len { fail ... }` or `xs.get(i)`; for a parameter, `requires` says it: `requires at + n <= xs.len` |
| V004 | `requires` not proven at a call | establish it with a check before the call |
| V005 | `ensures` not proven | return something the facts bound |
| V008 | row ID not proven live | use `get`/`edit` with `else`, or re-`find` |
| V009 | a failure always happens where it is discarded | the code is wrong; fix the logic |
| V010 | a failure is replaced or left on without being looked at | `?`, `else fail ...`, a guard that proves it never fails, or `else |e| ...` where something follows from `e` |
| V011 | range loop not proven within `loop_max` | bound the count: `0..min(n, LIMIT)` |

Limits: 60 lines per function body, 500 per file, nesting depth 4, six
parameters. Split helpers early.

## Worked examples

examples/ in the repository holds small complete projects: `lrucache`
(tables of linked IDs, state), `planner` (cross-module `main`, private
columns), `tlv` (byte offsets and slices), `ratelimit`, `voice`
(foreign code), `crunch` (two tasks), `logscan` (a file). Read their `.api.blz` files through
`blaise summary`, and their `.blz` only when you need an idiom.
