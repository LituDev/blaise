# Blaise language specification — version 0.1

Status: implemented, and still changing: a later version may break programs. `blaise check` parses, type-checks and proves every
construct below; `blaise build` and `blaise test` compile programs to C++.
Source files use the extensions `.blz` (implementation), `.api.blz` (public
surface) and `.test.blz` (tests). The tool is called `blaise`.

Sections marked **(provisional)** are implemented too, but their names and
signatures are the likeliest to change.

---

## 1. Purpose and guarantees

A systems language with no garbage collector, compiled to a restricted subset of
C++, designed to be written by a language model and reviewed by a person.

A program that compiles has these properties, in code written in the language:

| Property | How it is obtained |
|---|---|
| No out-of-bounds access | Indices are proven in range, or the access is fallible |
| No integer overflow or division by zero | Integer types are ranges; results that do not fit are compile errors (a) |
| No null, no uninitialised read | Optionals must be matched; definite initialisation |
| No use-after-free, no double free | No stored references; typed row IDs with generation checks; owned values released once |
| No unhandled failure | Every fallible expression is followed by `else` or `?` |
| No heap exhaustion | All storage has a declared capacity (b) |
| No stack overflow | Recursion needs a declared depth; stack use is computed at build time (b) |
| No data race | State lives in tables; functions declare which tables they read and write |

(a) Wrapping is a declared type (`Wrap[T]`, 4.1.1). The one run-time limit
is a `Count` passing 2^64, which stops the program (4.1.1).

(b) What the build proves is a bound: the capacities, and the most stack
each thread uses. That the system has that memory is checked only under
`commit = "startup"` (the default, section 2), which writes every page of
the tables, the states and the first thread's stack before `main`. Under
`commit = "on_use"`, in tests, and on the threads of tasks, whose stacks are never written ahead, the system may end the
program at its first write to a page it cannot give. A growable list
(4.3.1) is the opt-in exception to declared capacity: it asks for memory as
it grows, and not getting it is an error the program must handle.

Not guaranteed: termination, logical correctness, the behaviour of foreign code
(section 14), hardware faults, and a `Count` passing 2^64 (585 years at one
addition per nanosecond). A program that does not end keeps running: its
loops are compiled so that C++ may not assume they end (`-fno-finite-loops`),
since a C++ compiler may otherwise delete a loop with no side effect and run
on into other code. A wrong result that breaks no rule is accepted;
section 15 makes such results visible: places where a program carries on
past a problem are listed (15.1), and mutation testing finds results nothing
pins down (15.2).

There are no exceptions, no panics, no assertions that abort, no macros, no
operator overloading, no inheritance and no functions kept as values. Functions
(7.4) and types (7.5) can be generic.

---

## 2. Project layout

The layout is fixed. A project that does not match it does not build.

```
project.toml             name, kind, dependencies, limits
src/
  main.blz                    entry point (kind = "bin" only)
  main.test.blz               tests of main.blz
  <dir>/<module>.api.blz      public surface of a module: human-reviewed
  <dir>/<module>.blz          implementation of that module
  <dir>/<module>/<part>.blz   further implementation files of that module
  <dir>/<module>.test.blz     tests of that module
imports/
  <lib>.contract         declarations for foreign libraries: human-reviewed
generated/               tool output, never edited by hand
```

- A module is one `.api.blz` plus one `.blz` with the same path. Its name is its path
  under `src/` with dots: `src/rtp/receiver.blz` is module `rtp.receiver`.
- A module that outgrows one file continues in parts: the `.blz` files
  directly inside a directory with the module's path
  (`src/arena/game/physics.blz` is a part of `arena.game`). At most 8 parts;
  a directory of parts holds nothing else.
- The `.blz` and its parts are one module: private names are seen in all of
  them and declared once, as in every module, in `main.blz` and in a contract
  (S009). Each file has its own `use` lines, section order
  (2.1) and size limits (2.2). Tables and states are declared in the `.blz`,
  never in a part. A public function's body may be in any file; within one
  file, public functions keep the `.api.blz` order.
- A module's tests are in its `.test.blz` (`src/rtp/receiver.test.blz`), and
  `main.blz`'s in `src/main.test.blz`; a module without tests has none. The
  `.test.blz` is part of the module as its parts are: its tests see the private
  names, and it has its own `use` lines. It holds the `test` blocks and
  the private items only they use, and has no line limit (2.2), so tests
  take no room from the code.
- What a `.test.blz` declares is test code, as Rust's `#[cfg(test)]`: only the
  test build has it. A `.blz` or `.api.blz` that names it is a compile error
  (`C033`).
- A `.test.blz` with no `.api.blz` and `.blz` beside it (`src/json/cases.test.blz`) is
  a module of the test build only, as Rust's `#[cfg(test)] mod`: its items
  are visible to every `.test.blz` that uses it, and a `use` of it in a `.blz`
  or `.api.blz` is a compile error (`C033`).
- `main.blz` has no `.api.blz`.
- Another module is used with `use rtp.receiver` and always called qualified by
  its last path segment: `receiver.accept(...)`. There are no unqualified
  imports and no aliases.
- Dependencies between modules must be acyclic.

`project.toml` has a fixed schema:

```toml
name       = "rtpd"
kind       = "bin"          # "bin" or "lib"
os         = "none"         # optional, lib only: no operating system under it (14.2)
stack_max  = 262144         # bytes; build fails if the computed stack exceeds it
heap_max   = 1048576        # optional, bytes: the most the growable lists hold together
net_max    = 1024           # optional: the most listeners and connections open together (256)
commit     = "startup"      # optional, bin only: "startup" (default) or "on_use"
loop_max   = 1000000        # optional: the most times a range loop may run
task_max   = 16             # optional: the most heavy tasks running together, 1 to 4096 (16)
light_max  = 1024           # optional: the most light tasks running together, 1 to 1000000 (1024)
chan_max   = 16             # optional: the channels of one type open together, 1 to 1000000 (16)
[dependencies]
# name = "version"
```

`[dependencies]` is reserved: there is no package manager yet, and nothing is
fetched. A program uses `std` (17.2) and the modules under its own `src/`.

`commit` says when a program takes the memory of its tables, states and
stack (the operating system gives a page only when it is first written):

