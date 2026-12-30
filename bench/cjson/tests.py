"""Writes bench/ports/cjson/src/json/cases.test.blz, a module of the test build
only, from cJSON's own example tests.

usage: tests.py <cJSON checkout> <cases.test.blz>

tests/parse_examples.c parses each file of tests/inputs as a C string,
prints it with cJSON_Print and compares the text with the .expected file
beside it; test6 and test12 must fail, at a given offset.
"""

import pathlib
import sys

HEAD = '''// Tests of the port: the files of cJSON's tests/inputs, held to what its
// own tests expect. Written by bench/cjson/tests.py. A module of the test
// build only.

use json.chars
use json.printer
use json.tree

/// The input and the output of a test, kept off the stack.
type Io {
  src: Bytes[max 16777216]
  out: Bytes[max 16777216]
}

/// Where cJSON_Minify writes.
type Scratch {
  bytes: Bytes[max 16777216]
}

state io: Io = Io { src: [], out: [] }

state scratch: Scratch = Scratch { bytes: [] }

/// Adds `text` to the input of the test. Fails when the input is full.
fn feed(text: Bytes[max 1024]) -> or Full
  writes io
{
  io.src.append(text)?
}

/// Parses the input and prints it back with tabs into `io.out`.
fn reprint() -> or tree.JsonError
  writes io, tree.nodes, tree.store
{
  let doc = tree.parse(io.src)?
  printer.print(doc.root, formatted: true, out: io.out)?
  tree.delete(doc.root)?
}

/// Whether the output holds `text` at `from`.
fn printed(from: Int in 0..=16777216, text: Bytes[max 1024]) -> Bool
  reads io
{
  for i in 0..text.len {
    let b = io.out.get(from + i) else return false
    if b != text[i] { return false }
  }
  return true
}

/// Where parsing the input fails; -1 when it does not. Fails when the
/// parser stopped for a reason that is not in the input (no room left, a
/// stale value), or when the parsed document cannot be removed.
fn fails_at() -> Int in -1..=16777216 or tree.JsonError
  writes io, tree.nodes, tree.store
{
  let doc = tree.parse(io.src) else |e| {
    if e == NoRoom || e == Stale || e == Missing { fail e }
    return tree.error_position()
  }
  tree.delete(doc.root)?
  return -1
}
'''


def literal(data: bytes) -> str:
    return "[" + ", ".join(f"0x{b:02X}" for b in data) + "]"


def feed(data: bytes) -> str:
    return "".join(f"  feed({literal(data[i:i + 512])}) else fail\n" for i in range(0, len(data), 512))


def expect(data: bytes) -> str:
    lines = [f"  expect printed({i}, text: {literal(data[i:i + 512])})\n" for i in range(0, len(data), 512)]
    return "".join(lines) + f"  expect io.out.len == {len(data)}\n"


def main() -> None:
    root = pathlib.Path(sys.argv[1]) / "tests" / "inputs"
    out = [HEAD]
    for n in (1, 2, 3, 4, 5, 7, 8, 9, 10, 11):
        # cJSON_Parse hands the parser the string with its zero byte.
        text = (root / f"test{n}").read_bytes().split(b"\0")[0] + b"\0"
        want = (root / f"test{n}.expected").read_bytes().split(b"\0")[0]
        out.append(f'test "test{n} is parsed and printed" {{\n'
                   + feed(text) + "  reprint() else fail\n" + expect(want) + "}\n")
    six = (root / "test6").read_bytes().split(b"\0")[0] + b"\0"
    out.append('test "test6 is not parsed, and the error is at its start" {\n'
               + feed(six) + "  let at = fails_at() else fail\n  expect at == 0\n}\n")
    twelve = b'{ "name": \0'
    out.append('test "test12, cut short, is not parsed, and the error is at its end" {\n'
               + feed(twelve) + f"  let at = fails_at() else fail\n  expect at == {len(twelve) - 1}\n}}\n")
    pair = b'["\\uDD0\\\\"]'
    out.append('test "an escape that runs into the closing quote is taken as the original takes it" {\n'
               + feed(pair) + "  reprint() else fail\n" + expect(b'[""]') + "}\n")
    loose = b'{ "a" : 1, /* x */ "b c" : 2 } // end'
    out.append('test "minify drops white space and comments, not what is in a string" {\n'
               + feed(loose) + "  chars.minify(io.src, out: scratch.bytes) else fail\n  io.out.append(scratch.bytes) else fail\n"
               + expect(b'{"a":1,"b c":2}') + "}\n")
    pathlib.Path(sys.argv[2]).write_text("\n".join(out))


main()
