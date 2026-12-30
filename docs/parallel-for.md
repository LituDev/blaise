# `parallel for`: how a part gives its result

How the form was chosen. **Form A was taken, with `in order` between the two
blocks**; SPEC 9.1 says what it does, and is right where this differs. It is built. The
examples are a game with many cells, a sum and an image filter.

The functions called in the loops (`move`, `grow_old`, `meet`, `total`, `soften`)
were first written with an ordinary `while` cutting the lists: they are proven and
their tests pass.

## In short

- Most loops need no result form at all: they write into their own part.
- Three forms for the others: **A**, a second block run for each part in order;
  **B**, the loop gives a list with one value for each part; **C**, a total that
  each part has a copy of.
- **Recommended: A.** It is the only one that works for a list of any length with
  memory known at build, for a sum as for events.
- Writing the examples showed four holes in the rules, listed at the end. They needed
  an answer whichever form was chosen.

## The game

Lists side by side, as they lie in memory:

```
const MOST: U32 = 16_384

type World {
  n:     Int in 0..=16384          // cells in use
  speed: F32
  x:     Array[F32, MOST]
  y:     Array[F32, MOST]
  dx:    Array[F32, MOST]
  dy:    Array[F32, MOST]
  r:     Array[F32, MOST]
  age:   Array[U32, MOST]
  rng:   rand.Random
}

type Grid {                        // cells by square of the map
  start: Array[Int in 0..=16384, STARTS]
  cells: Array[Int in 0..=16383, MOST]
}

type Eaten { by: Int in 0..=16383  cell: Int in 0..=16383 }

error GameError { Full }

state world: World = ...
state grid: Grid = ...
state log: Log = ...               // eaten: List[Eaten, max 4096]
```

## What a part is

`part` is not a value. It cannot be stored, returned or passed whole. It has:

| Written | What it is |
|---|---|
| `part.x` | the part of the list `world.x`: a `View`, `inout` when the list can be changed |
| `part.at`, `part.end` | where the part starts and ends in the whole list |
| `part.number` | 0 for the first part, 1 for the next |

A list is called by its last name: `world.x[0..n]` is `part.x`. Two lists with the
same last name need one given: `split(now.x, next: later.x, size: 1024)`.

So the `move(part, speed: world.speed)` of the first sketch becomes
`move(part.x, y: part.y, ...)`. For `move(part)` a parameter would need a type
for "several views together", which the language does not have.

## Loops with no result

**Movement.** Each cell changes its own place.

```
let n = world.n
parallel for part in split(world.x[0..n], world.y[0..n], world.dx[0..n], world.dy[0..n], size: 1024) {
  move(part.x, y: part.y, dx: part.dx, dy: part.dy, speed: world.speed)
}

fn move(x: inout View[F32], y: inout View[F32], dx: View[F32], dy: View[F32], speed: F32)
  requires y.len == x.len && dx.len == x.len && dy.len == x.len
```

- *To prove:* `n` is within each list; the lists cut together have one length;
  `move`'s `requires`, which hold because `split` cuts at the same places; the
  body writes nothing but `part` and its own variables.
- *Hard:* with `List` in place of `Array`, that `x.len == y.len` is forgotten after
  every call that writes `world`, so an `if` comes before each loop. Arrays with a
  count, as here, need none.

**Ageing**, with chance.

```
let seed = rand.uint64(world.rng)
parallel for part in split(world.age[0..n], world.r[0..n], size: 1024) {
  var rng = rand.new(seed ^ part.number)
  grow_old(part.age, r: part.r, rng)
}
```

- *To prove:* the same. `world.rng` cannot be used in the body, since it would be
  changed by every part.
- *Hard:* nothing for the checker. For the writer: with `seed + 1` for the next
  frame, part 1 of this frame and part 0 of the next would draw the same
  numbers. The seed is therefore drawn from the world's generator each time. A
  function of `std.math.rand` that takes the seed and the part's number would make
  this hard to get wrong.
- The part size is part of the result here: with 512 in place of 1024 other
  cells shrink. The number of cores still changes nothing.

**An image filter.** It reads around each pixel, so it writes into a second image.