- `"startup"` (default): before `main`, the program writes every page of
  every table and state and `stack_max` bytes of stack (at most 7 MiB, as
  the first thread's stack has 8). If the memory is
  not there, it ends having done nothing; afterwards no insert, push or
  call can run out of memory.
- `"on_use"`: nothing is written ahead, so a worst-case capacity costs
  nothing on a small input, but the operating system may end the program
  mid-run at the first write to a new page.

A library has no `commit` key. Tests always run as `"on_use"`.
`blaise summary` ends with the bytes of tables and state, `stack_max`, and the
setting. When the program starts light tasks, it and `blaise build` add the most
memory they take, and which function's take the most each, and for what (13.2).

Tables and state together may take as much as a program can reach from its
code: 2 GB on Windows and on a Mac with an Intel processor, 4 GB on ARM. The
build fails beyond that. On x86-64 Linux there is no such limit. Nowhere may a type or
a table be larger than the address space, 128 TB (`C016`).

`net_max` is the size of the socket table (12.1), part of static memory.
`task_max` and `light_max` size the tables of tasks (13.2) and `chan_max` each
channel type's table (13.4). These take memory only as far as they were ever
used, whatever `commit` says.

`loop_max`: every `for` over a range outside tests must be proven to run at
most that many times (`V011`), so a count from input is bounded first
(`for i in 0..min(n, LIMIT)`). Loops over collections and tables are bounded
by their capacity; `while` loops are not covered.

`heap_max` bounds all growable lists (4.3.1) together; a `push` or `append`
that would pass it fails with `NoMemory`. Without it the worst-case memory
is not a number the compiler can state, and `blaise summary` says so.

### 2.1 Section order inside a file

Items must appear in this order. Out-of-order items are a compile error.

| `.api.blz` | `.blz` | `.test.blz` |
|---|---|---|
| `use` | `use` | `use` |
| `const` | `const` (private) | `const` |
| `type`, `enum` | `type`, `enum` (private) | `type`, `enum` |
| `error` | `error` (private) | `error` |
| `table` | `table` (private, or the columns of one declared in the `.api.blz`) | `table` |
| `state` | `state` (private) | `state` |
| function signatures with clauses | public functions, in `.api.blz` order | functions |
| `example` blocks | private functions | `test` blocks |

### 2.2 Size limits

| Limit | Value |
|---|---|
| Lines in a function body | 60 |
| Lines in a file (a `.test.blz` has no limit) | 500 |
| Parts of a module (beside its `.blz`) | 8 |
| Block nesting depth | 4 |
| Parameters per function | 6 |

---

## 3. Lexical rules

- Source is UTF-8. One statement per line. No semicolons. Blocks use `{ }`.
- Comments: `//` to end of line. `///` before an item is its documentation.
- Values, functions, fields, tables and modules are `snake_case`. Types, enum
  variants and error variants are `PascalCase`. Constants are `UPPER_SNAKE`.
  The compiler enforces this. A name in capitals only is read as a constant,
  so a type name needs a lowercase letter (`Id`, not `ID`). A leading `_`
  marks a value that is bound but not used (`_i`).
- A value bound by `let`, `var`, `for`, a pattern, `else |e|`, a select arm
  or a parameter, and never named again, is a compile error (`C030`)
  unless its name starts with `_`. A parameter named only in its
  function's `requires` or `ensures` clauses is used. An `else |_e|` does
  not look at the failure (15.1).
- A `use` line whose module the file never names (`mod.name` in a type, a
  call, a value or a `reads`/`writes` target) is a compile error (`C031`).
  Uses are per file: a `.api.blz` that names a module only in a function
  signature uses it, and so does the `.blz` that repeats the signature.
- A private item the program never reaches is a compile error (`C032`), as
  Rust's `dead_code`. The program starts from `main` and from the public
  items of each module; a use counts from the item it is written in, so a
  function that only calls itself is unused. Tests do not count: an item
  only tests reach belongs in the `.test.blz`, where it is used when a test
  reaches it. The check runs once the program has no other errors.
- `blaise fmt` defines the only accepted formatting. Unformatted code is a compile
  error.
- Newlines end statements. They are ignored inside `( )`, `[ ]` and record
  literals. A statement continues on the next line only when that line starts
  with the `else` of a failure handler, or, in a function header, with a clause
  keyword. The `else` of an `if` stays on the line of the closing `}`.
- In the head of `if`, `while`, `match` and `for`, `Name {` opens the block, not
  a record literal: `if p == (Point { x: 0, y: 0 }) { ... }`.
- A trailing comma is allowed in argument, array, tuple and record lists.

### 3.1 Canonical formatting

`blaise fmt` keeps the author's line breaks and rewrites the rest:

- Two spaces of indentation per open bracket, counted once per line. A line
  that starts with a continuing `else` or a clause keyword is indented one more
  level. A function with clauses puts `{` on its own line.
- One space between tokens, except: none around `.`, `..` and `..=`, inside
  brackets, before `,` `:` `?`, after prefix `-` and `!`, before the `(` of a
  call and the `[` of an index or type arguments, and inside `else |e|`.
- Runs of blank lines become one. No blank line at the start or end of a file
  or a bracket, or before a continuation line.
- The types of consecutive fields in a `type` or `table` body are aligned, and
  so are the `->` of consecutive match arms. Nothing else is aligned.

Keywords:

```
break  const  continue  else  enum  error  expect
fail  false  fn  for  go  if  import  in  inout  is  let  match  none  old  or
reads  recurses  requires  ensures  result  return  select  set  sink  some
state  table  true  type  use  var  where  while  writes
```

A keyword where a name is expected is the error `P001 "table" is a keyword
and cannot be a name`, which suggests another name; parsing then goes on
with the keyword read as that name.

`max`, `edit`, `test` and `example` are not reserved. They have their special
meaning only in fixed positions (`[max N]`, `recurses max N`, `in edit t`, and
at the start of a `test` or `example` block) and are ordinary names elsewhere,
so `max(a, b)` and `t.edit(id)` are valid.

Literals: decimal `1500`, hex `0xFF`, binary `0b1010`, `_` as digit separator,
floats `1.5`, `true`/`false`, text `"..."` with `\n \r \t \\ \" \u{...}` escapes
and no interpolation (`${` inside a text literal is an error, so that a
template is never printed as it stands),
array literals `[a, b, c]`, and tuples `(a, b)`, which appear only as arguments to
built-in constructors such as `Env.of`. An array literal takes the collection type its
context expects, and its length must fit that type's capacity.

---

## 4. Types

### 4.1 Integers

Every integer type is a range. `Int in A..=B` is the type of integers from `A`
to `B` inclusive. `A..B` excludes `B`.

Named fixed-width types are abbreviations:

| Name | Range |
|---|---|
| `U8` `U16` `U32` `U64` | `0..=2^n - 1` |
| `I8` `I16` `I32` `I64` | `-2^(n-1)..=2^(n-1) - 1` |

No range may extend outside `I64` or `U64`. The compiler chooses storage.

A value is accepted wherever its range is contained in the expected range, so a
`U16` can be passed where a `U32` is expected. The other direction needs
`narrow` (section 5).

### 4.1.1 Counters and modular integers

Two integer types say how arithmetic on them behaves, once, where the value
is declared, instead of at each operation:

| Type | Meaning |
|---|---|
| `Count` | A `U64` that counts up: ticks, bytes seen, packets lost |
| `Wrap[T]`, `T` one of `U8` `U16` `U32` `U64` | A `T` whose `+ - * \| ^ <<` are modulo 2^n: hashes, checksums, random number generators, sequence numbers |

`c + n`, with `c` a `Count` and `n` a `Count` or an integer in `0..=2^32 - 1`,
is a `Count` and needs no proof; passing 2^64 stops the program with a
message (section 1). Every other operation on a `Count` is ordinary `U64`
arithmetic, proven as usual: `c - start` needs `c >= start`. `Count` and
`U64` convert both ways.

On a `Wrap[T]`, `+ - * | ^ <<` with another `Wrap[T]` or an integer whose
range fits `T` give a `Wrap[T]` modulo 2^n; the checker still knows the
exact result where it fits (`w + 4` with `w == 3` is `7`). `& >> / %` give
plain ranges, as a mask or a shift says which bits are kept. Two different
`Wrap` types do not mix. `<` `<=` `>` `>=` are compile errors: order means
nothing modulo 2^n, so compare a distance (`let d = bits(seq - next)`, then
`d < 32768`). A value whose range fits `T` is accepted as a `Wrap[T]`. The
only way out is `bits(w)`, the bit pattern as a `T`: `let y: U8 = w + 1` is
a compile error, so a value that may have wrapped never becomes a quantity
unseen. Nor is it one as an index, a bound, a count, the operand of a `-` alone,
or what `max`, `min`, `abs`, `clamp`, `narrow` or `to_f64` takes. What holds a
`Wrap[T]`, as `List[Wrap[T], max 4]`, is another type than what holds a `T`, both
ways, and a value that one branch gives as a `Wrap[T]` is one.

```
fn hash(seq: U32) -> Int in 0..=8191 {
  let w: Wrap[U32] = seq
  return (w * 2654435761) >> 19  // >> gives a plain range
}
```

These names, and every other built-in type name, cannot be given to a
user type or enum.

### 4.2 Other scalar types

- `Bool`
- `F32`, `F64`: IEEE 754. Each operation is rounded by itself, so a program
  prints the same digits on every machine. Float operations never fail; division by zero yields
  an infinity or NaN. So do the functions of floats (section 17): `math.sqrt(-1.0)`
  is a NaN, not an error.

### 4.3 Bounded collections

All collections have a capacity fixed at compile time.

| Type | Meaning |
|---|---|
| `Array[T, N]` | Exactly `N` elements |
| `List[T, max N]` | 0 to `N` elements, with `.len` |
| `Bytes[max N]` | `List[U8, max N]` |
| `Text[max N]` | UTF-8 text of at most `N` bytes, always valid |
| `Queue[T, max N]` | Bounded FIFO |

For a `let` parameter (section 6), a collection with a smaller capacity is
accepted where a larger one is expected.

Common members: `.len`, `.cap`, `x[i]` (index must be proven in range),
`x.get(i)` (returns `T?`), `x[a..b]` and `x[a..]` (bounds must be proven),
`x.slice(from: a, to: b)` (returns an optional). `push` has type `or Full`:
it fails with the built-in error `Full` (single value `Full`) when the
collection is full. `pop` returns `T?`.

`filled(v)` is an `Array` with every element `v`; its type is the expected
type: `var slots: Array[U16, 8192] = filled(0)`.

`embed("pages/index.html")` is a `View[U8]` of the bytes of a file, which are
put in the program when it is compiled: nothing is read when it runs, and its
length is known to proofs. The path is a literal, relative to the project's
root, and leads to nothing outside it; a file may have 16 MiB. As any view, it
is an argument, or what a `for` goes through, and is not stored.

On a `List`, `pop` takes the last element, so a `List` is also the stack. A
`Queue` is a ring with only `.len`, `.cap`, `push` and `pop` (which takes
the first element), written as a list literal, front first. It is not
indexed, sliced, iterated, compared or passed to foreign code.

On text, `t[i]` reads one byte as a `U8`, with the same proof of `i` as any
index. Text is never an indexed place, since writing a byte could break its
UTF-8.

`t.append(s)` on a text place and `xs.append(s)` on a `List` or `Bytes`
place (`s` a list, array or slice of the same element type, possibly of `xs`
itself, or a text for `Bytes`) have type `or Full` and are all or nothing: a text is never cut
inside a UTF-8 sequence. On success `t.len == old(t.len) + s.len` is known;
on `Full`, `old(t.len) + s.len > t.cap`. Owned handles cannot be appended,
since append copies.

`xs.append_back(distance, count: n)` appends `n` elements copied from
`distance` elements before the end, in order: when `distance < n` the copy
reads what it has just written, so the last `distance` elements repeat
(`[1, 2, 3]` with `append_back(2, count: 4)` gives `[1, 2, 3, 2, 3, 2, 3]`).
This is an LZ77 match. `1 <= distance <= xs.len` and `0 <= n <=
18446744073709551615` (a `U64`) must be proven; it is all
or nothing, with `xs.len == old(xs.len) + n` on success. When the capacity
has room it is copied in fixed-size chunks with no branch on the length.

`xs.append_filled(value, count: n)` appends `n` elements that are each
`value`, all or nothing, with the same rule for `n` and for the length. It is
how a list gets its size at once, to be written by index afterwards.

`xs.truncate(n)` keeps the first `n` elements of a `List` and
drops the rest. `n <= xs.len` must be proven; afterwards `xs.len == n`.

The capacity of a slice `x[a..b]` is the largest value `b - a` can have given
the known facts. `x[a..]` has capacity `x.cap - a` at the smallest possible `a`.
So `buf[12..]` of a `Bytes[max 1412]` is a `Bytes[max 1400]`, and
`buf[start..start + len]` with `len <= 512` known is a `Bytes[max 512]`.

### 4.3.1 Growable lists

`List[T]` and `Bytes`, written with no `max`, are lists with no bound of
their own. Their elements are on the heap; everything else in the language
has a size known when it is compiled.

```
fn read_all(src: Bytes[max 4096], out: inout Bytes) -> or ReadError {
  out.append(src) else fail NoMemory
}

var lines: List[Line] = []
lines.push(line) else fail NoMemory
```

- A growable list starts empty: `[]` is its only literal. `push`, `append`,
  `append_back` and `append_filled` add to it and have type `or NoMemory`: they fail with
  the built-in error `NoMemory` when the allocator has nothing to give, when
  the program's lists would pass `heap_max` (section 2), or at 2,147,483,647
  elements. A failure changes nothing, and unlike `Full` it says nothing
  about the length.
- `xs.reserve(n)`, also `or NoMemory`, makes room for `n` elements more
  without filling it: the length stays, and what is past it cannot be read.
  A list that knows its size then grows in one step. `0 <= n <=
  18446744073709551615` must be proven.
- A `for x in xs` whose body changes `xs` is refused: a bounded list is
  copied first, and a growable one never is. Count over `0..xs.len`.
- Reading is as for a bounded list: `xs[i]` with `i < xs.len` proven,
  `xs.get(i)`, `xs.len`, `for x in xs`, slices, `pop`, `truncate`, `==`
  with another list of the same elements, growable or bounded. There is no
  `xs.cap`.
- It has one owner. A binding, an assignment, a `sink` argument and a
  `return` move it; `let` and `inout` parameters lend it. `copy(xs)` is
  refused (a copy needs memory): append it to another list. Its memory is
  freed when its owner goes out of scope; emptying it keeps the memory.
- It can only be a local, a parameter or a result. A bounded list and a
  growable one do not convert; `append` copies between them.
- Its elements are any type that could be the element of a bounded list.
- A local growable list takes 24 bytes of stack, whatever it holds.

The cost: running out of memory becomes an error path, an `append` may take
time in proportion to the list, and without `heap_max` there is no
worst-case memory. Bounded lists stay the default.

### 4.3.2 Views

`View[T]` is a parameter that reads the elements of whatever holds them: a
`List` of any capacity, a growable one, an `Array`, a slice, another view, a
list literal, and for `View[U8]` a `Text`. It is an address and a length;
nothing is copied.

```
fn find(whole: View[U8], part: View[U8]) -> Int in 0..=2147483647?

find(request[4..], part: "\r\n")
```

- It is read as a growable list is: `xs[i]` proven, `xs.len`, `for`, slices,
  `==`, and as the source of an `append`.
- It can only be a parameter, of a function that is neither foreign nor the
  function of a task. So it never outlives what it points to, and as an
  argument never overlaps an `inout` one (6.1), nothing changes under it.
- Taken `inout`, its elements can be changed where they are, and its length
  cannot: `xs[i] = v`, but no `push`, `truncate` or `xs = ys` (`C008`). The
  argument is a variable's list or array, or a part of one, `xs[2..9]`; not a
  text, whose bytes must stay UTF-8. After the call the caller knows the length
  it knew before, and of the elements what `ensures` says.

```
fn reverse[T](xs: inout View[T])

reverse(names)
reverse(names[1..4])
```

- A slice compared with `==`, or walked by a `for` whose body does not
  change the list, is read in place in the same way.

### 4.4 Records, enums, optionals

```
type Header {
  version: Int in 0..=3
  seq:     U16
}

enum LogLevel { Debug, Info, Warn, Error }

enum Shape {
  Circle(F32)
  Rect(F32, F32)
}
```

- Construction: `Header { version: 2, seq: s }`. A field whose value is a
  variable of the same name may be written alone: `Header { version, seq }`.
- `T?` is an optional `T`. Its values are `some(v)` and `none`.
- A record of one field keeps two units apart: `type Meters { raw: F32 }`. It
  costs what its field costs.
- `==` and `!=` are defined for scalars, `Text`, row IDs, enums, errors,
  optionals and records, comparing by value. They are not defined for floats
  inside records, or row views. Between bytes and a `Text` they compare its
  bytes: `head == "GIF89a"`, where `head` is a list, an array or a view of
  `U8`.
- `<` and the rest order integers, floats, and `Text` by its bytes, which is the
  order of its code points.
- A type from another module is written with the module's last path segment:
  `graph.TaskId`.
- A record or an enum cannot contain itself by value, through its fields,
  payloads, lists or optionals (`type Node { kids: List[Node, max 3] }` is
  an error): it would have no size.

### 4.5 Errors and results

```
error RecvError { Short, BadVersion, UnknownSession, BufferFull }
```

An `error` is an enum whose values can be used with `fail`. `T or E` is the type
of an expression that yields a `T` or fails with an `E`. `or E` alone, with no
`T`, is the type of an operation that yields nothing or fails with an `E`.
See section 8.

`Stale` is a built-in error type with the single value `Stale`.

`T? or E` is not a valid type. Use an error variant for the missing case.

### 4.6 Type inference

Local `let` bindings infer their type. Function parameters, return types,
record fields and table columns are always written. A literal takes the type
its context expects. Inside arithmetic or a comparison an integer literal is
the one-value range of its value, so `x + 1` has the range of `x` moved up by
one. An expression of float literals alone (`8.0 + 64.0`, `-(1.0 / 3.0)`)
takes the float type its context expects, `F64` when none does. A `let` or `var` whose value is an integer expression made only of
literals, as in `let k = 5`, is an error: write `let k: U8 = 5`.

A constant (`const NAME: T = value`) is an integer expression of literals
and other integer constants, a float, `Bool` or text literal, a record
literal of `T` giving every field such a value, or a list literal giving an
`Array` as many such values as it holds; records and arrays may be nested:

```
const BODY: Face = Face { size: 14.0, line: 20.0, weight: 400 }
const HEX: Array[U8, 4] = [0x30, 0x31, 0x32, 0x33]
```

The solver knows a constant's value, a record constant's fields included. Of
an array constant it knows the length, and of an element only its type. A
growable or bounded list cannot be a constant (`C016`): its length changes.

A bare variant name is looked up in the enum the context expects before
anything else, so `e == Full` compares with the variant `Full` of the error
`Full`.

A `var` infers its type from an initialiser that has a declared type (a
parameter, field, column or constant) or is arithmetic on a `Wrap` or a
`Count`, which gives that type again. Otherwise it must be annotated. For an
integer `var`, the declared range is its invariant: every assignment must be
proven to stay inside it.

```
var at: Int in 0..=4096 = 0
while at < buf.len {       // fact: at < buf.len <= 4096
  at = at + 1              // accepted: at + 1 <= 4096 is proven
}
```

Where no such bound is available, pass the problem on with
`narrow(at + 1) else fail TooLong`, or, for a value that only counts up,
declare it a `Count` (4.1.1).

---

## 5. Integer arithmetic and facts

The type of `a + b`, `a - b` and `a * b` is the exact range of possible results,
computed from the ranges of the operands. If that range does not fit in `I64` or
`U64`, what is known at that point has to bound the value: when the checker
proves it inside `I64` or `U64`, the type is the range cut to that. Otherwise
the expression is a compile error (C013).

```
fn cube(x: U64) -> U64 {
  if x > 1000 { return 0 }
  return x * x * x     // x * x alone has a range of 128 bits; the test bounds it
}
```

```
let a: U8 = 200
let b: U8 = 100
let c = a + b          // type: Int in 0..=510
let d: U8 = a + b      // compile error: range 0..=510 does not fit U8
```

`/` and `%` require the divisor's range to exclude zero. `/` rounds toward
zero and `a % b` has the sign of `a`, so `-7 / 2 == -3` and `-7 % 2 == -1`.

To go to a narrower range there is one form: `narrow(x)`, of type
`T or OutOfRange` (a built-in error with one value) for the expected integer
type `T`. `x` is computed exactly, up to 127 bits, so `narrow(a + b)`,
`narrow(a - b)` and `narrow(a * b)` are the checked operations:
`let sum: I64 = narrow(total + x) else fail Overflow`. Wrapping is a type
(`Wrap[T]`, 4.1.1), and no operator clamps.

A fallback, `narrow(x) else 0` or a match that maps `OutOfRange` to a value,
is rejected unless the conversion is proven to succeed. Where an
out-of-range value has a meaning, say so before converting
(`if x > 255 { return none }`, `clamp(x, lo: 0, hi: 255)`); the solver then
proves the conversion.

Bit operations `& | ^ << >>` are defined on unsigned values. Operands of
different widths are widened to the larger. A shift amount must be proven
below the width for `>>`, and below 64 for `<<`. Outside `Wrap` (4.1.1), `<<`
is exact like `*`: its range is the operand's range times 2^k, and it must
fit as any product must. Result ranges:

| Expression | Range |
|---|---|
| `x & m` | `0..=min(upper(x), upper(m))` |
| `x >> k`, constant `k` | the range of `x`, shifted right by `k` |
| `x \| y`, `x ^ y` | `0..=2^b - 1`, `b` the bit length of the larger upper bound |
| `x << k` | `lower(x) * 2^lower(k)..=upper(x) * 2^upper(k)` |

So for `n: Int in 0..=512`, `n >> 8` is `Int in 0..=2` and `n & 0xFF` is
`Int in 0..=255`, and both can be stored in a `U8` directly.

`&`, `|` and `^` may not be mixed with a comparison without parentheses:
`c & 1 == 1` is a compile error, and `(c & 1) == 1` is required.

### 5.1 Facts

The compiler tracks facts established by control flow and uses them to narrow
ranges and discharge proof obligations.

```
if buf.len < 12 { fail Short }
// from here: buf.len >= 12
let v = buf[0]          // accepted: 0 < buf.len is known
```

Facts come from `if` and `while` conditions, `match` arms, `requires` clauses of
the enclosing function, `ensures` clauses of called functions, and the declared
ranges of values.

Facts are not limited to one variable. The checker reasons over linear
relations between integer variables and lengths: comparisons and equalities
whose sides are sums of variables, `.len` values and constants, each multiplied
by a constant.

```
if buf.len - at < 3 { fail Truncated }
// from here: at + 3 <= buf.len
let kind = buf[at]                        // needs at < buf.len
let len: U16 = read_be(buf, at: at + 1)  // needs at + 3 <= buf.len

if level < cost { return false }
let left = level - cost                   // type: Int in 0..=upper(level)
```

Products and quotients of two variables are reasoned about exactly too, but
the solver may not settle them. A proof is given 20 million of the solver's
steps, some 5 seconds, and one with products or quotients of two variables 4
million; when they run out the error says that the solver gave up. The limit is
in steps, so that a program is accepted or not alike on a slow machine and a fast
one; a minute on the clock stops a solver that hangs. Bit
operations other than masks with a constant are outside this reasoning; only
their ranges are known, and these bounds: `a & b` is at most either side,
`a | b` at least either, and `a | b` and `a ^ b` at most `a + b`. Of `a % b`
the solver knows that it is smaller than `b`, signs aside, and has the sign
of `a`.

Facts survive loops. At a loop head the compiler knows the facts the loop
cannot change, the declared ranges of what it does change, and inferred
invariants: linear relations true on entry and kept by every iteration.
The candidates are bounds against the entry value (`i >= i0`), between two
quantities (`at <= buf.len`), on a difference (`n - k <= n0`), on a constant
gap (`p + 9 <= buf.len`, constants from the loop's literals up to 64), and
on a rate (`s - s0 <= 255 * k`); a quantity is an integer variable, a
length, a table's size, or the iterations of a `for` so far. An invariant
outside these forms is not found: add a check inside the loop.

```
var n: Int in 0..=256 = 0
for x in xs {
  if x == 0 { n = n + 1 }   // accepted: n <= iterations so far < xs.len
}
// from here: n <= xs.len
```

Facts survive writes to other parts of a value. Writing one field keeps what
is known about the other fields; writing one element (`buf[i] = v`, a `write_`
function, `push` on a field) keeps the length and every other element, and
the element written is known to equal the value stored.

```
requires p.data.len == 16
p.data[0] = 1
p.kind = 3
// from here: p.data.len == 16, p.data[0] == 1, p.kind == 3
```

When an obligation cannot be proven, the error names the
missing fact. The fix is to add a check, not an annotation: there is no way to
assert a fact without checking it.

---

## 6. Values, bindings and parameters

All types have value semantics. There are no references or pointers in the
language. Nothing can hold a reference to another value.

- `let x = e` binds an immutable value. `var x = e` binds a mutable one.
- A variable must be initialised before use on every path. `var x: T` with no
  initialiser declares an uninitialised variable; passing it to a `set`
  parameter initialises it.
- The value of an expression used as a statement must not be silently dropped.
  If the expression has a value, write `let _ = e` to discard it.
- Scalars, enums without payload and row IDs are copied freely. Other values are
  moved when passed to a `sink` parameter or assigned; `copy(x)` makes an
  explicit copy.

### 6.1 Parameter conventions

The convention is written before the type. `let` is the default and is omitted.

| Convention | The callee may | The caller's value afterwards |
|---|---|---|
| `let` | read | unchanged |
| `inout` | read and modify | modified |
| `sink` | take ownership | no longer usable |
| `set` | initialise | initialised |

```
fn fill(buf: set Bytes[max 64], with value: U8)
fn bump(counter: inout U32)
fn store(packet: sink Packet)
```

Two arguments of one call may not overlap if either is `inout` or `set`, and a
slice given to a `View` overlaps what it is a part of. Two fields of one record
do not: `mix(s.hash, block: s.block)`. Nor may an argument be part of a state or
a row that the function called `writes`, or an `inout` one of a state it `reads`
(`C003`): pass `copy(...)`. So what a function is given to read does not change
while it runs.

After a call, the checker forgets what it knew of an `inout` argument, save
what the callee's `ensures` say. One exception needs no `ensures`: a list or
text whose length the callee's body cannot change (no `push`, `pop`,
`append`, no assignment of the whole, and passed on only to `read_` and
`write_` functions) keeps its length.

### 6.1.1 Order

An expression runs from left to right. What one part of it reads, a later part
may not change (`C035`): in `xs[i + bump(i)]`, where `bump` takes `i` as
`inout`, a reader has to work out which `i` is meant. Name the first value:

```
let at = i
let step = bump(i)
return xs[at + step]
```

The same holds for the arguments of a call, the bounds of a range, the elements
of a literal and the index in the target of an assignment, and for a state or a
table that a called function writes. Calls that each change the same
variable may stand side by side (`next(r)? * 256 + next(r)?`), a call may change
another field than the one read (`w.way + rand(w.rng)`), and an
`inout` argument that is a variable or a field is the one the other arguments
leave (`add(p, node: add(p, node: leaf)?)?`). So is the list or the text that a
method is called on: in `xs.push(take(xs))`, where `take` empties `xs`, the
element is pushed onto the empty list.

To give a list away changes it too: `take(xs.len, xs)`, where `take` has `xs` as `sink`,
needs a `let` for the length. And what finds a place may not change what it is a place
of: in `xs[f(xs)] = 1`, `clear(xs[0..f(xs)])` and `set_to(xs[f(xs)])`, `f` only reads `xs`.

`x += e`, `x -= e` and `x *= e` read their target and write it, so finding the target
may change nothing: `xs[bump(i)] *= 2` is `C035` too.

### 6.2 Argument labels

The first argument of a call is positional. Every later argument is written
`name: value`, where `name` is the parameter name. The functions of the
standard library (section 17) are the exception: their later arguments may
be written with or without their label, as in `min(l, r)` and
`read_be(buf, at: 2)`. A channel's `recv` and a task's `join` take a single
argument, the deadline, written `within: ms` (13.2, 13.4). If a parameter declares a
label (`with value: U8` above), the label is used in place of the name. A label
may be omitted when the argument is a variable with the same name.

```
read_be(buf, at: 2)
fill(scratch, with: 0)
```

---

## 7. Functions

```
fn name(params) -> ReturnType
  requires <bool expression>
  ensures  <bool expression>
  reads    <tables>
  writes   <tables>
  recurses max N else <ErrorVariant>
{
  body
}
```

Clauses are optional and appear in that order. A function with no return type
returns nothing and cannot fail. A function that returns nothing but can fail
is written `-> or E`; it ends with a bare `return` or by reaching the end of its
body.

### 7.1 Where signatures and clauses live

- A **public** function has its signature and clauses in the `.api.blz`, and its
  signature and body in the `.blz`. The `.blz` repeats only the first line (name,
  parameters, return type). The two must be identical. Clauses are not repeated.
- A **private** function exists only in the `.blz`, with its clauses; it may leave out
  `reads` and `writes`, which the compiler then finds (7.3).

### 7.2 Contracts

- `requires` is an obligation on every caller, proven at each call site from the
  facts available there. A call whose precondition cannot be proven is a compile
  error.
- `ensures` is an obligation on the body, proven at each `return`. `result`
  names the returned value. `old(e)` is the value of `e` at entry.
- A clause the compiler cannot prove is rejected even if it is true. Restructure
  the code so a check establishes it.

A clause is a Bool expression over the parameters, `result`, constants and
tables named in `reads` or `writes`. Besides arithmetic, comparisons and
`&&` `||` `!`, it may use:

| Form | Meaning |
|---|---|
| `xs[i]`, `xs.len`, `r.field`, `result.field` | elements, lengths and fields |
| `min(a, b)`, `max(a, b)`, `abs(a)` | as in expressions |
| `f(args)` for a pure function `f` | the value `f` returns; the call is not run |
| `x < 0.5`, `-x`, `abs(x)`, `min(x, y)`, `max(x, y)` of floats | as in expressions; a comparison with a NaN is false. `+ - * /` of floats are not reasoned about, so a clause has none |
| `x == none`, `x != none`, `x else d` | an optional; it cannot be compared or computed with otherwise |
| `x == none \|\| x.field <= n`, the same with `x.len` | a part of what an optional holds; of `none` nothing is known, so the test comes first |
| `a / 8`, `a % 8` | by a constant above 0 |
| `t.len` | the number of rows in table `t` |
| `live(id)` | the row `id` exists in its table |
| `old(e)` | `e` at entry; `live` is not allowed inside |

Calls to a pure function are matched by name and arguments: two calls with
equal arguments give equal values, and a call's value is in its return
type's range. Nothing else is known of the body, so `ensures result ==
helper(x)` is proven by returning `helper(x)`, not by repeating its body.
A function is not pure when something besides its arguments may decide what it
gives, in it or in one it calls:

| It | What may decide |
|---|---|
| starts a task, makes a channel or has a `select` | a deadline, or whether there is room for one more |
| has a growable list | the memory that the rest of the program holds: the same `push` is `NoMemory` at one call and not at the next |
| has a float | C++, which may compute one call as it compiles and another as it runs, with another NaN or one rounding less |
| calls a C function | what the library keeps between calls |

The rest cannot: tables, states and channels in a state are named in its clauses,
which a caller repeats, and files, sockets, the environment and the clock need a
capability, in a test too. A `parallel for` gives the same answer on any number of
threads, with none to help as well (9.1). A call past the depth of `recurses` fails,
and a function that fails is not pure.

### 7.3 Effects

- `reads` and `writes` list the tables a function may access (section 10).
  `writes` implies `reads`.
- A function's clauses must cover what every function it calls touches.
- A public function says all it touches. A private one, or `main`, that has neither
  `reads` nor `writes` touches what its body and the functions it calls do, and the
  compiler finds what that is. With one of the two it is held to them, as a public one
  is. An error about a function that says nothing names the calls that lead there:

```
C020 this call to step, through step -> move, writes score, which tick does not
     declare (expected writes score)
```

- In a private function that says nothing, a name that it binds anywhere is that
  variable in all of it, so a state of the same name is not found there (`C020`): give
  the variable another name.
- Anything outside the program (environment, files, network, clock, output) is
  reachable only through a capability value passed as a parameter (section 12).
- A function that touches no table and no state and has no capability parameters is pure, but for
  what 7.2 lists.
- A table or state of another module is named in a clause with the module's
  last path segment: `writes graph.tasks`.

### 7.4 Generic functions

```
fn sort_by[T](xs: inout View[T], before: fn(T, T) -> Bool)

fn earlier(a: Job, b: Job) -> Bool {
  return a.at < b.at
}

sort_by(jobs, before: earlier)
```

A name in brackets after the function's is a **type parameter**: it stands for
any type, the same one wherever the declaration or the body writes it. A
parameter of type `fn(A, B) -> R` takes a **function**, named by itself at the
call. A function with either is generic.

- The body is checked once, for every type at the same time (`C011`, `C034`).
  A `T` can be bound, copied, moved, stored, returned and passed on; nothing
  else is known of it, not even `==`, but what its declaration asks for. The
  rest of what the body does with a `T`, it is given as a function.
- `[T: Ordered]` asks for something, and only a type that has it will do:

  | | The body may use | Has it |
  |---|---|---|
  | `Equal` | `==`, `!=` | what `==` compares (4.4) |
  | `Ordered` | those, `<`, `<=`, `>`, `>=` | integers but `Wrap`, floats, `Text` |
  | `Number` | those, `+`, `-`, `*`, `/`, integer literals | integers but `Wrap`, floats |
  | `Key` | `==`, `!=`, `hash_of` (17.1) | what holds no float, queue or channel |
  | `Error` | `or E`, `?` | error types |

  `[T: Key + Ordered]` asks for both. That a sum fits its type is proven for each
  type the function is called with.
- `[max N]` is a capacity: `fn first[T, max N](xs: List[T, max N])`. In the body
  `N` is a constant. The body is checked with a capacity picked for it, 61 for the
  first, and proven again for each that is used.
- A call does not write the types. They are found in the arguments, in order:
  the first whose type holds `T` says what it is; then in the type the result is
  given for; then in the functions passed. A literal has no type of its own and
  says nothing, nor does a bare variant of another module (`C034` when nothing
  else does).
- A function can be written where it is passed: `fn(a, b) -> a.at < b.at`, or
  `fn(x) { ... }` with statements that end in `return`. Its parameters have the
  types the call gives them. It may read the variables around it, as if they were
  passed to it, and not change them: so none may be a row, a capability or a
  task, nor overlap an argument the call changes (6.1), and what was proven of
  them outside is not known inside. It may not name a table or a state.
- Each set of types and functions a program uses makes a copy of the function,
  checked and compiled as if written by hand for them: a call of a function
  parameter is a direct call. An error only a copy has says which it is in.
- `T` is a value that can be copied and kept: not a growable list, a `View`, a
  capability, a task or an owned handle.
- A function that is passed has no effects and no `requires`, does not recurse,
  and reads its arguments. It fails with an error when the type says so,
  `fn(T) -> U or E`, and only then. It may be generic, when it takes no function
  itself. It may take a wider range of integers than the type asks for, and give
  a narrower one. Its arguments are not labelled in the body, since the type
  names none.
- `fn(A) -> R` is only the whole type of a parameter: a function is not a value,
  and cannot be stored or returned.
- A generic function calls itself only with its own types and functions, and
  as any other with `recurses`. `go` does not start one, nor stand in one.
- A contract declares none, and the C API of a library leaves them out.

### 7.5 Generic types

```
type Pair[A, B] {
  first:  A
  second: B
}

enum Found[T] {
  At(T, U32)
  Nowhere
}

fn swap[A, B](p: Pair[A, B]) -> Pair[B, A] {
  return Pair { first: copy(p.second), second: copy(p.first) }
}

let empty: Found[U8] = Nowhere
```

A record or an enum can have type parameters, written after its name, with what
they must have and capacities as a function's (7.4): `type Ring[T, max N]`. As a
type it is always written with what they are: `Pair[U8, Bool]`,
`shop.Pair[U8, Bool]`, `Ring[U8, max 16]`.

- `Pair[U8, Bool]` is a record like one written by hand: laid out, compared,
  copied and proven as such. The same arguments give the same type wherever
  they are written, and others a different one: a `Pair[U8, U8]` is not a
  `Pair[U32, U32]`.
- A literal or a variant is written without them. Its type is the one expected
  there or else what the values in it say, as the arguments of a call do (7.4):
  `Pair { first: n, second: t }`, `At(word, 4)`. When neither says it, declare
  the type (`C034`): `let p: Pair[U8, U8] = Pair { first: 1, second: 2 }`.
- A parameter stands for what one of a function does: a value that can be
  copied and kept. A field or a variant must hold it (`C034`).
- It cannot contain itself by value, as no type can (4.4), nor one of a larger
  type each time. A tree is a list of nodes that name each other by index:
  `type Tree[T] { nodes: List[Node[T], max 64] }`.
- An error is not generic, nor is a table's row or a type of a contract. The C
  API of a library leaves out the functions that take or return one.

---

## 8. Failure

There is one mechanism, applied to two kinds of type.

- `T or E` is a *result*. It is not a value: it cannot be bound, stored or
  passed. It must be handled where it appears.
- `T?` is an *optional*. It is an ordinary value: it can be bound, stored in a
  field or column, passed and returned. It must be handled at the point where
  a plain `T` is needed.

```
let prev = e.prev                    // prev: EntryId?  — no handling needed
ov.head = prev                       // storing an optional
let p = prev else fail Corrupt       // p: EntryId      — handled here
```

Handling takes one of these forms:

```
let a = f(x) else fail Short             // fail with a different error
let e = f(x) else |err| fail Io(err)     // bind the error (T or E only)
let g = f(x)?                            // propagate the same error unchanged
let b = f(x) else |err| return code(err) // leave the function, having looked at it
let d = f(x) else |err| default_for(err) // a value of type T, chosen from the error
let n = q.pop() else 0                   // an optional: none is a value, not a failure
let c = q.pop() else continue            // or break, or return
```

- The `else` branch must either produce a `T` or leave the current path with
  `fail`, `return`, `break` or `continue`.
- `?` is allowed only when the enclosing function's error type is exactly `E`.
  After a call it belongs to that call, anywhere in an expression:
  `10 * digit(c)? + n`. An `else` ends a whole expression, unless it is in
  parentheses.
- `fail V` ends the function with error `V`, which must belong to the function's
  declared error type.
- **A failure cannot be discarded** (`V010`, in tests too). An `else` on a
  result that does not `fail` binds the error (`else |e| ...`), and on some
  path the error is used (in a value given, returned or stored) or the
  branch acts (calls a function as a statement, runs an `expect`, or writes
  to anything but a local). To read a state, a table or the clock is not to
  act. Testing it alone does not count: a `match e`
  whose every variant only gives a value or leaves is a fallback written
  longer. `else |e| match e { OutOfRange -> 0 }` is `else 0`;
  `else |e| match e { Absent -> 80, Invalid -> fail BadPort }` is a
  decision. An `else` proven never taken
  is allowed. Operations whose "failure" would only say the wanted state
  already holds have no failure: `t.drop(id)` (10.1), `net.drop(s)` (12.1).
- An unhandled result is a compile error. Handling an expression that is neither
  a result nor an optional is also a compile error.

**Forwarding.** `return e` needs no handling when the type of `e` is exactly the
function's return type, including its optional or error part. The caller
receives the result unchanged. This includes a unit result: in a function
`-> or E`, `return f(x)` forwards `f`'s `or E`. The function's `ensures`
are proven for the success case of a forwarded result, with what the
callee's contract says about it.

```
fn add(value: I32) -> NodeId or Full {
  return nodes.insert(Node { value })    // NodeId or Full forwarded unchanged
}
```

A fallible expression can also be tested without leaving:

```
if q.pop() is some(v) { use(v) }
while todo.pop() is some(id) { ... }
```

### 8.1 Cleanup

Owned foreign values (section 14) are released automatically at the end of
their owner's scope. For anything else that must be undone on every path, one
function holds it and another uses it:

```
fn answer(c: Conn, net: Net) -> or NetError {
  exchange(c, net) else |e| {   // may fail anywhere inside
    net.drop(c)
    fail e
  }
  net.drop(c)
}
```

---

## 9. Control flow

```
if cond { ... } else if other { ... } else { ... }     // also an expression

match value {
  Circle(r)  -> area_circle(r)
  Rect(w, h) -> w * h
}

for i in 0..n { ... }
for x in list { ... }
while cond { ... }
```

- `match` must be exhaustive. Arms are `pattern -> expression` or
  `pattern -> { block }`. Patterns: variants with bindings, literals, ranges
  `a..=b`, `some(x)`, `none`, and `_`.
- `for` over a range or a bounded collection always terminates. `while` may not.
- `for x in xs` walks `xs` as it was when the loop started: the body may
  change `xs` (assign it, push to it, write into it), and the change is seen
  after the loop, never by the loop itself.
- `break` and `continue` apply to the innermost loop.
- The value of a block is its last expression. An `if` used as an expression
  needs an `else`, and both blocks must end in an expression or leave the path.

### 9.1 `parallel for`

A loop over lists cut into parts, which may be worked on at the same time:

```
parallel for part in split(world.x[0..n], world.dx[0..n], size: 1024) {
  move(part.x, dx: part.dx, speed: world.speed)
}

var sum = 0.0
parallel for part in split(xs, size: 4096) {
  total(part.xs)
} in order |mine| {
  sum = sum + mine
}
```

Its answer never depends on the number of processors, nor on which part ends
first. The size of a part is written in the program, and no part sees what
another does.

**Who runs it.** The thread that has the loop works on its parts, and so do the
threads that light tasks run on (13.1), of which a program has one set for both.
The first loop or the first `go light` starts them, and they sleep when there is
nothing to do. A program with neither has none. When they cannot be started, the
thread of the loop does all the work. As many threads work on a loop as the
machine has cores, that of the loop included. The environment variable
`BLAISE_WORKERS` sets another number, for light tasks too: with 1, the parts run
one after the other, and give the same answer. With `os = "none"` (14.2) they
always do.

**With light tasks.** Between two parts, a thread that helps runs the light tasks
that are ready. So one waits behind a part, not behind a loop: parts of
less than a millisecond keep that short. The thread that has the loop works on
that loop only, until it ends. A light task may hold a `parallel for`: it keeps its
thread as a long calculation does, for its own parts and then until the last
part that another thread took has ended. Other tasks run on the other threads
meanwhile.

**When it is worth it.** Waking the threads takes 4 to 20 microseconds, and a part
costs about 0.1 more. A loop that takes less than about 20 microseconds in all is
slower with it, and so is one whose parts take less than about 1 each. For a
body of one multiplication, that is parts of 16,384 numbers and not of 1,024
([measured](docs/benchmarks.md)).

**What is split.** `split` takes lists or arrays, or one range, and `size`, the
length of every part but the last, which may be shorter.

- The lists are cut at the same places, so they are proven to have one length
  (`V002`). `size` is proven to be 1 or more (`V003`).
- A list has a name: a variable, a parameter, a field of a state, or a slice of
  one (`xs[0..n]`). One that the body changes may be changed there, and is given
  once (`C003`).
- With nothing to split, no part runs.

**What a part is.** `part` is not a value: it cannot be stored or passed. It has

| Written | What it is |
|---|---|
| `part.x` | its piece of the list `world.x` or `x`, a `View`, `inout` when the body changes it |
| `part.at`, `part.end` | where it starts and ends in the whole: `part.at < part.end` |
| `part.number` | 0 for the first part, 1 for the next |

A list goes by its last name. A name before it gives another, which two lists
with the same last name need: `split(now.x, next: later.x, size: 1024)`.
A part of a range has no list. It is how a loop reads whole lists: they are not
split, so every part sees all of them.

**The second block.** `in order |v|` is optional. The value of the first block
is then its last expression, a value of its own and not a view. The second block
runs once for each part, one at a time, in the order of the parts, on the thread
of the loop, with that value as `v`. It is ordinary code of the function: it changes the function's
variables and states, and may fail. It may run while later parts are still
worked on.

**When a block fails.** `fail` and `?` are allowed in both blocks, and end the
function once every part has ended.

- The first block of every part runs to its end, whatever fails. So the lists
  that are split are changed by every part, the later ones too.
- The failure given is the first in the order of the parts, not the first in
  time.
- The second block has run for every part before that one, and for none after
  it. When the second block itself fails, it is not run again: the first blocks
  of the later parts still run, and what they give is dropped.

So the variables and states are left as an ordinary loop would leave them. The
split lists are not: an ordinary loop would have stopped.

**What the blocks may not do.** Each is an error (`C037`) that names the variable
or state, and the path of calls when a function does it:

| | First block | Second block |
|---|---|---|
| Change a variable, a state or a table from outside | no, only its own part | yes, unless the first block reads it |
| Use a list that is split, but for its part | no | no |
| Wait: `recv`, `send`, `join`, `select` | no | no |
| Start a task | no | no |
| `return`, `break` or `continue` of the loop | no | no |
| Use a channel without waiting: `take`, `close`, `chan()` | no | yes |
| Make or grow a growable list | no | yes |
| Use a capability: print, read the clock, a file | no | yes |
| Call a C library | only one of `std` that keeps no state | yes |
| `fail` or `expect` of a test | no | yes |

```
C037 the second block writes state world.world, through world.note -> world.keep,
     and the first reads it, through world.look -> world.see (line 179): later
     parts still run, and would see the change or not
```

The rule on what the second block changes goes by field for what the blocks name
themselves, and by whole state across a call, as effects do (7.3).

A growable list is refused in the first block because `heap_max` is for the whole
program: several parts could pass it where one at a time would not. A list with
a `max` serves.

**Inside another.** The first block may hold a `parallel for`, itself or in a
function it calls. The inner loop runs on the thread of its part, with the same
parts in the same order.

**Memory.** Only so many values wait for the second block, and no part starts
before there is room for its own: as many as fit in 4 KiB, each with 8 bytes
beside it, but 32 at least and 256 at most. They are in the frame of
the function and count against `stack_max` (section 11), whatever the length of
the lists.

---

## 10. Tables

Program state lives in tables: fixed-capacity collections of rows, stored
column by column.

```
table sessions: Session[max 64] {
  ssrc:     U32
  next_seq: U16
  lost:     U32
}
```

This declares the table `sessions`, the row type `Session`, and the ID type
`SessionId`. An ID is a small value (slot index plus generation) that can be
copied and stored in other tables. It can only be used with its own table. No
other type of the module, nor another table, has either name (C016).

- A table that appears in a public signature or effect clause is declared in the
  `.api.blz`. Other tables are declared in the `.blz`.
- The `.api.blz` may declare only the name, row type and capacity, as
  `table tasks: Task[max 128]`, and leave the columns to the `.blz`, which repeats
  the line with its `{ ... }` body. Use this when the columns are an
  implementation detail.
- Only functions of the declaring module may access a table. Other modules see
  its name in effect clauses and may hold its IDs.

### 10.1 Row operations

| Operation | Type | Fails when |
|---|---|---|
| `t.insert(Row { ... })` | `RowId or Full` | the table is full |
| `t.get(id)` | read-only row view, optional | the ID is stale |
| `t.edit(id)` | mutable row view, optional | the ID is stale |
| `t.at(id)` | read-only row view | never; the ID must be proven live |
| `t.edit_at(id)` | mutable row view | never; the ID must be proven live |
| `t.remove(id)` | `or Stale` | the ID is stale |
| `t.drop(id)` | nothing | never: it removes the row if it is there, and the ID is stale afterwards |
| `t.find(predicate)` | `RowId?` | no row matches |
| `t.len`, `t.cap` | integers | never |

An ID is stale when its row was removed, even if the slot has been reused.

An ID is *proven live* from the point where it was returned by `insert` or
`find`, bound by `for id, row in t`, or successfully used with `get` or `edit`,
until the next `remove` or `remove_where` on that table or the next call to a
function that `writes` it. `at` and `edit_at` are to `get` and `edit` what
`x[i]` is to `x.get(i)`.

The optional returned by `get` and `edit` holds a view, so it must be handled
in the same statement.

A row view is a projection, not a value: it cannot be returned, stored or passed
to a `sink` parameter, and it ends at its last use. While an `edit` view of a
table is live, that table cannot be accessed in any other way. While a `get`
view is live, the table cannot be written. Calling a function whose effect
clauses do not include that table is allowed while a view is live. A use ends with the
last part of its expression: in `row.n + f()` and `row.xs[f()] = 1`, `f` may not write
the table of `row`.

### 10.2 Predicates and bulk operations

Inside a table operation, `.name` refers to a column of the current row.

```
let sid   = sessions.find(.ssrc == ssrc) else fail UnknownSession
let gone  = packets.remove_where(.seq < oldest)        // Int in 0..=cap
for p in packets { ... }                               // read-only views
for p in edit packets { ... }                          // mutable views
for id, p in packets { ... }                           // id: PacketId, proven live
```

The condition of `find` and `remove_where` is asked for each row, so it may only read
(`C035`): it changes no variable, state or table, moves nothing, uses no capability and
no channel, starts no task, does not wait and does not leave the function or a loop.
That of `remove_where` does not read its own table either, but for the row before it:
rows go while it is asked.

Rows are counted with a loop. `min` gives the count its bound where that matters:

```
var late: Count = 0
for p in packets { if p.arrived_us < cutoff { late = late + 1 } }
return min(late, packets.len)
```

`find` returns the matching row with the lowest slot index. `remove_where` and
`for` visit rows in slot order. A table may not be inserted into or removed from
inside a `for` over it.

### 10.3 State

A module-level single record is declared with `state`. It always exists, so
access never fails.

```
state order: Order = Order { head: none, tail: none }
```

Fields are read and assigned as `order.head`. `state` follows the same rules as
a table for `.api.blz` placement, module privacy and `reads` / `writes` clauses.
Every test starts with each state at its initial value.
The states get theirs one after the other, before the program starts, so an initial
value may call a function, but reads and writes no state and no table (`C020`), there or
in what it calls.

A state may also be a channel (13.4), and its value is then `chan()`:

```
state orders: Chan[Order, max 64] = chan()
```

It is there before the program starts, so making it does not fail: as many as
the states need are within `chan_max`. It stays the channel it is, so a function
that sends or receives `reads` it. Any task may, as with every channel.

What the checker knows of a state it keeps as it does for a variable, so a
test on a field proves the access after it (`if at >= log.bytes.len { fail
Outside }`, then `log.bytes[at]`). It is forgotten where the state may have
changed: after a call to a function that `writes` it, and at the head of a
loop whose body or condition assigns it, changes it through a method, passes
it to a `set` or `inout` parameter, or makes such a call.

---

## 11. Recursion and the stack

A function may call itself only if it declares a depth:

```
fn sum(id: NodeId) -> I64 or TreeError
  reads nodes
  recurses max 64 else TooDeep
```

A call that would exceed the depth fails with the named variant, which must
belong to the function's error type. Recursive calls are therefore fallible.
Mutual recursion between different functions is not allowed.

The compiler computes the maximum stack use from frame sizes and declared
depths and rejects what exceeds `stack_max` (C023, naming the deepest
path), from `main`, from each public function of a library, and from each
test. A frame counts variables and temporaries (call results, literals,
slices, widened copies) and the values that wait for the second block of a
`parallel for` (9.1); non-scalar parameters count as a pointer.
A function whose frame is 4 KiB or more is never inlined into its callers:
inlined side by side, the callees of one function would share its frame,
and the stack would hold all of them where the computation counts the
deepest.

That computation is an estimate from Blaise's types: the C++ compiler
decides the real frames (its temporaries, its inlining, its slot sharing,
the sanitizers' redzones). So `blaise build` and `blaise test` also check
the stack as compiled. The compiler writes each function's frame size
(`-fstack-usage`), and the build adds them up along the same calls, from
`main`, from each task and from each test. A path longer than `stack_max`
fails the build, naming its frames. Under the sanitizers of `blaise test`
the limit is eight times `stack_max`, since their frames are two to six
times larger. `main` and the tests run on the first thread, whose 8 MiB
(the system's on macOS and Linux, asked of the linker on Windows) keep
1 MiB for the frames no .su file shows, the runtime's, the C library's and
foreign code's: there a path takes 7 MiB at most.

A value too large for the stack belongs in a `state`. A literal or widened
copy of 64 KiB or more in a non-recursive function is built off the stack.

What the program is given at run time:

- Each task gets twice the limit its frames were
  checked against (`stack_max`, eight times it under the sanitizers) and
  1 MiB more, with a guard of the limit's size below it.
- A thread that runs light tasks and helps with a `parallel for` (9.1) gets as much. The blocks of a
  loop count in the frame of the function they are in, and what a part calls is
  what that function calls. So a part takes no more than the function, which
  the build holds to `stack_max` wherever the loop is.
- The first thread's stack is the system's (`ulimit -s`). Before `main`, a
  program checks that it holds its frames' limit (`stack_max`, at most
  7 MiB) and 256 KiB for the C library, and otherwise ends with exit code
  70 and a message naming both sizes. On Windows the executable asks for
  8 MiB.

---

## 12. Capabilities and the entry point

```
fn main(sys: System) -> Exit {
  ...
  return Exit.Success
}
```

`System` is created by the runtime and passed only to `main`. Its fields are the
only way to reach the outside world:

| Field | Type | Gives access to |
|---|---|---|
| `sys.env` | `Env` | environment variables |
| `sys.args` | `Args` | command-line arguments |
| `sys.clock` | `Clock` | time |
| `sys.net` | `Net` | sockets |
| `sys.fs` | `Fs` | files |
| `sys.stdout`, `sys.stderr` | `Out` | output streams (best effort, never fail) |

A function can use a capability only if it receives it as a parameter.
`FsRead` is the part of `Fs` that changes nothing: open a file to read it, look
through a folder, ask what is known of a file. An `Fs` is given where an `FsRead`
is taken, never the other way round, so a function that takes `FsRead` shows
that it writes no file.

Capabilities cannot be created, and cannot be stored: not in a record, a variant,
a table, a list, an array, an optional or a channel. So what a function can reach is
in its parameters, where a caller, a task (13.2) and a `parallel for` (9.1) read it.
`Fs` is
what `std.file` asks for to open a file, and `Net` what `std.udp` asks for
to bind a port (section 17.2). `Net` and `Clock` have the functions of
section 12.1.

`out.write_line(t)` and `out.write(t)` print text, or bytes as they are (a
list, an array or a view of `U8`); a line is flushed when
it is written, so a pipe or a log sees it then. A `write_line` is whole:
the line of one thread or task is never cut by another's.

`env.parse(name)` reads a variable and parses it into the type its context
expects (an integer range, an enum by variant name, `Text[max N]`,
`Bool`). It has type `T or EnvError`, with
`error EnvError { Absent, Invalid }`. `Absent` means the variable is not set.
`Invalid` means its value is not, exactly and with nothing around it:

- for an integer range, an optional `-` and decimal digits, with the value in
  the range;
- for an enum, the name of one of its variants, with the same case;
- for `Bool`, `true` or `false`;
- for `Text[max N]`, at most `N` bytes of valid UTF-8.

### 12.1 TCP and the clock

`clock.millis()` is a `U64`: milliseconds on a clock that only goes forward.
Only the difference between two readings means something.

`Net` opens TCP sockets over IPv4. A `Listener` or `Conn` is a row ID into
the runtime's socket table (section 10): a plain value, copied, compared and
stored, stale once closed, so nothing dangles or closes twice. The table has
`net_max` slots (section 2): forgotten connections end in `Full`.

`accept`, `connect`, `read` and `write` wait until they can do something. Each has a
deadline, `within: ms`, from 0 to 3,600,000, as its last argument; a call without one
does not compile (`C003`). When it passes first the call fails with `Wait`, which is
not a fault: `within: 0` tries once.

```
error NetError { Wait, Closed, Full, Stale, Denied, InUse, Invalid, Failed }
```

| Function | Type | What it does |
|---|---|---|
| `net.listen(port)` | `Listener or NetError` | Listens on every address of the machine. Port 0 lets the system choose. `Denied`, `InUse`, `Full` |
| `net.listen(port, address: "127.0.0.1")` | `Listener or NetError` | Listens on that address of the machine only, an IPv4 address written in numbers: 127.0.0.1 is reached from this machine alone. `Invalid` for anything else |
| `net.port(l)` | `U16 or NetError` | The port `l` listens on |
| `net.accept(l, within: ms)` | `Conn or NetError` | The next connection to `l`. It waits for a free slot too: `Full` when none came in time, and then the connection goes on waiting |
| `net.connect(address, port, within: ms)` | `Conn or NetError` | Connects to an IPv4 address written in numbers (`"127.0.0.1"`). `Invalid` for anything else, a name included; `Closed` when it is refused; `Full`, at once, when the table is |
| `net.read(c, into: buf, within: ms)` | `Int in 0..=N or NetError` | Appends what has arrived to `buf`, a `Bytes[max N]` place, as much as there is room for, and gives the number of bytes: 0 only when `buf` is full. It waits for the first bytes, not until `buf` is full. `Closed` when the other side closed or was lost |
| `net.write(c, bytes, within: ms)` | `Int in 0..=N or NetError` | Waits until the system takes some of `bytes`, and gives how many, which may be fewer than all. `Closed` |
| `net.close(s)` | `or NetError` | Closes a `Listener` or a `Conn`. `Stale` when it was closed already. When the other side of a `Conn` is still sending, or has just sent something, what comes is read away for two seconds at most, so that what was written last is not lost; the slot is in use until then, unless nothing more came and a new connection needs it |
| `net.drop(s)` | nothing | Closes a `Listener` or a `Conn` if it is open; it has no failure |

Every function that takes a `Listener` or a `Conn` fails with `Stale` for
one that was closed. `Failed` is anything the system reports that the other
variants do not name.

```
fn serve(net: Net, c: Conn) -> or NetError {
  var buf: Bytes[max 4096] = []
  while true {
    let _ = net.read(c, into: buf, within: 30000)?
    let sent = net.write(c, bytes: buf, within: 5000)?
    ...
  }
}
```

After `read` succeeds the checker knows `buf.len == old(buf.len) + n`, and
after `write`, `n <= bytes.len`. A slice (`buf[at..buf.len]`) is sent with
no copy. `examples/echo` is a whole server.

- Closing a socket ends the calls that wait for it, with `Stale`.
- One reads from a `Conn`, or accepts from a `Listener`, at a time, and one writes: a
  second one fails with `Invalid`.
- What a closed connection still has coming is read away without the program.
- To wait for one of several sockets, or for a socket and a channel, is a `select`
  (13.5).

A server has a light task (13.1) for each client. One that waits for a socket holds no
thread: `accept`, `read`, `write`, `connect` and the `connect` of `std.crypto.tls`
(17.2) are waits like those of 13.4. So `std.net.http.server` serves one client in one
task, `std.net.http.client` asks other servers, and `std.net.smtp` sends mail. These two
look a name up on a thread (`heavy f(x) within:`, 13.2), as `std.net.dns` may block.
What clients share belongs to one task, which the others ask through a channel (13.4):
`examples/kv` and `examples/pulse` do.

A program without light tasks waits in the same way, on the thread that calls. One more
thread, which the first socket starts, listens to the system for it.

`std.crypto.tls` (17.2) has a listener, or a connection, speak TLS. The
functions above are then used as before, and mean the same: `read` gives what
was sent and not what it was hidden as, and fails with `Closed` only when the other
side said that it was done; a line that was cut is `Failed`. The memory it takes is
OpenSSL's own, and not counted in `heap_max`.

- `accept` gives a connection before its handshake, which is part of the first `read`
  or `write` of it, within the deadline of that call. So a client that says nothing
  holds up only the task that serves it. When the deadline passes in the middle, the
  call fails with `Wait`, and the next one goes on from there.
- `tls.connect` waits for the whole handshake, `within` ms at most. Until it returns,
  a `read` or `write` of that connection fails with `Invalid`.
- One task may read while another writes the same connection, as without TLS.
- What a closed connection had still to send is sent without the program, for ten
  seconds at most, and then the goodbye.

Tests have no `Net`: code that needs one is tested by the program that
runs it. Sockets are part of the runtime on Linux, macOS and Windows.

---

## 13. Tasks and channels

### 13.1 Tasks

A *task* is a function the program starts beside itself: for work split in
parts, or for work that comes and goes, as a request to a server made while a
window keeps drawing. Tasks follow Go's model with
three things taken out: tasks share no memory, every wait has a deadline,
and every task is joined. One thing is added: the code says what the task
runs on, a thread (`go heavy`) or the scheduler (`go light`).

```
error ChanError { Timeout, Closed }
error TaskError { Timeout, Full }

enum Job {
  Machines
  Access(MachineId)
}

/// Answers jobs until `jobs` is closed.
fn fetch(jobs: Chan[Job, max 8], replies: Chan[Reply, max 8])
  writes api.client
{
  while true {
    let job = jobs.recv(within: 60000) else |e| match e {
      Timeout -> continue                  // nobody asked: wait again
      Closed  -> {
        replies.close()                    // the window learns it stopped
        return
      }
    }
    replies.send(answer(job), within: 1000) else |e| match e {
      Timeout -> report(Late(job))         // the window takes no replies
      Closed  -> return
    }
  }
}

fn main(sys: System) -> Exit
  writes ui.ui
{
  let jobs: Chan[Job, max 8] = chan() else |e| return refused(sys.stderr, e)
  let replies: Chan[Reply, max 8] = chan() else |e| return refused(sys.stderr, e)
  let worker = go heavy fetch(jobs, replies) else |e| return refused(sys.stderr, e)
  while !ui.quitting() {
    if replies.take() is some(r) {         // never waits: a frame goes on
      show(r)
    }
    ...
  }
  jobs.close()
  worker.join(within: 2000) else |e| sys.stderr.write_line("the worker did not stop")
  return Exit.Success
}
```

### 13.2 Starting and joining

`go heavy f(args)` and `go light f(args)` start a task that runs `f(args)`,
and give a `Task`. `f` is
a function that returns nothing and cannot fail; a task's results leave it
through channels.

| Written | The task runs on | For |
|---|---|---|
| `go heavy f(args)` | a thread of the operating system, its own | a long calculation, C code that blocks |
| `go light f(args)` | the program's scheduler, which shares a few threads between many tasks | one that mostly waits |

A `go` that does not say which is an error (`P007`). `heavy` and `light` are
words only when a function's name follows them: a function may
have either name, and `go heavy light(x)` starts one called `light`. What
follows holds for both kinds.

- The arguments are moved into the task, as to a `sink` parameter, so `f`
  takes each as `let` or `sink`, never `inout` or `set` (`C027`), and takes
  no callback. A channel is a plain value: the caller keeps it too. Of the
  capabilities, `Out`, `Clock`, `Env`, `Args` and `FsRead` are shared with the
  caller: a line is written whole, and reading the clock, the environment, the
  arguments or files changes nothing. A light task may take `Net` too, and waits
  for each socket with a deadline (12.1); a heavy one may only hand it on, to look up a
  name (`std.net.dns`), and is refused if it uses a socket. `System`, which holds
  all of them, is refused, and so is `Fs`: two threads writing one file is a race no effect clause shows. An
  open file is an owned value, so a task that is to write one is given it.
- `go` fails with `TaskError.Full` when `task_max` heavy tasks, or `light_max`
  light ones (section 2), are running.
- A `Task` is an owned value: one owner, not stored in a table or a state,
  not copied. Its owner must call `t.join(within: ms)` before the task's
  scope ends, on every path (`C027`): no task is waited on, or forgotten,
  without the code saying so. A variable holding a running task is not
  given another, and a function that takes a `Task` takes it as `sink`.
- `t.join(within: ms)` waits for the task to return, `ms` from 0 to
  3,600,000. `Timeout` means it is still running: it is then abandoned.
  It runs on, holding its states, until it returns or the program ends,
  and nothing else touches what it holds. `join` consumes the `Task` either
  way. The program ends without waiting for it, and without running the
  destructors it could still be using (13.3); in a test it fails the test
  (13.3).

**Groups.** `Tasks[max N]` holds up to `N` tasks that are joined as one, for
when their number is not known when the program is written. `tasks()` makes an
empty one, and `in` puts a task in it:

```
var clients: Tasks[max 10000] = tasks()
while !stopping() {
  let c = next.recv(within: 1000) else |e| match e {
    Timeout -> continue
    Closed  -> break
  }
  go light serve(c) in clients else |e| busy(c, e)   // Full: no room
}
clients.join(within: 5000) else |e| report(e)
```

- `go heavy f(args) in g` and `go light f(args) in g` give nothing when they
  succeed. They fail with `Full` when `g` holds `N` tasks, or when there is no
  slot for one more in the program. A group may hold tasks of both kinds and of
  several functions.
- A task that ends leaves its group by itself, and its place is free again.
- `g.join(within: ms)` waits until every task in it has ended. `Timeout` means
  that some still run: those are abandoned, all of them.
- A group is owned as a `Task` is, and is joined on every path (`C027`), an empty
  one too. A function that takes it as `inout` may start tasks in it, and neither
  joins it nor puts another in its place; the caller does. One that takes it as
  `sink` joins it.
- `N` is 1 to 1,000,000, and no more than `task_max` when a heavy task is
  started in the group, or `light_max` when a light one is (`C027`).
  When each of its tasks is given a `Conn`, it is less than `net_max` too.

**A call on a thread.** `heavy f(args) within: ms` runs `f(args)` on a thread, waits
for it, and gives its result, as `T or TaskError`:

```
let address = heavy find(net, name) within: 2000 else |e| fail Lookup(e)
```

It is for what blocks or takes long, in a task that others wait behind. `main`, heavy
tasks and light ones may use it, and a light task is put aside meanwhile.

- `f` returns a value or nothing, and cannot fail itself: what may go wrong is in what
  it returns, an optional or an enum. A `View` or a `Task` cannot come from it. Its
  `ensures` are known of the result, as after any call.
- It is started as by `go heavy`, by the same rules: arguments move in, nothing is
  lent to it, and what it touches is its own (13.3). So the caller may go on while it
  still runs.
- `Full`: no thread came free within `ms`, and `f` never ran. `Timeout`: `f` runs, and
  the caller goes on. It runs to its end on its thread, and its result is dropped
  there, with what that owns. A thread cannot be stopped (13.6).
- It takes one of the `task_max` slots of heavy tasks until it ends. When all are
  taken the caller waits for one, first come, first served; `go heavy` fails at once.
  The threads are kept and used again.
- When every slot is held by calls whose deadline has passed, the program says so once
  on its standard error, with the names of their functions.

A light task has no stack of its own. What it needs after a wait is kept in
memory of a size known when the program is built. There is room for `light_max`
tasks of each function started so, or for as many as its groups hold, when it is
only started in groups that `main` makes outside any loop. The system gives the
memory when it is first used. So a function that waits and calls itself is
refused in a light task (`C027`); recursion that does not wait is not. The
scheduler has as many threads as the machine has cores, and they work on the
parts of loops too (9.1).

**What holds a thread.** A light task gives way only where it waits: at a
channel, a `select`, a `join`, a socket's `within:` and `time.sleep`.

- *C code that may block* is refused in a light task (`C036`): a function whose
  contract does not say `never blocks` (section 14), a value whose release does
  not say it, and a function that waits given to C to call. The message shows the
  calls that lead there:

  ```
  C036 serve is started by go light and may block: serve -> load -> os.getwd, whose
       contract does not say `never blocks` (expected go heavy serve(...), or heavy
       f(...) within: ms for the part that may block)
  ```

  Files are such, so a light task reads them with `heavy f(...) within: ms`, which is
  not looked into, or a heavy task does.
- *A long calculation* belongs in a heavy task. The compiler cannot tell one from
  a short one, and does not check it. When every thread has been in the same step
  for 5 ms and a task is ready, the program starts another thread, up to
  `task_max` of them beside those of heavy tasks; the one that was held leaves
  when its task gives way. When there may be no more, the program says so once on
  its standard error, and the ready tasks wait until a calculation ends.

Each task's function is a root of the stack computation (section 11),
like `main`, and so is that of `heavy f(...) within:`. A heavy task's thread gets twice the limit the build checks it against
(section 11: `stack_max`, or eight times it under the sanitizers of `blaise
test`) and 1 MiB more for the runtime's, the C library's and foreign
code's frames. Below the stack lies a guard of the limit's size, so no
frame reaches past it into other memory.

### 13.3 What a task may touch

A task's states are its own. Every table or state that the function given
to `go` reads or writes, through everything it calls, must be reached by
no code outside the tasks started from that function (`C028`):

```
C028 fetch writes state api.client, which machines.load also writes; a
     task's tables and states are its own
```

The function named is the one that touches the state itself, not its
callers, which declare the same effect.

So a state belongs to the code of one task function, or to the code that
is not in any task: there is nothing to lock, and the "No data race" row of
section 1 holds by the same effects that hold it today. Two tasks of one
function would share its states, so a function that touches a state is
started by one `go` in the program, outside any loop, written in `main` or
in a test's body, which run once (`C028`). A `go` in any other function
could run twice: that function may be called twice, from a loop, by a
recursion or by a task started twice. One that touches none may be started
by any number.

A foreign library keeps state of its own. A library that a task's function
reaches, itself or through what it calls, is reached by no code outside the
task (`C028`): not even through a function that both call, since no clause of a
function says which libraries it calls. Those of the standard library
(17.2) keep none, so any number of tasks may use them, and `main` beside them.
An owned value of a library that a function or a test holds, or a channel of
them, counts as a call into it, since dropping the value calls the library's
release: what a task makes with its library is not sent out of the task. No
contract line says a
library is safe from any thread: that would be a fact of the foreign code
the compiler cannot check, so a library belongs to one task's code, or to
the code outside every task.

In a program (`kind = "bin"`) the code outside a task is what can run
beside it: what `main` and the other tasks reach. A
function that only tests call runs in no program, so it may touch a
task's state. In a library every function counts, since any may be
called.

A test may start a task. The test's own body and the functions it calls
count as code outside it. The program and each test run on their own, so
"one `go`" counts in the program and in each test apart: a test may start
the task `main` starts. A test whose task is still running a second after
the test ends fails, and the tests after it do not run: they would reset
the tables and states under it.

A program that starts tasks ends without running the destructors of its
tables, states and child processes, once its output is flushed:
a task left running (`join` that timed out) may still be using them.

### 13.4 Channels

`Chan[T, max N]` is a channel of `T` values holding at most `N` (1 to
4096). Like a `Conn` (section 12.1), it is a row ID into a runtime table: a
plain value, copied, compared and stored, stale once closed. Each channel
type has `chan_max` slots (section 2) allocated with static memory, so a
channel takes no heap.

| Function | Type | What it does |
|---|---|---|
| `chan()` | `Chan[T, max N] or TaskError` | A new, empty channel. `Full` when all `chan_max` slots of its type are in use |
| `c.send(v, within: ms)` | `or ChanError` | Moves `v` in, waiting up to `ms` for room. `Timeout` when there was none, and then `v` is dropped; `Closed` |
| `c.recv(within: ms)` | `T or ChanError` | The oldest value, waiting up to `ms` for one. `Timeout`; `Closed` once it is closed and empty |
| `c.take()` | `T?` | The oldest value if one is there, or `none`; it never waits. A frame loop polls with it |
| `c.closed()` | `Bool` | Whether it is closed and empty: `take` will give nothing more |
| `c.close()` | nothing | No more sends; what is in it can still be received. It has no failure: closing a closed channel leaves it as wanted (section 8) |

Every wait has a deadline, from 0 to 3,600,000 milliseconds: `within: 0`
tries once and does not wait. Waiting on several channels at once is
`select` (13.5). A wait without one does not compile.
`go` and `chan()` fail only with `Full`, and `join` only with `Timeout`; a
channel closed and emptied is stale, and every later use of it says
`Closed`. So no
wait in the language hangs: a program stuck forever is one stuck in a loop
it wrote, or in foreign code (below).

A value received belongs to the receiver. A value holding an owned handle
moves through a channel like any value; a `Task` cannot be sent.

A channel is shared with another thread even when the variable holding it
is local, so a call on one acts: an `else` that sends, receives or closes
is not a quiet one (`V010`, section 15.1). Neither is one that calls a
function given a channel or a task, or one that `reads` a state with a channel
in it, which sends, receives, closes, joins or starts a task, itself or through
what it calls. `closed()` only looks, and a function that only calls it does not
act.

Closing is how a task is told to stop: its next `recv` on that channel, once
the channel is empty, fails with `Closed`, and the task returns. Nothing
stops a task from outside.

### 13.5 Waiting on several channels

`select` waits until one of several channels can be used, then runs one
arm. It is a statement:

```
select within: 60000 {
  jobs -> |job| replies.send(answer(job), within: 1000) else |e| report(Late(e))
  jobs closed -> return
  urgent -> |job| replies.send(answer(job), within: 1000) else |e| report(Late(e))
  urgent closed -> return
  replies <- pending -> { pending_sent = true }
  replies closed -> return
  timeout -> report(Idle)
}
```

| Arm | Ready when | Runs with |
|---|---|---|
| `c -> \|v\| body` | `c` holds a value | the oldest value, moved out of `c` |
| `c <- x -> body` | `c` has room | `x` already moved into `c` |
| `c closed -> body` | `c` is closed and empty (closed, for a send) | nothing |
| `s ready -> body` | a `read` of the `Conn` `s`, or an `accept` of the `Listener`, would not wait | nothing: the body reads or accepts |
| `timeout -> body` | the deadline passed with no other arm ready | nothing |

- `within: ms` is required, from 0 to 3,600,000, and so is the `timeout`
  arm: `select` waits no longer than a `recv` does. `within: 0` takes
  whatever is ready now, as `take` does for one channel.
- **Every channel named has its `closed` arm** (`C029`). A closed channel
  is always ready, as in Go, so a receive arm alone would never hear of it;
  here the code says what a closed channel means.
- The arms name different channels: at most one receive or one send arm,
  and one `closed` arm, a channel, and one `ready` arm a socket. A `select` names
  1 to 16 of them.
- A `ready` arm needs no `closed` arm: a connection that ended is ready, and the
  `read` says so, as it says that it was closed. While the `select` waits it is the
  one who reads there: another's `read` fails with `Invalid`. A `Listener` is ready
  when a slot is free for the connection too.
- A send arm sends a variable (`x`, not an expression). It is moved only if
  its arm runs; otherwise the variable is still the caller's. After the
  `select` the checker knows it was moved only in that arm's body.
- **Which arm, when several are ready:** in turn. Each `select` in the
  program remembers the arm it ran last (one memory a thread), and the next
  time takes the first ready arm after it, in written order, wrapping
  round. A channel that stays ready is taken within as many turns as the
  `select` has arms, so none starves. Go picks at random; in turn gives the same
  fairness, and the same run gives the same choices when the same channels
  are ready.
- An arm's body is an expression, a `return`, `fail`, `break` or
  `continue`, or a block, like a `match` arm (an assignment goes in a
  block), and the
  arms' `->` are aligned (3.1). `break` and `continue` inside an arm act
  on the loop around the `select`.

A frame loop polls its replies and the window's own work with
`within: 0`; a task that waits for jobs from two sources, or for a job or
a stop, waits in one `select`, and so does one that serves a socket and is told
things by others.

`go` and `select` become keywords; `closed`, `ready`, `timeout` and `within` keep
their meaning only in these positions.

### 13.6 Waiting in foreign code

Foreign code that may wait belongs in a heavy task: only its own thread waits.
In a light one it holds a thread that other tasks need.
A thread cannot be stopped safely in the middle of a C++ call, so a task
blocked in foreign code waits as long as the call does, and `join` then
gives `Timeout`. A foreign function that may wait gives its own deadline: a
contract's waiting functions take one as a parameter
(`fn get(url: Text[max 2048], within: Int in 0..=3600000)`), and what the
library does past it is its contract's word, as `nothrow` is.

The result of a program with tasks may depend on how they interleave. What a `recv(within: 0)` finds depends
on time (`take`, `select`, and which deadline ends first).

---

## 14. Foreign code

Foreign libraries are declared in `imports/<lib>.contract`. The compiler does
not read C or C++ headers. It emits the quoted text verbatim into the generated
C++ and checks everything else.

```
import cpp "opus.h" link "opus" {
  type Decoder = owned "OpusDecoder*" release "opus_decoder_destroy"

  error OpusError {
    BadArg = -1, BufferTooSmall = -2, InvalidPacket = -4, Other
  }

  fn new_decoder(rate: Int in 8000..=48000, channels: Int in 1..=2) -> Decoder or OpusError
    = "opus_decoder_create($rate, $channels, nullptr)"
    result null -> OpusError.Other
    nothrow

  fn decode(
    dec:  inout Decoder,
    data: Bytes[max 1275],
    pcm:  set List[I16, max 5760]
  ) -> Int in 0..=5760 or OpusError
    = "opus_decode($dec, $data.ptr, $data.len, $pcm.ptr, $pcm.cap, 0)"
    result negative -> OpusError
    sets pcm.len = result
    nothrow
}
```

- The file `imports/opus.contract` is the module `opus`. A module that uses it
  writes `use opus` and calls `opus.decode(...)`, like any other module. A
  contract has no `.api.blz`: everything in it is public. No other module may have
  its name, and `main.blz` is the module `main`.
- `import cpp "<header>"` includes the header. When `imports/` has a `.h` or
  `.hpp` file of that name, it is that one, put into the generated source: a
  place for the few lines of C++ that a system's own API sometimes needs. Like
  any library, what it does is not checked. `link "<lib>"` (any number of
  times) links the library: the flags come from `pkg-config <lib>` when it
  knows the library, and are `-l<lib>` otherwise. A build for Windows on another
  system looks for the `.pc` files where `PKG_CONFIG_PATH_x86_64_w64_mingw32` says.
- A contract may `use` other modules, on lines before its `import`, and name
  their types: a function of one library may give or take a handle of another, or
  fail with its error (`-> sql.Db or sql.SqlError`; the clauses below then say
  `SqlError` alone). Its header comes after theirs in the generated source.
- A contract holds `owned` types, `error` and `enum` types, constants and
  foreign functions. A foreign function has no body: it has `= "<C++
  expression>"` and the clauses below, then `requires` and `ensures` as usual.
  Its `ensures` clauses are tested after every call, not proven (see the
  last item).
- `type T = owned "<C type>" release "<function>"` is a handle with exactly one
  owner, released once, automatically, when its owner goes out of scope. It
  moves like any non-copyable value (section 6), but only its owner may give it
  away: a parameter not taken as `sink` is lent, and so is what a pattern names, as
  `b` in `if c.take() is some(b)` (`C022`). `let b = c.take() else ...` owns it. It
  cannot be declared without a value. It can be a local, a parameter or a result, but not a record field,
  an element or a table column.
- In the expression, `$name` substitutes a parameter: a scalar's value, or an
  owned handle's raw C value. `.ptr`, `.len` and `.cap` expose a bounded
  collection or text: `$data.ptr`, `$data.len`, `$pcm.cap`.
- A `set` integer or `Bool` parameter is an out-parameter: `$rate.ptr` is a
  pointer to a slot of whatever integer type the C function takes
  (`opus_int32*`, `DWORD*`). After a successful call the value is checked
  against the parameter's declared range, like a result, and stored.
- `result <test> -> E.V` makes the call fail with `V` when the raw result
  passes the test: `negative`, `zero`, `nonzero`, `null` or `false`.
  `result <test> -> E` picks the variant whose `= code` equals the raw result
  (for `null`, which has none, the value of `errno`), or the one variant
  without a code. Codes are written only in contracts. A `Bool` result may be
  tested for `negative`, where C says 1, 0 or a failure.
- An `inout` array or `View` is the caller's own memory, which the library
  changes in place: only of elements for which any bits are a value (whole
  machine integers and floats), as nothing looks at them afterwards.
- `sets p.len = result` sets the length of a `set` collection parameter to the
  result after a successful call. The result's declared range must fit the
  collection's capacity.
- A function declared `throws V` has C++ exceptions caught at the call and
  converted to error variant `V`. Otherwise it must be declared `nothrow`, and
  an exception stops the program.
- The declared result range is checked when the call returns, after the
  `result` tests. A value outside it stops the program: it means the contract
  is wrong, not that the call failed.
- `never blocks` says that a light task may call the function (13.2). It waits for
  nothing, such as a disk, the network, a person or a lock held for long, and with
  up to 64 KiB of input it is done in about a millisecond. After the release
  function of an `owned` type it says the same of the release. Nothing checks it;
  a wrong one makes other tasks late and breaks no memory. A `process` function
  waits for another process and cannot have it. `blaise import` never writes it.
- Any contract clause may end with `from type|annotation|docs|inferred`: the
  fact is enforced by the C types, stated by an annotation in the header,
  read from the documentation, or guessed by a tool. The origin does not
  change what the clause means; it tells the reviewer how far to trust it.
- Foreign code is trusted only as far as it is checked; a wrong C type or
  `nothrow` can break every guarantee of section 1. `ensures` clauses over
  integers and `Bool` (parameters, `.len`, `result`, `old()`, constants,
  `min`, `max`, `abs`, arithmetic, in 128 bits) are tested after each call,
  and a false one stops the program naming the clause
  (`calc.half broke its contract: ensures result * 2 <= n + 1`). A clause
  beyond those, or any `ensures` on a `process` function, keeps
  every proven site's runtime test in release builds (section 16).
  `.contract` files are reviewed like `.api.blz` files.

**Floats, C strings and C structs.**

```
import cpp "stdlib.h" {
  type Quot = struct "div_t" {
    quot: I32
    rem:  I32
  }

  error EnvError { Unset, HasNul }

  fn div(a: I32, b: Int in 1..=1000) -> Quot
    = "::div($a, $b)"
    nothrow

  fn getenv(name: Text[max 64]) -> Text[max 256] or EnvError
    = "std::getenv($name.cstr)"
    result null -> EnvError.Unset
    nul -> EnvError.HasNul
    nothrow
}
```

- `F32` and `F64` parameters and results cross as `float` and `double`.
- A parameter may be a `View[T]` (section 4.3.2): the call takes any list,
  array, slice or text, and `$p.ptr` points into it, valid during the call.
- A growable list (4.3.1) crosses as `inout` only, to a C++ function, which
  may write the elements it has: `$xs.ptr` and `$xs.len`. There is no
  `$xs.cap`, and its length is the caller's: it stays as it was.
- `$t.cstr` passes a text parameter as a NUL-terminated copy (`const char*`,
  valid during the call). A text with a zero byte in it cannot be one, so a
  function that uses `.cstr` must say `nul -> E.V`: the call then fails with
  `V` before C runs.
- A `Text[max N]` result is read from a `const char*` and copied; the
  pointer stays the library's and is never freed. `result null -> E.V` turns a
  null pointer into an error; without it a null pointer stops the program. So
  does a string longer than `N` bytes or not valid UTF-8: the contract is wrong.
- `type T = struct "<C type>" { fields }` is a record that mirrors a C struct.
  Its field names are the struct's member names, or a member of another name is
  said after the type: `max_size: I32 = "maxSize"`. Its fields are integers,
  `Bool`, floats, other such records, and arrays of whole integers or floats.
  Outside the contract it is an ordinary record.
- An `Array[T, N]` result, its elements whole C integers or floats, is the
  bits of the C value, which must have its size: a vector register is an
  `Array[U8, 16]`. With `asm` in the expression this reaches any instruction.
- A struct record parameter is built member by member just before the call:
  `$p` is the C struct, `$p.ptr` a pointer to it. A field whose value does not
  fit its C member stops the program. An `inout` or `set` struct parameter is read
  back after the call; for `set`, C is given one of zeros to fill in. A struct result
  is converted, each integer member checked against its field's declared range, like
  a result.
- A `View` of struct records is read by C where it is: `$p.ptr` is a pointer to
  the C struct. That the two lie in memory alike is tested when the C++ is
  compiled.

**Callbacks.** A foreign function may take a Blaise function:

```
import cpp "calc.h" {
  callback Term(i: Int in 0..=99) -> I32 = "int (*)(int)"

  fn sum(n: Int in 0..=100, term: Term) -> I64
    = "calc_sum($n, $term)"
    nothrow
}
```

```
fn square(i: Int in 0..=99) -> I32 { return i * i }

let total = calc.sum(10, term: square)
```

- `callback T(params) -> R = "<C function pointer type>"` declares the type.
  The result is an integer, `Bool`, a float or nothing. A callback type is named
  only in its contract.
- The argument is a function named by itself. It must have the callback's
  signature exactly, and it may not fail (`or E`), have `requires` clauses or be
  recursive.
- Each argument from C is checked against its declared range before the function
  runs; a value outside it stops the program, like a result outside its range.

What a parameter is made of, where it is not what C passes in its place, is a
clause below the type, in C++, where `$1` is the first thing that C passes. With
one of these, every parameter has them. So the `void*` such APIs hand back is
left out, and a parameter may be:

```
callback Fill(out: inout View[F32]) = "void (*)(void*, float*, int)"
  out.ptr = "$2"
  out.len = "$3 * 2"
  on thread

callback Pressed(key: I32, name: Text[max 32]) = "void (*)(void*, const event*)"
  key = "$2->key"
  name = "$2->name"
  during library
```

- an integer, `Bool` or a float;
- a `View[T]` or an `inout View[T]` of numbers that may have any bits, in C's own
  memory until the function returns. A null pointer with a length stops the
  program;
- `Text[max N]`, copied from a `const char*` and checked like a result;
- a C struct record, copied from a struct.

**When C calls it.** The function captures nothing, so C may keep the pointer. The
last clause says when C uses it, and what the function may touch follows:

| Clause | C calls it | It may touch |
|---|---|---|
| none | at any time, on any thread | no table, no state |
| `during call` | until the call it is given to returns, on the same thread | any |
| `during library` | then and during later calls into the library, on the same thread | any |
| `on thread` | at any time on a thread of the library's, once at a time | tables and states that no other code reaches |

- With `during call`, what the function reads and writes counts as read and
  written by the call. With `during library` it counts for every function of the
  contract, but for those with the clause `no library callbacks`. So what is known
  of a state is forgotten there, and a view of a table does not outlast the call.
  A function that touches a state and is given to C `during library` is one of
  the program's, not of a `.test.blz`.
- A function called `during` something may call foreign code, that of the same
  library too. A call from which C could call it again is a cycle, and refused
  (section 11).
- One called `on thread` is held to what a task is held to (13.3), and tells the
  program what it has to through a channel that is a state (10.3). It, and one
  with no clause, calls no foreign code but the standard library's, and drops no
  owned value of another library, which calls its release.
- The generated code tests the clause at each call from C, `no library callbacks`
  too: a library that calls at another time, on another thread, or on two at once
  stops the program with the callback's name.

```
state levels: Chan[F32, max 8] = chan()

fn fill(out: inout View[F32])
  reads levels
  writes synth
{
  if levels.take() is some(l) { synth.level = l }
  for i in 0..out.len { out[i] = synth.level }
}
```

**Drafting contracts.** `blaise import <lib> <header>` reads the header with
Clang (`-ast-dump=json`) and prints a draft contract:

- functions, and constants, are selected by `--match`: a prefix ending in `_`,
  an exact name, or `*` for all that the header's own file declares (default
  `<lib>_`);
