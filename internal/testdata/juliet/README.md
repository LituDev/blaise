# Juliet cases ported to Blaise

200 cases of the NIST **Juliet Test Suite for C/C++ v1.3** (SARD, September
2017), each ported as a pair: the faulty function (`_bad`) and a healthy one
(`_good`). Juliet is a work of the US government and in the public domain;
only the ports are here, not the suite. It is downloaded from

<https://samate.nist.gov/SARD/downloads/test-suites/2017-10-01-juliet-test-suite-for-c-cplusplus-v1-3.zip>.

| Where | What |
|---|---|
| `cases.tsv` | one row per case: name, flaw class, CWE, Juliet file, verdict, files, note |
| `../unproven/juliet/` | the faulty functions that `blaise check` rejects, with `expected.txt` |
| `../run/juliet/` | the healthy functions and their tests, and the faulty functions that compile, each with a test of what then happens |
| `gen/` | the scripts all of it was written by |

192 faulty functions are rejected by `blaise check`. Both projects set the
opt-in manifest key `loop_max = 1000`, which is what rejects the two CWE-400
cases; every other loop here is within it. Eight compile:

- CWE-415, double free (6). `free` is `t.drop(id)`, which has no failure, and
  a second drop of a stale ID does nothing: accepted, and harmless. One test
  shows that a stale ID cannot free the row that has since taken its slot.
- CWE-369 on floats (2). Dividing a float by zero is defined; the conversion
  of the quotient to an integer is what has to be handled.

A failure cannot be discarded, so a healthy function passes its failure on,
reports it by name (`else |e| return describe(e)`, where Juliet's fix prints
a message), or has an `else` the checker proves is never taken (an append
into a buffer that has room). `blaise audit` lists those as `never`.

To write it again: `python3 gen/gen.py <Juliet testcases dir> <repo>`,
`blaise fmt` on the two projects, `go test ./internal/check -run
TestCheckUnproven/juliet -update`, then `python3 internal/testdata/juliet/gen/manifest.py`
from the repository root.

A case is named after its Juliet file: `CWE121_Stack_Based_Buffer_Overflow__CWE129_fgets_01.c`
is `cwe121_cwe129_fgets_01`, and every function carries a `// Juliet:` line
with the file name. The verdict column is the diagnostic code that rejects
the faulty function, or `run` when it compiles.

`go test ./...` covers it: `TestCheckUnproven` holds the faulty projects
to `expected.txt`, `TestRunProjects` checks, builds and runs the healthy ones,
and `TestJulietManifest` holds `cases.tsv` to both.

## How a case is ported

Juliet builds its cases from a *source* of tainted data and a *sink* that
misuses it. The ports keep that shape.

| Juliet source | In Blaise |
|---|---|
| `fgets` + `atoi` | a `Text[max 14]` parameter, read by `input.atoi` |
| `fscanf` | a parameter of the type read |
| `connect_socket` (`recv` + `atoi`) | a `Bytes[max 14]` parameter, read by `input.atoi_bytes` |
| `rand` | a seed, through `input.rand_*` |
| `large`, `max`, `min`, `negative`, `zero`, `fixed` | the same literal |

| C | In Blaise |
|---|---|
| stack array | `Array[T, N]`, or a bounded `List`/`Bytes`/`Text` |
| `malloc`ed array | a growable `List[T]` |
| `malloc`/`free` of one object, and its pointer | a table row and its ID |
| a pointer that may be `NULL` | an optional |
| a pointer before its buffer (`buf - 8`) | a negative base offset |
| a C string | text, or bytes with a `NUL` where the terminator is the flaw |
| a return value that signals failure | a result (`T or E`) |
| `assert(c)` | `requires c` |

The healthy function is Juliet's `goodB2G` (bad source, fixed sink) where it
has one, otherwise `goodG2B`. In a few cases Blaise asks for more than
Juliet's fix does, and the note column says so.

## Not ported

Flow variants 02 to 84 repeat variant 01 behind different control flow, and
`listen_socket`, `alloca`, `memmove`, `wchar_t`, `long` and `class` variants
come out as the same Blaise text as their `connect_socket`, `declare`,
`memcpy`, `char`, `int64_t` and `struct` siblings. CWEs with nothing to port
to: format strings (134), injection (78, 90), paths and files (23, 36, 377),
`free` of what was not allocated or not at its start (590, 761), mismatched
allocators (762), leaks (401), pointer arithmetic and type confusion (468,
469, 588, 843), cryptography, privileges, signals and threads.