```
parallel for part in split(out, size: 65536) {
  soften(picture, width, from: part.at, out: part.out)
}

fn soften(picture: View[U8], width: Int in 1..=65535, from: Int in 0..=2147483647, out: inout View[U8])
  requires from + out.len <= picture.len
```

- *To prove:* `part.end <= out.len`, which `split` gives, and `out.len ==
  picture.len`, from an `if` before the loop.
- *Hard:* a part that is whole rows. `part.at / width` as a row, and
  `row * width + column` within the image, are products of two variables, which
  the solver may not settle. `soften` avoids them: it goes by the pixel's index
  and looks up and down with `at - width` and `at + width`.

**One result for each element** needs no form either: the result is a list, split
like the others. "Who eats this cell" can be `part.eaten_by[i] = j`, and an
ordinary loop reads it afterwards.

## Loops with a result

Two are enough to compare. **Collisions**: each part looks at its cells and all
their neighbours, and finds from 0 to 256 events. **A sum**: each part gives one
number.

A collision reads the place of every cell, so `x` and `y` cannot be split: a part
would not see its neighbours. What is shared out is the numbers of the cells.
`split` therefore needs to take a range:

```
parallel for part in split(0..n, size: 256) {
  meet(part.at, end: part.end, found)
}

fn meet(from: Int in 0..=16384, end: Int in 0..=16384, found: inout List[Eaten, max 256]) -> or GameError
  requires end <= MOST
  reads    world, grid
```

Nothing of `world` is split, so `meet` may read all of it by name. That matters: a
function takes six parameters at most, and passed one by one its lists would be
eight.

### Form A: a second block, in order

```
parallel for part in split(0..n, size: 256) {
  var found: List[Eaten, max 256] = []
  meet(part.at, end: part.end, found)?
  found
} in order |found| {
  log.eaten.append(found) else fail Full
}
```

```
var sum = 0.0
parallel for part in split(xs, size: 4096) {
  total(part.xs)
} in order |mine| {
  sum = sum + mine
}
```

The value of the first block is its last expression, as of any block (SPEC 9). The
second block is run once for each part, one at a time, in the order of the
parts, by the thread that wrote the loop. It is ordinary code of the function: it
changes its variables and states, and can fail.

- *To prove:* the first block ends in a value on every path; the second does not
  write anything the first reads, and does not touch what is split. The second may
  start while later parts still run, so without this the answer would depend on
  time.
- *Memory:* a fixed number of results wait for their turn, in
  the frame of the function: as many as fit in 4 KiB, from 32 to 256. That is
  32 KiB for the events, 4 KiB for the sum. It
  counts against `stack_max` like any variable, and does not grow with the list. A
  part does not start while there is no room for its result. The next part in
  order always has room, so the loop cannot stop.
- *A failure:* the second block has run for every part before the first that
  failed, and for none after. What a program sees of it is what an ordinary loop
  would have left. The split lists are different: every part ended, so later
  parts have been changed.
- *Hard:* the rule on what the second block writes is by whole state across a
  call (SPEC 10.3): a body that calls `meet`, which reads `world`, forbids a
  second block that writes any field of `world`. Here the log is a state of its own.
- *The danger is in reading it:* the second block can be taken for "once, when all
  is done". The word between the blocks has to prevent it. See below.

### Form B: the loop gives a list

```
let all: List[List[Eaten, max 256], max 64] = parallel for part in split(0..n, size: 256) {
  var found: List[Eaten, max 256] = []
  meet(part.at, end: part.end, found)?
  found
}
for found in all { log.eaten.append(found) else fail Full }
```

```
let sums: List[F64, max 1024] = parallel for part in split(xs, size: 4096) { total(part.xs) }
var sum = 0.0
for mine in sums { sum = sum + mine }
```

- *To prove:* the number of parts fits the list: 16,384 cells by 256 is 64. There
  is no rule about a second block, since what follows is an ordinary loop, after
  all the parts.
- *Memory:* a result for every part, at once: 64 KiB for the events, twice A's, and
  it grows with the list.
- *Hard:* a list with no bound. `total(xs: View[F64])` takes up to 2^31 numbers, so
  524,288 parts: the sum above is refused unless `xs.len <= 4_194_304` is
  known. The way out is a growable list, and then a sum can fail with `NoMemory`.