- C integer types become the named integer types (`long` is 32 bits under
  `--target windows`, which reads the MinGW-w64 headers), `float` and `double`
  `F32` and `F64`, and an enum its integers, whose names become constants;
- macros and enum values that `--match` selects and that are integers become
  constants;
- a struct of numbers, of arrays of them and of such structs becomes a C struct
  record, by value or as the pointer the function takes: read, `inout`, or `set`
  where the documentation says `[out]`; with a length after it, a `View` of them;
- `const char*` becomes a `Text`, with `nul -> E.Failed`; one that is returned is
  copied, with `result null -> E.Failed from inferred`;
- a function pointer becomes a `callback`. When C calls it is for the reader of
  the documentation to add, and the `void*` for the caller's use is given as
  null. What a callback receives and cannot take is named in a comment;
- `T*` released by a `*_destroy`, `*_free`, `Close*`, ... function becomes an owned
  type (`--owned HANDLE=CloseHandle` declares one by hand); a function
  returning it, or giving it through a `T**`, gets `result null -> E.Failed from
  inferred`, and a Win32 `BOOL` result gets `result zero -> E.Failed from
  inferred`;
- a pointer followed by a length-named integer becomes a `View` when it is read,
  with a `requires` that its length fits the integer, and when it is written a
  `set` collection and `.cap`, with a placeholder capacity; a lone writable
  integer pointer becomes a `set` scalar;
