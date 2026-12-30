---
name: blaise
description: Write, change, test and debug programs in Blaise, a small systems language whose compiler proves the absence of overflows, out-of-bounds accesses and unhandled failures. Use whenever a task involves .blz, .api.blz, .test.blz or .contract files, a project.toml with stack_max, the `blaise` command, a V0xx or C0xx diagnostic from it, or a request to write or port something in Blaise.
---

# Blaise

Blaise looks like Rust or Swift and is neither. You have not seen enough of
it to write it from memory: guessed syntax and guessed library names are the
main cause of failed builds.

## Before the first line

1. Run `blaise context` and read all of it. It is the whole language, in short,
   and it matches the compiler installed. It is longer than many tools show at
   once: write it to a file and read that to the end.
2. In an existing project, run `blaise summary --dir <project>`.
3. For each thing you need from the library, run `blaise summary std` for the
   module names, then `blaise summary std.<module>` for its functions, or
   `blaise doc strconv.atoi` for one. Do this before you write the call.

If `blaise` is not on the PATH, ask where it is. In a clone of its
repository, `go build -o blaise ./cmd/blaise` makes it. It needs `z3` and a
C++20 compiler.

## A new project

```
app/
  project.toml
  src/main.blz
  src/main.test.blz      tests of main.blz
```

```toml
name      = "app"
kind      = "bin"
stack_max = 262144
```

```
fn main(sys: System) -> Exit {
  sys.stdout.write_line("hello")
  return Exit.Success
}
```

A module with state, errors and tests is written out whole in `blaise context`;
copy its shape. Tests go in the `.test.blz` and never in the `.blz`.

Put logic in functions that take plain values and return them, and keep
`sys` in `main` and a thin layer around it. Tests have no network, and pure
functions are the ones the compiler can prove most about.

Work beside `main` is a task: `go heavy f(...)` runs `f` on a thread of its own,
`go light f(...)` on threads shared with other tasks, for one that mostly waits.
The kind is always written; a `go` alone is refused. What a task may touch and how it is joined is in `blaise context`.

A long loop over lists is `parallel for part in split(xs, size: 1024) { ... }`: each
part sees its own piece, and what it finds goes to a second block,
`} in order |v| { ... }`, run for each part in turn. Parts too small make it slower
than an ordinary loop: measure with `BLAISE_WORKERS=1` and without.

## The loop

After every small change, not at the end:

```bash
blaise fmt app
blaise check app
blaise test app
```

`blaise build --release app` puts the program in `app/generated/`. Run it early
and again after a change of structure: it alone measures the stack the
program really uses. Write a few functions, check them, go on: one wrong idea about the language repeated
over 300 lines costs far more than ten checks.

Fix the first diagnostic first; later ones often follow from it. The table at
the end of `blaise context` gives the usual fix for each code.

## When a proof fails

The compiler is asking what happens in a case you did not write. Answer that
question:

- Test the case and fail, return or stop (`if n > MAX { fail TooBig }`).
- Or give the parameter, field or variable the range it really has.
- Or use the type that says it: `Count` for what only grows, `Wrap[U32]` for
  hashes.
- Or `narrow(x) else fail E`.

Do not make the message go away by changing what the program does: no clamp
that hides a wrong value, no error replaced by 0, no capacity raised without
a reason, no test weakened. If a true fact cannot be proven, move the
check closer to the use, or copy the value into a local first.

If the compiler crashes, or the C++ compiler reports an error in
`generated/`, that is a bug in Blaise and not in the program. Tell the user,
with the smallest source that shows it.

## Before you say it is done

- `blaise test` passes, with tests for the edge cases and for the failures.
- The program was run on real input, not only checked.
- `blaise audit app` lists the places that replace a failure or leave on one
  without using it, the library's (`<std>`) included. Each of yours should be meant.
- A server listens where it should: `net.listen(port)` is open to the whole
  network, `net.listen(port, address: "127.0.0.1")` to this machine only.
- Tell the user about the capacities you chose (`max 4096`, a table of 256
  rows) and what the program does when one is full: these are decisions
  about their program.
- What is proven is the absence of overflows, bad indices and the like, not
  that the logic is right. Do not claim more.
