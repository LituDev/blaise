"""Shared helper modules written into both Juliet projects."""

INPUT_BLZI = '''\
/// The two-int struct that Juliet's struct cases copy around.
type TwoInts {
  int_one: I32
  int_two: I32
}

/// C's atoi on a short line: an optional '-', then digits. No digits is 0;
/// a value outside I32 is 0 as well (C leaves it undefined).
fn atoi(line: Text[max 14]) -> I32

/// atoi on bytes received from a socket.
fn atoi_bytes(packet: Bytes[max 14]) -> I32

/// C's (short) cast: the low 16 bits, as Juliet's short sources compute it.
fn to_short(x: I32) -> I16

/// Juliet's RAND32() and its casts, as a fixed sequence from a seed.
fn rand_i32(seed: U32) -> I32

fn rand_i8(seed: U32) -> I8

fn rand_i16(seed: U32) -> I16

fn rand_i64(seed: U32) -> I64

fn rand_u32(seed: U32) -> U32
'''

INPUT_BLZ = '''\
fn atoi(line: Text[max 14]) -> I32 {
  var n: Int in 0..=99_999_999_999 = 0
  var neg = false
  for i in 0..line.len {
    let c = line[i]
    if i == 0 && c == 45 {
      neg = true
      continue
    }
    if c < 48 || c > 57 { break }
    if n > 2147483648 { break }
    n = n * 10 + (c - 48)
  }
  let r: I32 = narrow(if neg { -n } else { n }) else 0
  return r
}

fn atoi_bytes(packet: Bytes[max 14]) -> I32 {
  var n: Int in 0..=99_999_999_999 = 0
  var neg = false
  for i in 0..packet.len {
    let c = packet[i]
    if i == 0 && c == 45 {
      neg = true
      continue
    }
    if c < 48 || c > 57 { break }
    if n > 2147483648 { break }
    n = n * 10 + (c - 48)
  }
  let r: I32 = narrow(if neg { -n } else { n }) else 0
  return r
}

fn to_short(x: I32) -> I16 {
  let low: U16 = i32_bits(x) & 0xFFFF
  return i16_from_bits(low)
}

fn rand_i32(seed: U32) -> I32 {
  return i32_from_bits(rand_u32(seed))
}

fn rand_i8(seed: U32) -> I8 {
  let low: U8 = rand_u32(seed) & 0xFF
  return i8_from_bits(low)
}

fn rand_i16(seed: U32) -> I16 {
  let low: U16 = rand_u32(seed) & 0xFFFF
  return i16_from_bits(low)
}

fn rand_i64(seed: U32) -> I64 {
  let hi: U64 = rand_u32(seed)
  let lo: U64 = rand_u32(modular_add(seed, 1))
  return i64_from_bits((hi << 32) | lo)
}

fn rand_u32(seed: U32) -> U32 {
  return modular_add(modular_mul(seed, 1103515245), 12345)
}

test "atoi reads what C's does" {
  expect atoi("123") == 123
  expect atoi("-7") == -7
  expect atoi("") == 0
  expect atoi("12x") == 12
  expect atoi("2147483647") == 2147483647
  expect atoi_bytes([45, 53]) == -5
  expect to_short(65535) == -1
  expect to_short(32768) == -32768
}
'''

STDIO_BLZI = '''\
/// A small stand-in for the C stdio calls that Juliet's unchecked-error cases
/// make. Each call that can fail in C fails here as a result or an optional.
type Console {
  pending: Text[max 100]
  has_line: Bool
  lines: Int in 0..=4
}

error IoError { Eof, NoSpace, NotFound, Exists, Range, NoDigits }

table files: File[max 4] {
  name: Text[max 24]
  data: Text[max 100]
}

state console: Console = Console { pending: "", has_line: false, lines: 0 }

/// Put one line on standard input, for a test.
fn feed(line: Text[max 100])
  writes console

/// Create an empty file; none when the table is full.
fn create(name: Text[max 24]) -> FileId?
  writes files

/// fgets: the pending line, or Eof.
fn fgets() -> Text[max 100] or IoError
  writes console

/// fputs: fails with NoSpace once four lines are out.
fn fputs(s: Text[max 100]) -> or IoError
  writes console

/// fopen for reading: none when there is no such file.
fn fopen(name: Text[max 24]) -> FileId?
  reads files

fn fread(file: FileId) -> Text[max 100] or IoError
  reads files

fn fwrite(file: FileId, s: Text[max 100]) -> or IoError
  writes files

fn remove(name: Text[max 24]) -> or IoError
  writes files

fn rename(name: Text[max 24], to: Text[max 24]) -> or IoError
  writes files

/// sscanf("%d"): NoDigits when the text does not start with a number.
fn sscanf_int(s: Text[max 14]) -> I32 or IoError

/// strtol in base 10: Range when the number does not fit.
fn strtol(s: Text[max 32]) -> I32 or IoError
'''

STDIO_BLZ = '''\
use input

fn feed(line: Text[max 100]) {
  console.pending = line
  console.has_line = true
}

fn create(name: Text[max 24]) -> FileId? {
  return files.insert(File { name, data: "" })
}

fn fgets() -> Text[max 100] or IoError {
  if !console.has_line { fail Eof }
  console.has_line = false
  return console.pending
}

fn fputs(s: Text[max 100]) -> or IoError {
  if s.len > 100 { fail NoSpace }
  if console.lines >= 4 { fail NoSpace }
  console.lines = console.lines + 1
}

fn fopen(name: Text[max 24]) -> FileId? {
  return files.find(.name == name)
}

fn fread(file: FileId) -> Text[max 100] or IoError {
  let row = files.get(file) else fail NotFound
  return row.data
}

fn fwrite(file: FileId, s: Text[max 100]) -> or IoError {
  let row = files.edit(file) else fail NotFound
  row.data = s
}

fn remove(name: Text[max 24]) -> or IoError {
  let id = files.find(.name == name) else fail NotFound
  files.remove(id) else fail NotFound
}

fn rename(name: Text[max 24], to: Text[max 24]) -> or IoError {
  if files.find(.name == to) is some(other) { fail Exists }
  let id = files.find(.name == name) else fail NotFound
  let row = files.edit(id) else fail NotFound
  row.name = to
}

fn sscanf_int(s: Text[max 14]) -> I32 or IoError {
  if s.len == 0 { fail NoDigits }
  let c = s[0]
  if c != 45 && (c < 48 || c > 57) { fail NoDigits }
  return input.atoi(s)
}

fn strtol(s: Text[max 32]) -> I32 or IoError {
  var n: I32 = 0
  for i in 0..s.len {
    let c = s[i]
    if c < 48 || c > 57 { break }
    let ten = checked_mul(n, 10) else fail Range
    n = checked_add(ten, c - 48) else fail Range
  }
  return n
}

test "the stand-in fails the way stdio does" {
  let _ = fgets() else |e| {
    expect e == Eof
    feed("hello")
    let line = fgets() else fail
    expect line == "hello"
    let _ = strtol("99999999999") else |e2| {
      expect e2 == Range
      return
    }
    fail
  }
  fail
}
'''