- the first paragraph of the Doxygen comment becomes the documentation, and
  every C function is `nothrow from type`;
- whatever it cannot express (variadics, unions, handles that nothing releases,
  wide strings) is listed as `// skipped` comments, each with the reason.

The whole of SDL3, 888 functions, drafts in a second and a half to C++ that
compiles.

`blaise import --winmd Windows.Win32.winmd --match CreateEventW <lib>` drafts
from the Win32 metadata instead of a header: P/Invoke methods linked against
their DLL, `NativeTypedef`s resolved to their field, `RAIIFree("F")` types
owned and released by `F`, and `[In]`/`[Out]`/`[Const]` in place of guesses.
The header defaults to `windows.h`; `--match` is required.

The draft always parses and checks. It is a starting point: ranges are the
full C types, and every guess is marked `from inferred` or `// review:`.

**Isolated libraries.** Code that is not trusted to stay inside its own
memory, or not to crash or hang, is imported to run in a process of its own.
This adds one clause, `traps -> E.V`, which is required: the variant a call
fails with when the library fails as a whole. After it the program carries
on, and the next call finds the library started afresh.

```
import process "zwrap.h" {
  link "zwrap"

  error ZError {
    Crashed
    Slow
    Corrupt
  }

  fn inflate(src: Bytes[max 4096], dst: set Bytes[max 65536]) -> Int in 0..=65536 or ZError
    = "inflate_all($src.ptr, $src.len, $dst.ptr, $dst.cap)"
    result negative -> ZError.Corrupt
    sets dst.len = result
    traps -> ZError.Crashed
    timeout 500 ms -> ZError.Slow
    nothrow
}
```