- *For it:* no new word, and nobody can misread when the second loop runs.
- *Against it:* the type of the list, which the writer must work out and
  change with the part size. A loop becomes an expression, which none is today.

### Form C: a total, and how to join two

```
var sum = 0.0
parallel for part in split(xs, size: 4096) into sum with add {
  sum = sum + total(part.xs)
}

fn add(a: inout F64, b: F64) { a = a + b }
```

```
var found: List[Eaten, max 4096] = []
parallel for part in split(0..n, size: 256) into found with join {
  meet(part.at, end: part.end, found)?
}

fn join(all: inout List[Eaten, max 4096], more: List[Eaten, max 4096]) -> or GameError {
  all.append(more) else fail Full
}
```

In the loop `sum` is a copy of the part's own, which starts as the variable was
before the loop. After it the copies are joined in order.

- *To prove:* the function given has the right type and touches no state.
- *Hard:* the start. If `sum` was 10 before the loop, each part starts at 10 and
  the answer is wrong, with no error. The checker would have to prove that the
  start changes nothing when joined, which it cannot for a function in general,
  nor for floats at all.
- *Memory:* each copy has the size of the whole result. The events take 16 KiB a
  part where 1 KiB is enough. (`meet` would take the larger list too.)
- *Hard to read:* `sum` in the body looks like the variable outside and is not.
- *For it:* the shortest for a sum.

### Side by side

| | A, second block | B, a list | C, a total |
|---|---|---|---|
| New to learn | a block and its rule | a loop that is an expression | `into`, `with`, a copy with the same name |
| List of any length | yes | only with `NoMemory` | yes |
| Memory for the events | 32 KiB, fixed | 64 KiB, grows | the whole result for each part kept |
| Writes a state directly | yes | in a loop after | no, in code after |
| Can be wrong with no error | no | no | yes, by its start |
| Can be misread | "once, at the end" | no | the variable is not the one outside |
| Work for the compiler | most | least | middle |

## Recommendation

**Form A**, and with it:

1. `part.x`, `part.at`, `part.end`, `part.number` as above.
2. `split` takes a range as well as lists.
3. No `continue` of the loop itself, as there is no `break`: a part that ended
   early would have no value. Loops inside the body have both as usual.
4. `fail` and `?` in both blocks. They end the function, once every part has ended.
5. Everything the two blocks may not do is an error of the compiler, with the name
   of the variable or the path of calls.

If A's rule on the second block is judged too much to learn, B is the one to
take, with sums over long lists as its price. C should not be taken: it is the only
one that gives a wrong number silently.

**The word.** Eight readers who did not know the language (Haiku, no other text)
were shown a loop of three parts, half with `then`, half with `in order`, and asked
how many times the second block runs, when, and in what order.

| | Runs once for each part | In the order of the parts |
|---|---|---|
| `} then \|mine\| {` | 4 of 4 | 0 of 4: all said the order is not given |
| `} in order \|mine\| {` | 4 of 4 | 4 of 4 |

So `in order`. The two are words only there, not keywords.

## Holes in the rules

Found by writing the examples. Each could make a result depend on the number of
cores, or break a guarantee, and no rule covered it. The compiler refuses all four, as proposed.

| Hole | Proposed |
|---|---|
| **Growable lists.** `heap_max` is for the whole program. Eight parts that each hold a list can pass it where one at a time would not: `NoMemory` on some machines only. | The body makes and grows none. Bounded lists only. |
| **Channels.** `take`, `closed` and `close` do not wait, so "may not wait" allows them. What they give depends on the order. | No channel operation at all in the body. |
| **The clock**, and the other capabilities. The same. | The body uses no capability. This covers printing too. |
| **C libraries.** One that never blocks may still keep a state of its own, and several threads would be in it. For tasks, `C028` gives a library to one task. | Only the contracts of the standard library that keep no state. |

"The body writes no state" holds for every function it reaches, by their `writes`.

And one limit that is no hole: "of the split list it sees only its own part" is
stricter than needed when no part changes the list. Splitting a range covers that
need, so the rule can stay simple.

## Not in the first version

- Building the grid in parallel. Two parts can put cells in the same square, so it
  takes counts for each part and sums over them. One thread builds it for now.
- Index proofs, so that a part could write outside its own piece.
- Parts that are whole rows of an image, with the row known to the checker.
