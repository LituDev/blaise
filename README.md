<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/logo/dark.svg">
    <img src="docs/logo/light.svg" alt="Blaise" width="360">
  </picture>
</p>

<p align="center">
  A small systems language whose compiler proves your code is safe, or refuses it.
</p>

Blaise has no garbage collector and no pointers. It compiles to C++, runs at
about the speed of C, and is designed to be written by a language model and
reviewed by a person.

In a program that compiles, the code written in Blaise has no out-of-bounds
access, no integer overflow, no division by zero, no null or uninitialised
read, no use-after-free, no unhandled failure, no stack overflow and no data
race. [SPEC.md](SPEC.md) section 1 says how each is obtained, and what is not
guaranteed: that the program ends, that its logic is right, and what foreign
code does.

> **An alpha.** Nobody runs it in production, nobody from outside has audited it, and
> a later version may break your programs. See [What the proofs rest
> on](#what-the-proofs-rest-on) and [Status](#status).
>
> To try it, build without `--release`. If the compiler proved something wrong, the
> program then stops with a message; please [open an
> issue](https://github.com/LituDev/blaise/issues). With `--release` the proofs are
> trusted, and it may go on in silence.

<p align="center">
  <a href="examples/ink"><img src="docs/ink.jpg" alt="Swirls of coloured ink with thousands of small lights" width="760"></a>
  <br>
  <a href="examples/ink">examples/ink</a>: 921,600 cells of fluid on every core with <code>parallel for</code>, and
  20,000 fireflies, a task each.
</p>

## What it looks like

Part of a rate limiter, where `...` stands for the rest:

```
/// Spends `cost` tokens from the bucket of `key`. A key seen for the first
/// time starts with a full bucket.
fn admit(key: U32, cost: Int in 1..=100, now_us: U64) -> Bool or LimitError
  writes clients {
  let id = match clients.find(.key == key) {
    some(found) -> found
    none        -> {
      clients.insert(Client { key, tokens: MAX_TOKENS, updated_us: now_us })
        else fail TooManyClients
    }
  }
  let c = clients.edit_at(id)
  ...
}
```

- Integers are ranges, checked at compile time against the range of where they go.
- `clients` is a table with a fixed number of rows. Using a row's ID after the row is gone is an
  error to handle, not a crash.
- A failure cannot be ignored: pass it on, handle it, or it does not compile.

### Many things at once

- `go light` starts a task that takes only the memory it needs, and thousands of them share the
  cores. [examples/hello](examples/hello) is a whole HTTP server made of them, in 44 lines.
- `go heavy` gives a task a thread of its own, for long calculations and for C that blocks.
- `parallel for` spreads a loop over the cores, with the same result however many there are.
- Tasks pass values through channels and share nothing that one of them writes. One that nobody
  waits for does not compile.

## Why

People and models both make mistakes, and most languages let them through, because a
compiler that refuses your program forty times is unbearable to a person. It isn't to a
model, which reads the error and tries again in seconds. A person reads the public side of each
module, a file of its own; the compiler proves the rest, or refuses it.

## Getting started

**[Install it](docs/install.md)** on Linux, macOS or Windows: one program to fetch, a C++
compiler and [z3](https://github.com/Z3Prover/z3). From the source, with Go 1.27.2 or later, it is
`go build -o blaise ./cmd/blaise`.

A new program is two files:

```toml
# hello/project.toml
name      = "hello"
kind      = "bin"
stack_max = 262144
```

```
// hello/src/main.blz
fn main(sys: System) -> Exit {
  sys.stdout.write_line("hello")
  return Exit.Success
}
```

```bash
blaise build --release hello
```

The program is then `hello/generated/hello`. Some modules and examples also need
OpenSSL, SQLite, SDL3 or Opus.

| Command | What it does |
|---|---|
| `blaise check` | Parse, type-check and prove |
| `blaise build [--release] [--target windows]` | Emit C++ and compile it |
| `blaise test` | Build and run the examples and tests |
| `blaise fmt` | Canonical formatting |
| `blaise doc`, `blaise summary std` | Look up a declaration, or a whole library |
| `blaise import` | Draft a contract from a C header |

`blaise` alone lists the others.

## Writing it with a coding agent

Copy [tools/skills/blaise](tools/skills/blaise/SKILL.md) to `.agents/skills/` in your project (Codex,
GitHub Copilot, Gemini CLI) or to `.claude/skills/` (Claude Code). With any other model, paste
what `blaise context` prints: the language and its tools in one text.

## How fast it is

**About as fast as C.** Of 13 jobs of known C libraries, each ported to Blaise and compiled with clang
like the original, 8 are at least as fast and 5 are 4 to 18% slower.

**A small HTTP server is level with hyper and nginx**, each in its best setup, with nothing to set
in Blaise. Requests a second with 1,000 connections:

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/pictures/http-dark.svg">
    <img src="docs/pictures/http-light.svg" alt="One core: Blaise 306k, hyper 306k, nginx 255k, Go 143k. Four cores: Blaise 1.13M, hyper 1.08M, nginx 1.02M, Go 493k." width="680">
  </picture>
</p>

It sends "Hello, World!", so this says little of a real site. [docs/benchmarks.md](docs/benchmarks.md)
has every table, how it was measured and what the numbers hide.

## With C and C++

A Blaise program calls C and C++ through a contract file that a person reviews. The other way, a
project of kind `lib` comes out as one object file and one C header
([SPEC.md](SPEC.md) section 14.1).

## Memory

By default everything has a declared capacity, and `blaise summary` prints the total. A list
without `max` grows on the heap, has one owner, and running out of memory is an error to handle.

## What the proofs rest on

A proof is about the code written in Blaise. It is worth no more than what it stands on: the
compiler and z3, some 10,000 lines of C++ that are tested and not proved (lists, tasks,
sockets), the contracts of C libraries, which Blaise believes, OpenSSL, the C++ compiler and the
system.

## Status

| Runs on | |
|---|---|
| **Linux** x86-64 | tested with g++ and clang |
| **macOS** on ARM | tested with clang |
| **Windows** x86-64 | tested, with MinGW-w64. Programs can also be built for it on Linux or macOS with `--target windows` |

- **The least tried:** `go light`, `parallel for` and the HTTP server, which speaks HTTP/1.1 and
  HTTPS and not HTTP/2.
- **May change:** the syntax and the standard library's names. The
  [library](std/src/std) follows Go's ([docs/go.md](docs/go.md)).
- **No packages yet, on purpose:** each change of the language would break them.

## Where things are

| Folder | What is in it |
|---|---|
| [docs](docs) | Guides and measurements. The language itself is in [SPEC.md](SPEC.md) |
| [examples](examples/README.md) | Thirty-six programs, from a rate limiter to a 3D game |
| [std](std/src/std) | The standard library |
| [bench](bench) | The comparisons with other programs |
| [tools](tools) | [Colours for Visual Studio Code](tools/vscode/README.md), the skill, and scripts |
| [cmd](cmd/blaise), [internal](internal) | The compiler |

## License

[MIT](LICENSE). Some examples and parts of the library are ports of other
people's work: [THIRD_PARTY.md](THIRD_PARTY.md) has their licenses.