- `import process "<header>"` is written like `import cpp`, but each call
  runs in a child process (the program restarted as
  `<program> --blaise-child <lib>`, one per library, on first call), which
  runs the call as `import cpp` would and copies back the result, the error
  and every `set` and `inout` parameter over a pipe.
- What comes back is checked as input: ranges, lengths, UTF-8, the error
  variant. A malformed answer, a crash and a closed pipe stop the child and
  fail the call with the `traps` variant.
- `timeout N ms -> E.V` limits each call: past the limit the child is killed
  and the call fails with `V`. Without it a call may take as long as it
  takes.
- Everything crosses by value: parameters are integers, `Bool`, floats,
  text, and collections of numbers or `Bool`; results are
  integers, `Bool`, floats, text or nothing. Owned handles, callbacks and C
  struct records cannot cross, and the error type has no payloads.
- What the library prints to standard output goes to standard error: the
  child's standard input and output are its channel to the program. Calls
  into one library are serialised.

Any library runs this way unchanged, at a round trip per call. A library
compiled to WebAssembly, and its module to C with `wasm2c`, outside Blaise, is
C like any other: a write outside its own memory is then stopped too. Through
`import process` that fails the call. Through `import cpp` the library's C
wrapper must catch the trap (`wasm_rt_impl_try`, or `WASM_RT_TRAP_HANDLER`):
without either, `wasm2c`'s runtime jumps to a place never set.

`blaise build --target windows` cross-compiles with MinGW-w64
(`x86_64-w64-mingw32-g++`, or `CXX`), statically linked, with a manifest
that makes UTF-8 the process code page, so narrow C strings are UTF-8 as
`Text` is. Where clang is installed it does the compiling, on the headers of
MinGW-w64, whose GCC links.

A program runs on any processor of its kind: what newer ones have is used by
`std.simd` alone, which asks when the program starts. `--cpu NAME` builds for the
processor the C++ compiler knows by that name, and for no older one: `native`,
or `x86-64-v3`.

### 14.1 A library called from C

`blaise build` turns a project of kind `"lib"` into `generated/<name>.o`
and `generated/<name>.h`, a header for C and C++ programs. Each public
function `f` of module `a.b` is the C function `<name>_a_b_f`; a type `T`
of that module is `<name>_a_b_T`.

Nothing proves what a C caller passes, so the boundary tests it. Every
function returns an `int`:

| Value | Meaning |
|---|---|
| `<NAME>_OK` (0) | It ran and did not fail |
| a positive value | The error it failed with: `<name>_a_b_E_Variant`, numbered from 1 |
| `<NAME>_BAD_ARGUMENT` (-1) | An integer or enum outside its range, a length above the capacity, text that is not UTF-8, or a null pointer. The function did not run |
| `<NAME>_TOO_SMALL` (-2) | An output buffer is smaller than what was produced; its length says how much is needed. The function did run |
| `<NAME>_NONE` (-3) | The function returned `none` |
| `<NAME>_NO_MEMORY` (-4) | There was no memory to copy an argument into a growable list (section 4.3.1). The function did not run |

How values cross:

| Blaise | C |
|---|---|
| an integer type | the smallest of `uint8_t` .. `int64_t` that holds its range |
| `Bool`, `F32`, `F64` | `bool`, `float`, `double` |
| an enum without payloads | a `uint8_t` typedef and one constant per variant |
| a row ID | `struct { uint32_t slot; uint32_t gen; }`; a forged or stale one is stale, as in Blaise |
| a record of the above | a struct with the same fields |
| a `List[T, max N]` or `Text[max N]` parameter | `const T* p, size_t p_len` |
| a `View[T]` parameter, `T` an exact-width integer or a float | the same, read in place and not copied |
| the same as `set` or `inout`, or returned | `T* p, size_t p_cap, size_t* p_len`; `inout` reads `*p_len` elements first |
| a `set` or `inout` value | a pointer |
| a returned value, `T?` included | a last parameter `T* result` |

`set` and `inout` parameters are written back whether the function failed
or not. `<name>_reset()` empties every table and gives every state its
first value, which is also how the library starts.

A function is left out, and listed with the reason at the end of the
header, when it has a `requires` clause (only a Blaise caller can prove
it: write a public function that checks instead), when its error carries
values, or when a parameter or its result is anything else: a capability,
an owned handle, an enum with payloads, an optional parameter, an array or
queue, a record that holds a collection.

Lists and text are copied in and out. The library keeps its tables and
states in one place, so it is called from one thread at a time. The object
file needs the C++ runtime: link with a C++ compiler driver
(`c++ app.o generated/<name>.o`).


### 14.2 Drivers, kernels and bare hardware

A library with `os = "none"` in its `project.toml` runs with no operating
system under it: linked into a kernel, a driver or a boot loader, through the
C functions of 14.1. Its tests are built and run on the machine at hand, as
any project's are.

- The object needs from outside only `memcpy`, `memmove`, `memset` and
  `memcmp`, and what the code around it supplies: `blaise_trap(what)`, called
  where another program would stop, and which must not return; and, where the
  library has growable lists, `blaise_realloc` and `blaise_free`.
- Nothing runs before the first call, so that call is `<name>_reset()`.
- There are no floats, capabilities, tasks, recursion or `process`
  imports (`C015`), and no register of floats is touched.
- Nothing large is kept aside for a temporary, so all of it counts against
  `stack_max`. Set it to what the kernel gives. A public function whose list
  of 4096 bytes or more would be copied for C is left out of the header: take
  a `View`, which is read where it is.
- The library keeps its tables and states in one place, as any does: the code
  around it lets one call in at a time, an interrupt handler's included.

Device registers mapped into memory are `std.mmio`: a `Region` is an address
and a length, and `read8` to `read64` and `write8` to `write64` each make one
access, in order. That an access is aligned and inside the region is proven;
that the region is the device's is the caller's word. `examples/uart` is a
driver for a serial port.

---

## 15. Examples and tests

`.api.blz` files contain `example` blocks. `.test.blz` files contain `test` blocks
and the items only they use (section 2). Both are compiled and run by `blaise test`.

```
example "version 2 header" {
  let h = header.parse([0x80, 0, 0, 100, 0, 0, 0, 0, 0, 0, 0, 7]) else fail
  expect h.seq == 100
}
```

- `expect e` fails the test if `e` is false.
- `return` ends the test, which then passes.
- Inside `example` and `test`, `fail` with no value fails the test.
- Every test starts with all tables empty.
- Capabilities in tests are built from literals: `Env.of([("PORT", "9000")])`,
  `Clock.fixed(1000)`, a clock whose `millis()` always gives 1000. Tests
  cannot reach the real environment. A wait's `within:` still counts real
  milliseconds.

### 15.1 Carrying on past a problem

Some forms let a program go on where it could have failed. Each occurrence
outside tests and examples is a *site*:

| Kind | Form | What it hides |
|---|---|---|
| `fallback` | `x else value`, `x else { ... }` not ending in `fail` | a failure replaced by a value |
| `leave` | `x else return v`, `else break`, `else continue` | a failure turned into a normal exit |
| `inferred` | a contract clause `from inferred` | a fact about C code nobody confirmed |
| `modular` | `+ - * <<` on a `Wrap` (4.1.1) that may wrap | a value taken modulo 2^n |

A `modular` site is declared wrapping: never an error, not counted at run
time, but listed by `blaise audit` with whether it can wrap, so a counter
declared `Wrap` to dodge a proof shows as `can`.

Fallbacks and leaves count only on results (`T or E`) whose error is not
bound with `|e|` (a name starting with `_` is not looking at it, so
`|_e|` counts); `none` is a value, not a failure. `return Exit.Failure`
from `main` is not a site.

- **At compile time,** a site whose problem happens every time it runs is a
  compile error (`V009`), such as a second `remove` of the same row ID. A
  fallback or leave whose failure can happen is `V010` (section 8), so those
  that remain are proven never to fail.
- **`blaise audit`** lists every site, with the solver's answer to whether
  its problem *can* happen: `never` (proven not to), `always`, `can`, or
  `unknown` (contract clauses, or no solver). A site that never happens
  hides nothing.
- **At run time,** each site counts the times its problem happened. The test
  runner prints, under each test, every site the test hit and what happened
  there the first time:

  ```
  ok   src/feed.test.blz: test "a burst of events"
       hid src/feed.blz:12:3: a full queue dropped the oldest event
  10 passed, 0 failed, 2 carried on past a problem
  ```

  `blaise test --strict` fails such a test. In a built program the
  `BLAISE_TRACE` environment variable prints each event to standard error
  as it happens (`fallback`, `leave`, `drop`, comma
  separated, or `all`),
  or a table of the sites hit when `main` returns (`summary`).

### 15.2 Mutation testing

A function that computes the wrong value without breaking a rule passes the
checker. `blaise mutate` measures how much of a program's results its tests
and clauses pin down. It changes one thing at a time in the bodies of
functions (tests, types and contracts are left alone):

| Change | |
|---|---|
| `<` ↔ `<=`, `>` ↔ `>=` | a boundary moved |
| `==` ↔ `!=`, `&&` ↔ `\|\|`, `true` ↔ `false` | a test negated |
| `+` ↔ `-`, `+=` ↔ `-=` | an operation reversed |
| an integer literal `n` → `n - 1` (`0` → `1`) | a constant off by one |

Each change, a *mutant*, is checked: if the checker rejects it, a proof
caught it. Otherwise the tests are compiled and run; a failing, crashing or
hanging test catches it. A mutant nothing catches *survives*, and is printed
with its place:

```
src/calc.blz:30:5: in grade: 90 -> 89 survived
27 mutants: 3 caught by the checker, 18 by the tests, 6 survived
```

A survivor is a missing test, a missing `ensures`, or an equivalent change
(`a > b ? a : b` and `a >= b ? a : b` agree), which the reader judges.

### 15.3 Fuzzing the compiler

`blaise mutate` tests a program; `blaise fuzz` tests the compiler. The
guarantees of section 1 say that a program the checker accepts cannot
misbehave in certain ways, so a program that checks and then does is a bug
in the checker, the emitter or the runtime, whatever the program computes.

`blaise fuzz` starts from seed projects (every project under `examples/` by
default) whose tests pass, and changes their `.blz` and `.test.blz` files at
random, one to four changes at a time: an operator swapped for another of
its family (comparisons, arithmetic, bit operations, `&&`/`||`, compound
assignments, `..`/`..=`, `true`/`false`), an integer replaced by a nearby
value or a boundary (powers of two up to 2^128 and their neighbours), a
variable operand of an operator replaced by such an integer, the operands
of an operator swapped, a line deleted, doubled or moved. Each mutant
draws the kinds of change it may use, each with even odds (swarm
testing), so that programs only a few kinds together reach are not
crowded out by the most common kinds. Changes to tests are new inputs to
the functions they call. A mutant that checks and runs and whose output
changed becomes a seed in its turn, so changes add up; `-corpus` bounds
how many are kept (2000 by default).

Each mutant goes through `blaise test` as it is: checked, its frames
checked against the stack limits, compiled with the sanitizers, run. A
mutant the checker or the stack check refuses, one whose tests fail or
hang, and one that makes a stop this document promises (a `Count` past
2^64, 4.1.1) is expected. These are findings:

| Kind | |
|---|---|
| `checker-panic` | the checker or the emitter panicked |
| `checker-fault` | the checker reported a fault of its own (V007): the solver did not take a question, or a proof was left out |
| `wrongly-accepted` | the checker took a statement that this document refuses (`-proofs`) |
| `cxx-rejected` | the C++ compiler refused the emitted code |
| `proof-trap` | a runtime test of a proven index, offset or narrowing failed: a wrong proof |
| `sanitizer` | ASan or UBSan stopped the program |
| `crash` | the program was killed by a signal with no report |
| `release-diverged` | with `-diff` (the default), the release build, proven tests left out as `blaise build --release` leaves them out, printed something else |

With `-tasks` it starts from no seed. It makes programs of its own, of tasks
that wait inside loops, branches, matches, `select`s and expressions, several
calls deep, with lists, records and views held meanwhile, and runs each with all
tasks heavy and then with all tasks light, on one worker and on four. The answers
do not depend on time, so they must be the same. Some of the programs run many
tasks at once, which share channels and start and join others. Some have two C
libraries, which stop the program when a second thread enters one. One more kind:

| Kind | |
|---|---|
| `light-differs` | the light tasks gave another answer than the heavy ones, or never ended |

With `-loops` it makes programs of `parallel for` (9.1), with a second block or
none, over lists or a range, that fail in some parts and call one another. Each
loop is also written as an ordinary one. It runs them on one thread, two and
eight, with parts held back so that they end in other orders. One more kind:

| Kind | |
|---|---|
| `loop-differs` | a loop gave another answer than on one thread, or than the ordinary loop, or never ended |

With `-proofs` it looks for wrong proofs. A mutant rarely has the one index that
a false fact would let through, so this asks for it. It makes programs whose
functions change integers, lists, records, state and rows in every way, with
loops at the edges of the types, helpers with and without an `ensures`, and
arguments at the edges, and takes out the statements that the checker refuses. It
runs what is left, which writes the values it has at many points. Those values are
possible, so an access out of bounds made only when they are there must be
refused. When the checker accepts it, the program that has it stops there: a
`proof-trap`. Tasks, function values, deadlines, floats and foreign code are not
in these programs.

A finding is identified by its kind, its message and the first frame of
the generated program in its stack; the first program to show it is saved
under `-out` with a report, then reduced: declarations, then lines, are
removed while the same finding remains. `blaise fuzz -replay <dir>` runs
a saved finding again, and `-reduce-only <dir>` reduces one. The exit code
is 1 when there is a finding.

---

## 16. Tooling

| Command | Does |
|---|---|
| `blaise check` | Parse, type-check and prove; no output files |
| `blaise build` | Emit C++ and compile it: with sanitizers by default, optimised without them under `--release`, where proven indices, offsets and narrowings have no runtime test unless a contract has an `ensures` that is not tested (section 14). `blaise test` always keeps the tests, to check the checker |
| `blaise test` | Run examples and tests; `--strict` fails a test that carried on past a problem (15.1) |
| `blaise audit` | List every place the program can carry on past a problem, and which can happen (15.1) |
| `blaise mutate` | Report the changes to operators and constants that no test or proof notices (15.2) |
| `blaise fuzz` | Mutate projects and run what still checks under the sanitizers; a crash, a sanitizer report or a failed proof is a compiler bug (15.3) |
| `blaise fmt` | Rewrite files in canonical form |
| `blaise import` | Draft a `.contract` from a C header with Clang (section 14) |
| `blaise summary [module]` | Print a module's public surface, or every module's |
| `blaise doc <symbol>` | Print a symbol's declaration, clauses and documentation, without its body |
| `blaise refs <symbol>` | List every place a symbol is named |
| `blaise context` | Print a one-page guide to the language and these tools, for a model |
| `blaise grammar` | Print the grammar of source files in GBNF, for constrained generation |

`summary`, `doc` and `refs` answer questions without reading function
bodies, so a model can change one module knowing only the others' surfaces.
They take `--dir <dir>`. A module is named by its dotted path or last
segment (`cache.lru` or `lru`), `main`, or a contract's file name (`opus`);
a symbol is `name`, `module.name` or `Type.Variant`. A summary shows each
module's `use` lines, `.api.blz` items with documentation and clauses, and
example names, and ends with a `// memory:` line (section 2).

`blaise check` and `blaise build` keep every definite solver answer in a cache
keyed by a hash of the query, its limit of steps and the solver version, under the
user cache directory (`BLAISE_CACHE` names another directory, or `off`). An
unchanged function is not proven again. The cache keeps to 32 MB, the oldest
answers going first.

All commands accept `--json`. A diagnostic has a stable code, a file and range,
a one-line message, the fact or type that was expected, and where possible a
replacement edit. All diagnostics of a run are reported together.

---

## 17. Standard library **(provisional)**

What the compiler has to know is built in (17.1). The rest is written in
Blaise, in modules a program asks for by name (17.2).

### 17.1 Built in

- The integer functions of section 5.
- `read_be(buf, at: i)`, `read_le(buf, at: i)` over a list or array of `U8`
  read a `U16`, `U32` or `U64` (or a `Wrap` of one) as the expected type
  says (`let n: U32 = read_le(buf, at: 1)`). `write_be(buf, at: i, value: v)`
  and `write_le` write as many bytes as `v`'s declared type has. All require
  `at + width <= buf.len`; a write keeps the length and every other element
  known (5.1).
- `bits(x)` and `from_bits(b)` reinterpret a bit pattern, never convert:
  `bits` of an `F32`/`F64` is its IEEE 754 pattern as `U32`/`U64`
  (`bits(-2.5) == 0xC0200000` for an `F32`), of an `I8`..`I64` its two's
  complement as the unsigned type of its width (`bits(-1) == 65535` for an
  `I16`), of a `Wrap[T]` its value as a `T`. `from_bits(b)` goes back to the
  expected type, and `from_bits(bits(x)) == x` is proven.
- `to_f64(n)`, `to_f32(n)`: the nearest float to an integer (exact for `F64`
  up to 2^53), or the other float type. `to_f32` of an `F64` is an `F32?`,
  `none` when a finite value is past the largest `F32`.
- `to_int(x)`: a float cut towards zero as the expected integer type, a
  `T or OutOfRange` like `narrow`, failing for a NaN, an infinity or a value
  outside the type.
- `utf8(b)`: the bytes of a bounded list or array of `U8` as a
  `Text[max N]` of the same capacity, or `none` when they are not
  well-formed UTF-8; when it is `some`, the text's `.len` is the bytes'.
  It is how bytes from a socket, a file or a foreign library become text.
- `min`, `max`, `abs`, `clamp` on integers and floats; `floor` on
  floats; `copy`; `t.append(s)` (4.3).
- `hash_of(x)` is a `U64` that is equal for equal values, of a `Key` (7.4). It
  is the same on every run and every system, so it is not for keys an attacker
  chooses.
- `describe(x)` gives a `Text[max 128]` (cut beyond): integers in decimal,
  floats in the shortest form that reads back exactly (`2.0`, `0.1`), text
  in double quotes, enums and errors as the variant with its values
  (`Missing("PORT")`), records as `Point { x: 1, y: -2 }`, collections as
  `[3, 4]` (a queue front first), optionals as `some(5)` or `none`, handles
  as `<handle>` and row IDs as `<id>`.

Float functions take arguments of one float type, which is the result's;
literals take that type (`max(x, 0)`). They never fail: a result that does
not exist is a NaN, which `to_int` turns into an error. `min(a, b)` is `a`
when `a < b` and `b` otherwise, `max` likewise with `>`, and
`clamp(x, lo, hi)` is `max(lo, min(x, hi))`.

The solver knows comparisons, literals and float constants, negation, `abs`,
`floor`, `min`, `max`, `clamp`, integer-to-float ranges, the exact
float of a constant integer expression (`to_f64(SIDE - 1)`) and `to_f64` of
an `F32`; results of
`+ - * /` and the functions of `std.math` are unknown. So a conversion is proven by testing or clamping the value converted:
`to_int(clamp(t * 255.0, lo: 0.0, hi: 255.0))` is a `U8` that cannot fail
(a NaN clamps to `hi`).

### 17.2 Modules

`use std.<module>` adds a module of the library, and those it uses, to the
program; a program that names none carries none. They are ordinary Blaise
(`std/` in the repository), proven like any module and tested in their own
project. A module of the program's own with the same name is used instead.

Names, and what they do, are those of Go's library wherever both have it; a
test compares most of it with Go's on random input. What a function makes is
added to `out`, what may be too long has a limit to give, and what is read
from outside fails with an error that says why.

| Module | What it has |
|---|---|
| `std.archive.tar` | Tar archives: files one after another, each behind a header of 512 bytes: `blank`, `next`, `write`, `write_dir`, `write_symlink`, `finish` |
| `std.archive.zip` | Zip archives: `blank`, `open`, `next`, `read`, `write`, `finish` |
| `std.bytes` | Looking through bytes, and through text as its bytes: `equal`, `compare`, `equal_ascii_fold`, `contains`, `index`, `index_from`, `last_index`, `index_byte`, `last_index_byte`, `index_any`, `index_func`, `has_prefix`, `has_suffix`, `count`, `count_byte`, `trim_space`, `trim`, `cut`, `split_seq`, `fields_seq` |
| `std.cmp` | Comparing two of anything that has an order: `compare`, `less` |
| `std.compress.bzip2` | Reading what bzip2 packed: `decompress` |
| `std.compress.flate` | DEFLATE (RFC 1951), the compression of gzip, zlib, zip and PNG: about as small as zlib's default level: `compress`, `decompress` |
| `std.compress.gzip` | Gzip files (RFC 1952), which may hold several one after the other: written and read: `compress`, `decompress` |
| `std.compress.lzw` | Lempel, Ziv and Welch's compression, as GIF (Lsb) and PDF (Msb) have it: `compress`, `decompress` |
| `std.compress.zlib` | Zlib streams (RFC 1950): written and read: `compress`, `decompress` |
| `std.container.heap` | A priority queue of at most N values: the first, by an order it is given each time, comes out first: `new`, `push`, `pop` |
| `std.container.list` | A list of at most N values linked both ways: one can be put in or taken out anywhere in the same short time, and keeps its place while others move: `new`, `push_front`, `push_back`, `front`, `back`, `next`, `prev`, `get`, `remove`, `move_to_front` |
| `std.container.ring` | The last N values, and no more: a new one takes the place of the oldest: `new`, `push`, `len`, `get` |
| `std.container.sets` | A set of at most N values, with no memory asked for: `new`, `add`, `has`, `remove`, `len` |
| `std.crypto.aes` | AES (FIPS 197) with keys of 128, 192 or 256 bits, in the CBC and CTR modes: `new`, `encrypt`, `decrypt`, `cbc_encrypt`, `cbc_decrypt`, `ctr` |
| `std.crypto.ecdh` | a secret that two sides share after each sends the other a public key, by OpenSSL. Give the secret to std.crypto.hkdf for keys: `generate_x25519`, `generate_p256`, `generate_p384`, `public_x25519`, `public_key`, `shared` |
| `std.crypto.ecdsa` | signatures (FIPS 186-5) on the curves P-256, P-384 and P-521, by OpenSSL. What is signed is a digest, as std.crypto.sha256 gives: `generate_p256`, `generate_p384`, `generate_p521`, `public_key`, `sign`, `verify` |
| `std.crypto.ed25519` | Ed25519 signatures (RFC 8032), by OpenSSL: small, quick, and with nothing to choose: `generate`, `from_seed`, `public_key`, `sign`, `verify` |
| `std.crypto.gcm` | AES-GCM (NIST SP 800-38D): hides what it holds, and finds any change to it: `seal`, `open` |
| `std.crypto.hkdf` | HKDF (RFC 5869) with HMAC-SHA-256: keys from a secret that is random enough but not evenly so: `extract`, `expand` |
| `std.crypto.hmac` | HMAC (RFC 2104): proof that bytes come from someone who has the key: `sha1`, `sha256`, `sha512`, `equal` |
| `std.crypto.hpke` | HPKE (RFC 9180): hides a message of any length so that only who has a private key can read it: `seal`, `open` |
| `std.crypto.md5` | MD5 (RFC 1321), for checksums of old: `new`, `write`, `sum`, `checksum` |
| `std.crypto.mldsa` | ML-DSA (FIPS 204), signatures that a quantum computer cannot forge either: `public_key`, `sign`, `verify`. They fail with `Unsupported` where OpenSSL is older than 3.5 |
| `std.crypto.mlkem` | ML-KEM (FIPS 203), a secret that two sides share, and that a quantum computer cannot find out either: `generate`, `public_key`, `encapsulate`, `decapsulate`. They fail with `Unsupported` where OpenSSL is older than 3.5 |
| `std.crypto.pbkdf2` | PBKDF2 (RFC 8018) with HMAC-SHA-256: a key from a password, made slow on purpose: `sha256` |
| `std.crypto.rand` | numbers that nobody can guess, from the operating system: `fill` |
| `std.crypto.rsa` | RSA (RFC 8017), by OpenSSL, for what asks for it: Ed25519 and ECDSA are quicker and have smaller keys: `generate`, `public_key`, `sign_pss`, `verify_pss`, `sign_pkcs1v15`, `verify_pkcs1v15`, `encrypt_oaep`, `decrypt_oaep` |
| `std.crypto.sha1` | SHA-1 (FIPS 180-4), for WebSocket, git and other old protocols: `new`, `write`, `sum`, `checksum` |
| `std.crypto.sha256` | SHA-256 (FIPS 180-4): `new`, `write`, `sum`, `sum256` |
| `std.crypto.sha3` | SHA-3 and SHAKE (FIPS 202): `sum256`, `sum512`, `shake128`, `shake256` |
| `std.crypto.sha512` | SHA-512 and SHA-384 (FIPS 180-4): `new`, `write`, `sum`, `sum512`, `sum384` |
| `std.crypto.subtle` | Comparing secrets in a time that does not tell where they differ: `constant_time_compare`, `xor_bytes` |
| `std.crypto.tls` | TLS 1.2 and 1.3 on the sockets of net, by OpenSSL: `serve`, `connect`, `version` |
| `std.database.sql` | Any SQL database, the same way, as Go's `database/sql`: a driver's function gives the `Db`, and the rest is here. A `Tx` that is not committed is undone. A driver is a contract that uses this module, with two classes in C++ (`sql.hpp`): `exec`, `prepare`, `begin`, `commit`, `rollback`, `message`, `changes`, `last_id`, `bind_int`, `bind_float`, `bind_text`, `bind_blob`, `bind_null`, `step`, `reset`, `columns`, `name`, `is_null`, `int`, `float`, `text`, `read`, `size` |
| `std.database.sqlite` | Databases in a file, by SQLite, which is linked. For `std.database.sql`: `connect`, `connect_read`. SQLite's own interface: `open`, `open_read`, `wait`, `exec`, `prepare`, `message`, `changes`, `last_id`, `bind_int`, `bind_float`, `bind_text`, `bind_blob`, `bind_null`, `step`, `reset`, `columns`, `is_null`, `int`, `float`, `text`, `read`, `size` |
| `std.crypto.x509` | certificates, read, made and checked by OpenSSL. One is in DER, which std.encoding.pem finds in a file; a chain is the PEM file itself: `verify`, `facts`, `subject`, `issuer`, `dns_name`, `serial`, `public_key`, `create`, `create_request` |
| `std.encoding.ascii85` | Ascii85, as PostScript, PDF and git's patches of old write bytes: five characters for four: `encode`, `decode` |
| `std.encoding.asn1` | ASN.1 in DER, as certificates and keys have it: things in one another, each with a tag and a length: `next`, `int`, `boolean`, `object_id`, `write`, `write_int`, `write_object_id` |
| `std.encoding.base32` | Base32 (RFC 4648), with = padding: `encode`, `decode` |
| `std.encoding.base64` | Base64 with the alphabet of RFC 4648 and its = padding: `encode`, `decode`, `encode_as`, `decode_as` |
| `std.encoding.binary` | Integers in few bytes, as protocol buffers and Go write them: seven bits in each byte, the lowest first: `append_uvarint`, `uvarint`, `append_varint`, `varint` |
| `std.encoding.csv` | Comma-separated values (RFC 4180), read a field at a time, and written: `new`, `next`, `write` |
| `std.encoding.hex` | Bytes as hexadecimal digits, two for each: `encode`, `decode`, `dump` |
| `std.encoding.json` | JSON (RFC 8259), read a token at a time from the bytes it stands in, with nothing built in memory: `start`, `next`, `skip`, `text`, `quote` |
| `std.encoding.pem` | PEM: the -----BEGIN CERTIFICATE----- blocks of keys and certificates: `decode`, `encode` |
| `std.encoding.xml` | XML, read a token at a time from bytes that are all there, and escaped to be written: `new`, `next`, `find`, `unescape`, `escape` |
| `std.flag` | Options on the command line: -v, --verbose, -o out.txt, --out=out.txt: `new`, `next`, `value` |
| `std.fmt` | numbers written out: `fixed`, `hex`, `column` |
| `std.hash.adler32` | The Adler-32 of zlib: `checksum`, `update` |
| `std.hash.crc32` | The CRC-32 of zip, png and Ethernet: `checksum`, `update` |
| `std.hash.crc64` | CRC-64, for finding damage and not for secrets: `checksum`, `update` |
| `std.hash.fnv` | FNV-1a: a fast hash for short keys, and not for secrets: `sum32a`, `sum64a` |
| `std.hash.maphash` | SipHash-2-4: a hash for tables whose keys come from outside: `make_seed`, `sum64` |
| `std.html` | Text in HTML, where < > & and quotes are written another way: `escape`, `unescape` |
| `std.image` | Pictures in memory: four bytes for each pixel, red, green, blue and how solid it is, 255 for wholly, a row after another from the top: `crop`, `draw` |
| `std.image.color` | Other ways to write a colour than red, green and blue: `to_ycc`, `from_ycc`, `from_cmyk`, `grey` |
| `std.image.color.palette` | Tables of colours, and pictures made of the colours of one: what a GIF, or a PNG with few colours, needs: `web_safe`, `plan9`, `index`, `dither` |
| `std.image.gif` | GIF pictures, still or moving: `blank`, `open`, `next`, `rgba`, `write_head`, `write_frame`, `finish` |
| `std.image.jpeg` | JPEG pictures, to and from the pixels that std.image has: `size`, `decode`, `encode` |
| `std.image.png` | PNG pictures, to and from the pixels that std.image has: `size`, `decode`, `encode` |
| `std.index.suffixarray` | Finds text in a long text quickly, after some work on it once: the places of all its ends, in the order of what follows them: `build`, `lookup` |
| `std.log` | Lines for a log: when, how bad, and what: `debug`, `info`, `warn`, `error_line`, `field`, `write` |
| `std.log.slog` | Lines for a log that programs read: a JSON object each: `start`, `text`, `int`, `float`, `boolean`, `group`, `end_group`, `write` |
| `std.maps` | A hash map of at most N keys, with no memory asked for: `new`, `put`, `get`, `has`, `find`, `get_or`, `delete_func`, `equal`, `remove` |
| `std.math` | Functions of F64 beyond the built-in floor: `sqrt`, `ceil`, `whole`, `sin`, `cos`, `exp`, `pow`, `atan2`, `log`, `log2`, `log10`, `tan`, `asin`, `acos`, `atan`, `sinh`, `cosh`, `tanh`, `cbrt`, `mod`, `trunc`, `round`, `round_to_even`, `exp2`, `expm1`, `log1p`, `gamma`, `lgamma`, `erf`, `erfc`, `asinh`, `acosh`, `atanh`, `copysign`, `remainder`, `fma`, `ldexp`, `is_nan`, `is_inf`, `signbit`, `inf`, `nan`, `exponent`, `mantissa`, `hypot`, `unit` |
| `std.math.big` | Whole numbers of any size, from 0 up: Go's big.Int without its sign: `from_u64`, `parse`, `format`, `from_bytes`, `to_bytes`, `compare`, `bit_len`, `bit`, `add`, `sub`, `mul`, `div_rem`, `shift_left`, `shift_right`, `pow_mod`, `gcd`, `mod_inverse`, `sqrt`, `probably_prime` |
| `std.math.bits` | counting bits: `trailing_zeros`, `leading_zeros`, `reverse`, `rotate_right`, `pick`, `ones_count`, `rotate_left`, `len`, `reverse_bytes`, `mul_high`, `div_wide` |
| `std.math.cmplx` | Complex numbers: `add`, `sub`, `mul`, `div`, `conj`, `abs_of`, `phase`, `rect`, `exp`, `log`, `sqrt`, `pow` |
| `std.math.rand` | Numbers that look random and follow from a seed: for games, tests and simulations, never for secrets: `new`, `uint64`, `int_n`, `float64`, `norm_float64`, `exp_float64`, `shuffle` |
| `std.math32` | The functions of std.math that programs use most, of F32: `sqrt`, `ceil`, `whole`, `sin`, `cos`, `exp`, `pow`, `atan2` |
| `std.mime` | Media types, as Content-Type has them: "text/html; charset=utf-8": `parse`, `param`, `unquote`, `write_param`, `type_by_extension`, `detect`, `decode_words`, `encode_words` |
| `std.mime.multipart` | Several parts in one body, as forms that send files and mail have them: `new`, `next`, `blank`, `header`, `field`, `boundary`, `write_field`, `write_file`, `finish` |
| `std.mime.quotedprintable` | Quoted-printable text, as mail has it: a byte that is not plain is =XX, and no line is longer than 76: `encode`, `decode` |
| `std.mmio` | The registers of a device that are mapped into memory: for drivers: `read8`, `read16`, `read32`, `read64`, `write8`, `write16`, `write32`, `write64` |
| `std.net.dns` | the address of a name, for net.connect and std.net.udp: `lookup`, `dotted` |
| `std.net.http` | HTTP/1.1 messages: reading what came, and writing an answer: `read_request`, `read_response`, `find`, `has_word`, `keep_alive`, `request_body`, `response_body`, `chunks`, `read_chunks`, `status_text`, `write_status`, `write_header`, `write_response`, `write_chunk` |
| `std.net.http.client` | Asks HTTP/1.1 servers, over TLS for https links, each call with a deadline: `get`, `send`, `write`, `resolve`. An answer larger than memory is read in pieces: `open`, `read`, `close` |
| `std.net.http.cookie` | Cookies: those a request brings, and those an answer sets: `safe`, `no_rules`, `next`, `find`, `parse`, `write` |
| `std.net.http.cookiejar` | Keeps the cookies that servers set, and says which go with a request (RFC 6265): for programs that sign in somewhere and then ask for more: `set_cookie`, `cookies`, `clear` |
| `std.net.http.server` | The server's side of one HTTP/1.1 connection, for the light task that serves it, with deadlines: a server is one such task for each client, on every core: `new`, `next`, `answer`, `answer_with`, `write`, `close`. A body larger than memory is read in pieces, and an answer sent in pieces: `next_head`, `take`, `read`, `begin`, `send`, `finish` |
| `std.net.http.pieces` | What the server and the client read a body with: moves it out of a small buffer, chunked or not: `rest`, `read`, `is_over` |
| `std.net.mail` | Mail addresses as headers have them: "Ann <ann@example.org>, bob@x.net": `next`, `write` |
| `std.net.netip` | Addresses of the internet, of version 4 and 6, and ranges of them: `v4`, `parse`, `format`, `to_u32`, `parse_prefix`, `contains`, `is_loopback`, `is_private`, `is_multicast` |
| `std.net.smtp` | Hands mail to a server (RFC 5321): the one of your provider, which takes it further: `send` |
| `std.net.textproto` | What HTTP, mail and news have in common: header lines, answers that start with three digits, and texts that end with a dot alone on a line: `next_header`, `canonical`, `read_response`, `write_dot`, `read_dot` |
| `std.net.udp` | datagrams over IPv4: `bind`, `port`, `receive`, `send` |
| `std.net.url` | Links: https://user@example.com:8080/a/b?q=1&r=2#top: `parse`, `escape`, `unescape`, `next`, `add` |
| `std.net.websocket` | WebSocket (RFC 6455), for both ends of the line: `new`, `read`, `respond`, `write_text`, `write_binary`, `write_ping`, `write_close`, `close_for`, `accept`, `connect`, `accepted` |
| `std.net.websocket.line` | The server's side of one WebSocket, for the light task that serves it, after `std.net.http.server`: `upgrade`, `hear`, `send_text`, `send_binary` |
| `std.os` | files, read and written a piece or a line at a time, and directories, made, removed and looked through; the program's arguments, and what is known of files: `open`, `create`, `create_new`, `append`, `update`, `read`, `read_line`, `write`, `seek`, `close`, `remove`, `rename`, `mkdir`, `remove_dir`, `open_dir`, `next_name`, `next_entry`, `stat`, `info`, `lstat`, `chmod`, `symlink`, `read_link`, `getwd`, `hostname`, `getpid`, `arg_count`, `arg` |
| `std.os.exec` | running other programs: `shell` |
| `std.os.files` | Whole files, and whole trees of directories: what Go has in os and path/filepath: `read_file`, `write_file`, `mkdir_all`, `remove_all`, `walk`, `next`, `blank`, `glob` |
| `std.os.signal` | the signals that a person or the system sends a program: to stop, or to do something it chose: `notify`, `wait` |
| `std.os.user` | who runs the program, and the other users of the machine: `current`, `group`, `lookup`, `name`, `full_name`, `home` |
| `std.path` | Paths with slashes, as in links and archives and on Unix: `clean`, `join`, `base`, `dir`, `ext`, `is_abs`, `is_local`, `matches` |
| `std.regexp` | Regular expressions, as Go's regexp and RE2 write them: `compile`, `find`, `matches`, `search`, `next`, `group`, `replace_all`, `quote_meta` |
| `std.simd` | sixteen bytes at a time, by the processor's own instructions on ARM and x86-64. A comparison gives 255 where it holds and 0 where not: `load`, `store`, `splat`, `equal`, `below`, `either`, `both`, `first`, `marks`, `ring`, `mark_place`, `lookup`, `repeat_or`, `repeat`, `order`, `place`, `aes_ctr`, `aes_cbc`, `ghash`, `sha1_blocks`, `sha256_blocks`, `sha512_blocks`, `md5_blocks`, `hex_digits`, `base64_digits`, `load_words`, `add_words`, `crc_byte`, `crc_eight`, `crc_many`, `sha_fast`, `sha_abcd`, `sha_efgh`, `sha_words` |
| `std.slices` | What is done with a list of any kind, an array, or a part of one: `xs[2..9]`: `contains`, `index`, `index_func`, `contains_func`, `all_func`, `count_func`, `min_of`, `max_of`, `fold`, `map`, `map_fixed`, `try_map`, `filter`, `filter_fixed`, `insert`, `delete`, `delete_func`, `compact`, `has_prefix`, `has_suffix`, `compare`, `reverse`, `fill`, `sort_func`, `is_sorted_func`, `binary_search_func`, `sort`, `is_sorted`, `binary_search` |
| `std.strconv` | Numbers and quoted text, written and read: `atoi`, `parse_int`, `parse_uint`, `parse_float`, `parse_bool`, `format_int`, `format_uint`, `format_float`, `quote`, `unquote` |
| `std.strings` | Text made from text: each function adds what it makes to `out`: `to_upper`, `to_lower`, `equal_fold`, `replace`, `replace_all`, `repeat`, `join`, `map`, `to_valid`, `pad_right`, `pad_left` |
| `std.term` | Programs that fill the terminal: each key as it is pressed, and the size of the window. The terminal is put back however the program ends: `open`, `close`, `size`, `next` |
| `std.term.screen` | A screen for std.term: drawn in memory, all of it each time, and only what changed is sent: `begin`, `plain`, `colors`, `width`, `text_width`, `put`, `write`, `fill`, `cursor`, `show` |
| `std.text.scanner` | The words, numbers and texts of a program or a file of settings, as Go and languages like it write them: `new`, `next` |
| `std.text.tabwriter` | Text in columns that line up: `plain`, `align` |
| `std.time` | The date and the time of day, in UTC. For the time between two moments, clock.millis() is the one that never goes back: `now`, `date`, `iso`, `unix`, `weekday`, `year_day`, `days_in`, `http`, `parse_http`, `parse`, `format_duration`, `parse_duration`, `sleep` |
| `std.time.zone` | The time of day in a place: how far it is from UTC, and when that changes: `load`, `load_local`, `find`, `to_utc`, `format` |
| `std.unicode` | What characters are, by Unicode 17. std.unicode.utf8 reads and writes them: `category`, `is_letter`, `is_upper`, `is_lower`, `is_title`, `is_digit`, `is_number`, `is_mark`, `is_punct`, `is_symbol`, `is_space`, `is_control`, `is_print`, `is_graphic`, `to_upper`, `to_lower`, `fold` |
| `std.unicode.utf16` | UTF-16, which Windows and JavaScript hold text in: `is_surrogate`, `encode`, `decode` |
| `std.unicode.utf8` | UTF-8 a character at a time: `valid`, `look`, `decode_rune`, `decode_last_rune`, `size_at`, `full_rune`, `rune_len`, `append_rune`, `rune_count` |
| `std.uuid` | Names that no other has: 128 bits, written as f81d4fae-7dec-11d0-a765-00a0c91e6bf6 (RFC 9562): `v4`, `v7`, `format`, `parse` |

The functions of `std.math` and `std.math32` are the platform's and may
differ in the last bit. Angles are in radians.

Collections beyond section 4.3 are not yet specified. TCP is in section 12.1.

---

## 18. Grammar

EBNF, simplified. `{ x }` is repetition, `[ x ]` is optional, `NL` is a newline.
`docs/blaise.gbnf` (`blaise grammar`) is the same grammar at the level of
characters, with the newline rules of section 3, for constrained
generation. A test runs every example and test project through it.

```
file        = { use } { item }
use         = "use" path NL
path        = IDENT { "." IDENT }

item        = const | typedecl | enumdecl | errordecl | table | state
            | fn | example | test

const       = "const" IDENT ":" type "=" expr NL
typedecl    = "type" TYPE [ tparams ] "{" { IDENT ":" type NL } "}"
enumdecl    = "enum" TYPE [ tparams ] "{" variants "}"
tparams     = "[" tparam { "," tparam } "]"
tparam      = "max" IDENT | IDENT [ ":" IDENT { "+" IDENT } ]
errordecl   = "error" TYPE "{" variants "}"
variants    = variant { ("," | NL) variant }
variant     = TYPE [ "(" type { "," type } ")" ]
table       = "table" IDENT ":" TYPE "[" "max" size "]" [ "{" { IDENT ":" type NL } "}" ]
state       = "state" IDENT ":" type "=" expr NL
size        = INT | CONST

fn          = "fn" IDENT [ tparams ] "(" [ params ] ")" [ "->" rtype ] { clause } [ block ]
params      = param { "," param }
param       = [ IDENT ] IDENT ":" [ "inout" | "sink" | "set" ] type
rtype       = type [ "or" TYPE ] | "or" TYPE
clause      = "requires" expr | "ensures" expr
            | "reads" path { "," path } | "writes" path { "," path }
            | "recurses" "max" INT "else" TYPE

type        = "Int" "in" expr range_op expr
            | "fn" "(" [ type { "," type } ] ")" [ "->" rtype ]
            | [ IDENT "." ] TYPE [ "[" typearg { "," typearg } "]" ] [ "?" ]
typearg     = type | size | "max" size
range_op    = ".." | "..="

block       = "{" { stmt NL } "}"
stmt        = "let" IDENT [ ":" type ] "=" expr
            | "let" "_" "=" expr
            | "select" "within" ":" expr "{" { selarm NL } "}"
            | "var" IDENT ( ":" type [ "=" expr ] | "=" expr )
            | place assign_op expr
            | "return" [ expr ] | "fail" [ expr ] | "break" | "continue"
            | "expect" expr
            | "for" [ IDENT "," ] IDENT "in" [ "edit" ] expr block
            | "while" cond block
            | "parallel" "for" IDENT "in" "split" "(" splitarg { "," splitarg } ")" block
              [ "in" "order" "|" IDENT "|" block ]
            | expr
splitarg    = [ IDENT ":" ] expr [ range_op expr ]
assign_op   = "=" | "+=" | "-=" | "*="
cond        = expr [ "is" pattern ]
selarm      = ( "timeout" | postfix "closed" | postfix "ready" | postfix "<-" IDENT ) "->" ( expr | block | leave )
            | postfix "->" "|" IDENT "|" ( expr | block | leave )

expr        = handled
handled     = binary [ "?"
                     | "else" [ "|" IDENT "|" ] ( expr | block | stmt ) ]
binary      = unary { BINOP unary }
unary       = [ "-" | "!" ] postfix
postfix     = primary { "." IDENT | "(" [ args ] ")" [ "?" ] | "[" index "]" }
index       = expr [ range_op [ expr ] ]
args        = expr { "," [ IDENT ":" ] expr }
primary     = INT | FLOAT | TEXT | "true" | "false" | "none"
            | "some" "(" expr ")" | "old" "(" expr ")" | "result"
            | IDENT | "." IDENT
            | TYPE [ "(" [ expr { "," expr } ] ")" ]
            | TYPE "{" [ field { "," field } ] "}"
            | "[" [ expr { "," expr } ] "]"
            | "(" expr ")" | "(" expr "," expr { "," expr } ")"
            | "if" cond block [ "else" ( block | expr ) ]
            | "match" expr "{" { pattern "->" ( expr | block | leave ) NL } "}"
            | "go" ( "light" | "heavy" ) postfix [ "in" postfix ]
            | "heavy" postfix "within" ":" binary
            | "fn" "(" [ IDENT { "," IDENT } ] ")" ( "->" expr | block )
leave       = "return" [ expr ] | "fail" [ expr ] | "break" | "continue"
field       = IDENT [ ":" expr ]
pattern     = "_" | literal | literal range_op literal | IDENT
            | "some" "(" pattern ")" | "none"
            | TYPE [ "(" pattern { "," pattern } ")" ]

example     = "example" TEXT block
test        = "test" TEXT block
```

`BINOP`, from lowest to highest precedence: `||`, `&&`, comparisons
(`== != < <= > >=`), `|`, `^`, `&`, shifts, `+ -`, `* / %`. Comparisons do not
chain, and `& | ^` may not appear beside a comparison without parentheses
(section 5). `CONST` is the name of an integer constant. A `.contract` file (section 14) is one `import`,
after what it uses:

```
contract    = { use NL } "import" ( "cpp" | "process" ) TEXT { "link" TEXT } "{" { citem NL } "}"
citem       = const | enumdecl | errordecl | owned | cstruct | typedecl | callback | ffn
owned       = "type" TYPE "=" "owned" TEXT "release" TEXT [ "never" "blocks" [ origin ] ]
cstruct     = "type" TYPE "=" "struct" TEXT "{" { IDENT ":" type [ "=" TEXT ] NL } "}"
callback    = "callback" TYPE "(" [ params ] ")" [ "->" type ] "=" TEXT { NL cbclause }
cbclause    = IDENT [ "." ( "ptr" | "len" ) ] "=" TEXT
            | ( "during" ( "call" | "library" ) | "on" "thread" ) [ origin ]
cvariant    = TYPE [ "=" [ "-" ] INT ]          (variants in a contract)
ffn         = "fn" IDENT "(" [ params ] ")" [ "->" rtype ] NL
              "=" TEXT { NL fclause [ origin ] }
fclause     = "result" ftest "->" TYPE [ "." TYPE ]
            | "sets" IDENT "." "len" "=" "result"
            | "throws" TYPE | "nothrow" | "never" "blocks"
            | ( "nul" | "traps" ) "->" TYPE "." TYPE
            | "timeout" INT "ms" "->" TYPE "." TYPE
            | "no" "library" "callbacks"
            | "requires" expr | "ensures" expr
ftest       = "negative" | "zero" | "nonzero" | "null" | "false"
origin      = "from" ( "type" | "annotation" | "docs" | "inferred" )
```

---

## 19. Complete examples

### 19.1 RTP receiver

`src/rtp/receiver.api.blz`

```
error RecvError { Short, BadVersion, UnknownSession, TooManySessions, BufferFull }

table sessions: Session[max 64] {
  ssrc:     U32
  next_seq: Wrap[U16]
  lost:     Count
}

table packets: Packet[max 2048] {
  session:    SessionId
  seq:        U16
  arrived_us: U64
  payload:    Bytes[max 1400]
}

/// Registers a stream. The first expected sequence number is `first_seq`.
fn open(ssrc: U32, first_seq: U16) -> SessionId or RecvError
  writes sessions

/// Parses one datagram and stores it for its session.
fn accept(buf: Bytes[max 1412], now_us: U64) -> PacketId or RecvError
  writes packets, sessions

/// Drops packets older than `max_age_us`. Returns how many were dropped.
fn expire(now_us: U64, max_age_us: U64) -> Int in 0..=2048
  writes packets

example "a packet for a known session is stored" {
  let sid = open(7, first_seq: 100) else fail
  let pid = accept([0x80, 0, 0, 100, 0, 0, 0, 0, 0, 0, 0, 7, 0xAA], now_us: 5) else fail
  let p = packets.get(pid) else fail
  expect p.session == sid
  expect p.payload.len == 1
}
```

`src/rtp/receiver.blz`

```
fn open(ssrc: U32, first_seq: U16) -> SessionId or RecvError {
  return sessions.insert(Session { ssrc, next_seq: first_seq, lost: 0 })
    else fail TooManySessions
}

fn accept(buf: Bytes[max 1412], now_us: U64) -> PacketId or RecvError {
  if buf.len < 12 { fail Short }
  if buf[0] >> 6 != 2 { fail BadVersion }

  let seq: Wrap[U16] = read_be(buf, at: 2)
  let ssrc: U32 = read_be(buf, at: 8)
  let sid = sessions.find(.ssrc == ssrc) else fail UnknownSession

  let s = sessions.edit_at(sid)
  s.lost = s.lost + bits(seq - s.next_seq)
  s.next_seq = seq + 1

  return packets.insert(Packet {
    session: sid, seq: bits(seq), arrived_us: now_us, payload: buf[12..]
  }) else fail BufferFull
}

fn expire(now_us: U64, max_age_us: U64) -> Int in 0..=2048 {
  if max_age_us > now_us { return 0 } // nothing is that old yet
  let cutoff = now_us - max_age_us
  return packets.remove_where(.arrived_us < cutoff)
}
```

`src/rtp/receiver.test.blz`

```
test "a short datagram is rejected" {
  let _r = accept([0x80, 0, 0], now_us: 0) else |e| {
    expect e == Short
    return
  }
  fail
}

test "loss is counted from the sequence gap" {
  let sid = open(7, first_seq: 100) else fail
  let _a = accept([0x80, 0, 0, 103, 0, 0, 0, 0, 0, 0, 0, 7], now_us: 0) else fail
  let s = sessions.get(sid) else fail
  expect s.lost == 3
  expect s.next_seq == 104
}
```

### 19.2 Configuration from the environment

`src/config.api.blz`

```
enum LogLevel { Debug, Info, Warn, Error }

type Config {
  api_url:   Text[max 256]
  port:      Int in 1024..=65535
  log_level: LogLevel
}

error ConfigError {
  Missing(Text[max 32])
  BadValue(Text[max 32])
}

fn load(env: Env) -> Config or ConfigError

example "port falls back to the default when absent" {
  let cfg = load(Env.of([("APP_API_URL", "https://example.test")])) else fail
  expect cfg.port == 8443
  expect cfg.log_level == Info
}
```

`src/config.blz`

```
const DEFAULT_PORT: Int in 1024..=65535 = 8443

fn load(env: Env) -> Config or ConfigError {
  let api_url: Text[max 256] = env.parse("APP_API_URL")
    else fail Missing("APP_API_URL")

  let port: Int in 1024..=65535 = env.parse("APP_PORT") else |e| match e {
    Absent  -> DEFAULT_PORT
    Invalid -> fail BadValue("APP_PORT")
  }

  let log_level: LogLevel = env.parse("APP_LOG_LEVEL") else |e| match e {
    Absent  -> Info
    Invalid -> fail BadValue("APP_LOG_LEVEL")
  }

  return Config { api_url, port, log_level }
}
```

`src/config.test.blz`

```
test "a malformed port is an error, not the default" {
  let env = Env.of([("APP_API_URL", "https://example.test"), ("APP_PORT", "abc")])
  let _cfg = load(env) else |e| {
    expect e == BadValue("APP_PORT")
    return
  }
  fail
}
```

`src/main.blz`

```
use config

fn main(sys: System) -> Exit {
  let cfg = config.load(sys.env) else |e| {
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
  sys.stdout.write_line(cfg.api_url)
  return Exit.Success
}
```

### 19.3 Recursive sum over a tree

`src/tree.api.blz`

```
error TreeError { StaleNode, TooDeep, Overflow }

table nodes: Node[max 4096] {
  value: I32
  left:  NodeId?
  right: NodeId?
}

fn add(value: I32, left: NodeId?, right: NodeId?) -> NodeId or Full
  writes nodes

fn sum(id: NodeId) -> I64 or TreeError
  reads nodes
  recurses max 64 else TooDeep

example "sum of a three-node tree" {
  let l = add(2, left: none, right: none) else fail
  let r = add(3, left: none, right: none) else fail
  let root = add(1, left: some(l), right: some(r)) else fail
  let total = sum(root) else fail
  expect total == 6
}
```

`src/tree.blz`

```
fn add(value: I32, left: NodeId?, right: NodeId?) -> NodeId or Full {
  return nodes.insert(Node { value, left, right })
}

fn sum(id: NodeId) -> I64 or TreeError {
  let n = nodes.get(id) else fail StaleNode

  let l = match n.left {
    some(c) -> sum(c)?
    none    -> 0
  }
  let r = match n.right {
    some(c) -> sum(c)?
    none    -> 0
  }

  let children: I64 = narrow(l + r) else fail Overflow
  return narrow(children + n.value) else fail Overflow
}
```

---

## 20. Open questions

1. **Generics. Answered** (7.4, 7.5): types, capacities, what a type must
   have, and functions written where they are passed. Open: a record that holds a
   growable list, without which a map or a queue has a capacity; and arithmetic
   on a capacity, `max 2 * N`.
2. **Proof strength. Measured, answered for now.** 33 true contracts
   (`internal/testdata/proven/contracts`) are proven and 23 false ones
   (`internal/testdata/unproven/contracts`) rejected. Out of reach: invariants outside
   the inferred forms (5.1), facts about all elements of a collection, and
   nonlinear facts the solver cannot settle in a second. Each is rejected,
   never accepted: the cost is a check to add, not a wrong program.
3. **Concurrency. Answered.** Tasks, channels and `select` (13.1 to
   13.6): Go's model without shared memory, with a deadline on every wait.
   There were pipelines too, a graph of stages with a grammar, sources and
   queues of their own; tasks, `std.os` and `std.net.udp` do the same, so
   they are gone.
   Still open there: `blaise audit` listing the tasks and channels of a program.
4. **Foreign isolation. Answered for libraries without handles.** The
   `process` import mode (section 14) runs a library so that its failures
   become an error variant. Still open: owned handles (a handle would be an
   index into the child, valid until it is restarted), callbacks into
   isolated code, and a `process` child shared
   between libraries.
5. **Text. Building answered; formatting open.** `t.append(s)` (4.3) builds
   text, `describe` (17) renders values. Not designed: padding, other number
   bases, templates.
6. **Size limits.** Large `match` tables and state machines may need an
   exemption form.
7. **Width of nested fixed-width arithmetic. Answered by types.** Sequence
   numbers are `Wrap[U16]`, so `seq - s.next_seq` is modulo 2^16 wherever it
   appears, and `lost` is a `Count` that takes the gap through `bits`
   (4.1.1). `internal/testdata/run/features/src/width.test.blz` is the regression test.
