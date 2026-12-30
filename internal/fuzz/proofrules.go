package fuzz

// watched are the values that a note writes and a probe asks about, as a
// function says them, and their types.
var watched = [][2]string{
	{"n", "U32"}, {"m", "U32"}, {"u", "U64"}, {"w", "U64"}, {"i", "I64"}, {"c", "Bool"}, {"h", "U32"},
	{"xs.len", "Count"}, {"g[0].len", "Count"}, {"g[1].len", "Count"}, {"p.a", "U32"}, {"p.xs.len", "Count"},
	{"seen.n", "U32"}, {"seen.buf.len", "Count"}, {"rs[0].a", "U32"}, {"rs[0].of.a", "U32"}, {"ar[1]", "U32"},
}

const proofTypes = `type Pair {
  a:  U32
  xs: Bytes[max 4]
}

type Inner {
  a: U32
}

type Outer {
  a:  U32
  of: Inner
}

type Seen {
  n:   U32
  buf: Bytes[max 8]
}

type Look {
`

// proofStart starts each function. The values are the parameters', so the
// checker knows none of them.
const proofStart = `var n: U32 = d
var m: U32 = 0
var u = a
var w: U64 = 3
var i = b
var c = d % 2 == 1
var h: Int in 5..=9 = 7
var xs: Bytes[max 8] = [1, 2, 3]
var g: Array[Bytes[max 4], 2] = filled([])
var p = Pair { a: 1, xs: [] }
var rs: Array[Outer, 2] = filled(Outer { a: 2, of: Inner { a: 7 } })
var ar: Array[U32, 3] = [1, 2, 3]
var big: Bytes = []
var last: U32 = 0
seen = Seen { n: 0, buf: [4] }`

// proofEnd uses each value, as what nothing uses is refused.
const proofEnd = `note
big = []
last = max(last, ar[2] + big.len % 2)
note(out, at: 0, s: LOOK)
out.write_line(describe(last))`

// proofRules are the values and the statements. The kinds of statement are the
// names in proofKinds, and a note is where the values are written.
var proofRules = grammar{
	"var":   {"n", "n", "m"},
	"list":  {"xs", "xs", "g[0]", "g[1]", "p.xs", "seen.buf"},
	"place": {"n", "n", "n", "m", "p.a", "seen.n", "ar[1]", "rs[0].a", "rs[0].of.a"},
	"edge":  {"0", "1", "2", "3", "4", "5", "8", "9", "63", "255", "4294967295"},
	"small": {"0", "1", "2", "3", "4"},
	"value": {"$edge", "$edge", "$place % $few", "($place % 64 + 1) & $mask", "$list.len", "clamp($place, lo: $small, hi: 9)",
		"least($place, b: $place)", "$place + $few", "$place - $few", "$place", "$place", "$effect"},
	// A call that changes something stands wherever a value does.
	"effect": {"goes($kept)", "goes($kept)", "ups($kept)", "cuts(xs)", "cuts(seen.buf)"},
	"few":    {"1", "2", "3", "9"},
	"mask":   {"1", "3", "63"},
	"cmp":    {"<", "<=", ">", ">=", "==", "!="},
	"or":     {"&&", "||"},
	"test": {"c", "!c", "$list.len $cmp $small", "u $cmp w", "$wide $cmp 9223372036854775808", "$wide $cmp 18446744073709551615",
		"i $cmp 0", "i $cmp 9223372036854775807", "i $cmp -9223372036854775808", "$place $cmp $edge", "$place $cmp $edge", "$place $cmp $edge"},
	"wide":  {"u", "w"},
	"maybe": {"yes()", "no()", "c"},
	"times": {"some_times()", "some_times()", "nought()"},
	"act":   {"next($kept)", "stops($kept)", "turns($kept)", "gives(h)", "grows(xs)", "grows(seen.buf)"},
	"kept":  {"n", "n", "m", "p.a", "seen.n"},
	"cond":  {"$act", "$test $or $act", "$test $or $test", "$test", "$test"},
	"out":   {"break", "continue", "return"},

	"set": {"c = $cond", "$list = []", "$list = [3, 0, 5]", "$list = [$effect, 2]", "$list = [1, 2, 3, 4]", "$place = if $test { $value } else { $value }",
		"$place = $value", "$place = $value", "$place = $value", "$place = $value"},
	"branch": {"if $cond {\n$block\n}", "if $cond {\n$block\n}", "if $cond {\n$block\n} else {\n$block\n}"},
	"while":  {"var @: U32 = 0\nwhile $cond {\nif @ > 30 { return }\n@ += 1\n$loop\n}"},
	"count": {"for _@ in $range {\n$loop\n}", "for @ in $range {\nif @ > 0 { m = @ % 7 }\n$loop\n}", "for @ in $range {\nif @ > 5 { m = 9 }\n$loop\n}",
		"for @ in $list {\nm = @\n$loop\n}", "n = 0\nfor _@ in $list {\n$loop\nn = min(n + 1, 9)\n}"},
	"range": {"0..3", "0..3", "0..xs.len", "0..$effect", "1..=n % 4", "9223372036854775805..=i", "9223372036854775806..9223372036854775810",
		"18446744073709551613..=u", "18446744073709551613..18446744073709551615", "-9223372036854775808..-9223372036854775806"},
	"match": {"match $effect {\n1 -> { $var = $edge }\n_ -> { $var = $edge }\n}", "match $var {\n0..=$9  -> { $var = $edge }\n$9..=70 -> { $var = $edge }\n_      -> { $var = $edge }\n}"},
	"grow": {"$list.push(1) else |e| { c = e == Full }", "$list.append(xs) else |e| { c = e == Full }",
		"$list.append_back($value, count: $few) else |e| { c = e == Full }"},
	"shrink": {"$var = $list.pop() else $edge", "if $list.pop() is some(@) { $place = @ }",
		"var @: List[U32?, max 2] = [none, some($value)]\nlet @a = @.pop()\nif @a is some(@b) {\nif @b is some(@c) { $place = @c }\n}"},
	"cut": {"write_be($list, at: $value, value: u)", "$list.truncate($value)", "$list.truncate($value)"},
	"index": {"last = ar[$value]", "last = ar[$value]", "last = ar[$place]", "last = $list[$value]", "$list[$value] = 7", "ar[$value] = $value",
		"last = item($list, n: $value)", "last = first(g[$small])", "last = first(p.xs)", "last = above([$value, 2])"},
	"slice": {"let @ = $part\nif @.len > $small { $place = $value }", "for @ in $part { $place = @ }"},
	"part":  {"ar[0..3]", "ar[0..$effect]", "ends(xs)[0..2]", "ar[0..2]", "xs[0..n % 4]", "xs[0..h]", "g[0][0..3]"},
	"far": {"if u >= w {\nlet @ = u - w\nif @ > 9223372036854775808 { $var = $edge }\n}", "if u >= w { w = u - w }", "if w < u { u = u - w }",
		"w = u", "w = u / 2", "u = w % 9", "i = i / 2", "if i < 0 { i = 0 - (i + 1) }", "u = max(u, w)", "w = u & 255"},
	"call": {"write_more(xs)", "write_more(seen.buf)", "read_on(xs)", "read_on(seen.buf)", "touch()", "passes(xs)", "passes(seen.buf)"},
	// A value that only one way sets, which has to be refused.
	"unset": {"var @: Int in 5..=9\nif $test $or gives(@) { $var = 1 } else { $var = @ }"},
	"leave": {"if $test { $out }"},
	// A growable list, which a function may take away.
	"own": {"big.push(7) else |e| { c = e == NoMemory }", "last = eats(big)\nbig = []", "last = big.len % 9",
		"big.push(7) else |e| {\nc = e == NoMemory\nreturn\n}\nfor @ in big {\n$taken\nm = @\n}\nbig = []",
		"var @l: List[Pair] = []\n@l.push(Pair { a: 7, xs: [1, 2] }) else |e| {\nc = e == NoMemory\nreturn\n}\nfor @ in @l {\nlet @a = @.a\nvar @w = @l\nif @w.len > 0 { @w[0].a = 8 }\nlast = ar[if @.a == @a { 0 } else { 9 }]\nbreak\n}",
		"big.push(7) else |e| {\nc = e == NoMemory\nreturn\n}\nfor _@ in 0..3 {\nlast = big[0]\n$taken\n}\nlast = big[0]\nbig = []"},
	"taken": {"last = eats(big)", "if $test {\nlast = eats(big)\n$out\n}", "if $test {\nlast = eats(big)\nbig = []\n}"},
	// What a deadline decides is not the same each time: a task that is late still
	// has its place, and there are four.
	"timed": {"last = heavy slow($effect) within: $effect * 500 else |e| code(e)", "last = heavy above([$value, 2]) within: 1000 else |e| code(e)", "last = ar[twice(fn(a) -> heavy slow(a) within: 1 else |e| code(e))]", "$place = twice(fn(a) -> heavy slow(a) within: 1 else |e| code(e))",
		"let @a = hands(1)\nlet @b = hands(1)\nlet @c = hands(1)\n$place = if @a == @b && @b == @c { 0 } else { 1 }"},
	// The same call twice, and between them something that leaves it less.
	"again": {"let @a = roomy(1)\nbig.reserve(700000) else |e| {\nc = e == NoMemory\nreturn\n}\nlet @b = roomy(1)\n$place = if @a == @b { 0 } else { 1 }",
		"let @a = opened(1)\nlet @c: Chan[U8, max 1] = chan() else |e| {\nlast = code(e)\nreturn\n}\nlet @b = opened(1)\n@c.close()\n$place = if @a == @b { 0 } else { 1 }",
		"let @a = begun(1)\nlet @t = go light lag() else |e| {\nlast = code(e)\nreturn\n}\nlet @b = begun(1)\n@t.join(within: 1000) else |e| { last = code(e) }\n$place = if @a == @b { 0 } else { 1 }",
		"$place = with_list(fn(a) -> room(a) else |e| spent(e))", "$place = with_chan(fn(a) {\nlet @: Chan[U8, max 1] = chan() else |e| {\nreturn code(e)\n}\n@.close()\nreturn a\n})"},
	// What one part of an expression reads, a later part changes: $same and $held are
	// each one place in all of a statement.
	"late": {"$place = opt($wrapped, b: ups($same))", "$place = opt($wrapped, b: ups($same))", "$place = same($read, b: ups($same))",
		"$place = same($read, b: ups($same))", "$place = in_record(Inner { a: $same }, b: ups($same))", "$place = in_array([$same, 1], b: ups($same))",
		"$place = $same % 9 + ups($same)", "if $same <= 8 { $place = size_of(ar[0..$same % 3], b: ups($same)) }",
		"parallel for @ in split(0..$held.len, size: cuts($held)) { let _ = $held[@.at] }"},
	"wrapped": {"some($same)", "some(min($same, 9))", "if c { some($same) } else { none }"},
	"read":    {"$same", "min($same, 9)", "if c { $same } else { 3 }", "$list.pop() else $same", "match m {\n0..=3 -> $same\n_     -> 4\n}"},
	// An argument changes the list whose method it is given to.
	"leaves": {"$held.push(cuts($held)) else |e| { c = e == Full }", "if $held.len == 3 { $held.truncate(cuts($held)) }",
		"if $held.len == 3 { $held[cuts($held)] = 7 }", "if $held.len == 3 { wipes($held[0..cuts($held)]) }",
		"$held.append(ends($held)) else |e| { c = e == Full }", "if $held.len >= 1 {\n$held.append_back(cuts($held), count: 1) else |e| { c = e == Full }\n}",
		"$place = both($held, n: cuts($held))"},
	// Where a value goes is found before the value.
	"target": {"ar[goes($same)] = goes($same) + 4", "rs[goes($same) % 2].a = goes($same) + 4", "rs[goes($same) % 2].of.a = goes($same) + 4",
		"g[goes($same) % 2] = if goes($same) == 1 { [1, 2] } else { [] }", "g[goes($same) % 2].push(goes($same)) else |e| { c = e == Full }",
		"g[goes($same) % 2].append(g[goes($same) % 2]) else |e| { c = e == Full }", "fills(ar[goes($same)], n: goes($same) + 4)",
		"wipes(g[goes($same) % 2][0..])"},
	"receive": {"let _ = net.read(conn, into: $list, within: 100) else |e| {\nlast = if e == Closed { 1 } else { 2 }\nreturn\n}",
		"$held = [1, 2]\nn = 0\nfor _@ in $held {\nlet _ = net.read(conn, into: $held, within: 100) else |e| {\nlast = if e == Closed { 1 } else { 2 }\nreturn\n}\nn = min(n + 1, 9)\n}\nlast = ar[n]"},
}

var proofKinds = []string{"set", "branch", "while", "count", "count", "match", "grow", "shrink", "cut", "index", "index",
	"slice", "far", "call", "unset", "leave", "own", "own", "timed", "again",
	"late", "leaves", "target", "target", "grid", "grid", "grid", "grid"}

// proofHelpers change what they are given: with a promise and without, with a
// value for some answers only, and under names like those of the language. What a
// probe calls, unseen, changes nothing, so the next one is as hard.
const proofHelpers = `
fn unseen(_n: U32) {
}

fn next(n: inout U32) -> Bool
  ensures n == old(n) + 1 || n == old(n)
{
  if n < 20 {
    n += 1
    return true
  }
  return false
}

fn stops(n: inout U32) -> Bool
  ensures result == false
{
  n = 50
  return false
}

fn turns(n: inout U32) -> Bool {
  n = (n % 100 + 1) * 2
  return n % 3 == 0
}

fn gives(h: set Int in 5..=9) -> Bool {
  h = 6
  return true
}

fn grows(xs: inout Bytes[max 8]) -> Bool {
  xs.push(1) else |e| return e != Full
  return true
}

fn passes(xs: inout Bytes[max 8]) {
  write_more(xs)
}

fn write_more(xs: inout Bytes[max 8]) {
  xs = [1, 2]
}

fn read_on(xs: inout Bytes[max 8]) {
  xs.push(9) else |e| {
    if e == Full { xs = [] }
  }
}

fn item(xs: Bytes[max 8], n: U32) -> U8
  requires n < xs.len
{
  return xs[n]
}

fn first(xs: inout Bytes[max 4]) -> U8
  requires xs.len > 0
{
  xs[0] = 1
  return xs[0]
}

fn above(xs: Array[U32, 2]) -> U32
  requires xs[0] > 2
{
  return xs[0] - 3
}

fn touch()
  writes seen
{
  seen.n = 40
  seen.buf = [1, 2, 3, 4, 5]
}

fn least(a: U32, b: U32) -> U32
  ensures result <= a && result <= b
{
  return min(a, b)
}

fn ups(n: inout U32) -> Int in 1..=1
  ensures n <= 9 && n != old(n)
{
  n = if n < 9 { n + 1 } else { 0 }
  return 1
}

fn goes(n: inout U32) -> Int in 1..=2
  ensures n == old(n) % 2 + 1 && result == n
{
  n = n % 2 + 1
  return n
}

fn cuts(xs: inout Bytes[max 8]) -> Int in 1..=1
  ensures xs.len == 0
{
  xs = []
  return 1
}

fn ends(xs: inout Bytes[max 8]) -> Bytes[max 8]
  ensures xs.len == 0 && result.len == 2
{
  xs = []
  return [1, 2]
}

fn both(xs: inout Bytes[max 8], n: U32) -> U32
  ensures xs.len == old(xs.len) && (result == 0 || xs.len > 0)
{
  return if xs.len > 0 { n % 9 } else { 0 }
}

fn fills(to: set U32, n: U32)
  ensures to == n
{
  to = n
}

fn wipes(xs: inout View[U8]) {
  for i in 0..xs.len { xs[i] = 0 }
}

fn opt(a: U32?, b: U32) -> U32
  ensures result == (a else b)
{
  return a else b
}

fn same(a: U32, b: U32) -> U32
  ensures result == a || b != 1
{
  return if b == 1 { a } else { b }
}

fn in_record(r: Inner, b: U32) -> U32
  ensures result == r.a || b != 1
{
  return if b == 1 { r.a } else { b }
}

fn in_array(xs: Array[U32, 2], b: U32) -> U32
  ensures result == xs[0] || b != 1
{
  return if b == 1 { xs[0] } else { b }
}

fn size_of(xs: View[U32], b: U32) -> U32
  requires xs.len <= 3
  ensures result == xs.len || b != 1
{
  return if b == 1 { xs.len } else { b }
}

fn look(xs: Array[U32, 3], k: inout U32) -> U32
  requires k < 3
{
  let x = xs[k]
  k = min(k + 1, 9)
  return x
}

fn rows() -> or Full
  writes items
{
  for i in items.len..4 { let _ = items.insert(Item { n: 60 + i, xs: [] })? }
}

fn clears() -> Bool
  writes items
{
  return items.remove_where(.n > 60) > 9
}

fn eats(xs: sink Bytes) -> U32 {
  return xs.len % 9
}

fn twice(f: fn(U32) -> U32) -> U32
  ensures result == 0
{
  let a = f(1)
  let b = f(1)
  let c = f(1)
  if a == b && b == c { return 0 }
  return 1
}

fn roomy(a: U32) -> U32 {
  return room(a) else |e| spent(e)
}

fn room(a: U32) -> U32 or Bad {
  if a == 9 { fail Odd }
  let xs = most()?
  return if xs.len == 0 { a } else { 9 }
}

fn most() -> Bytes or Bad {
  var xs: Bytes = []
  xs.reserve(700000) else fail Room
  return xs
}

fn spent(e: Bad) -> U32 {
  return if e == Room { 7 } else { 8 }
}

fn opened(a: U32) -> U32 {
  let c: Chan[U8, max 1] = chan() else |e| return code(e)
  c.close()
  return a
}

fn begun(a: U32) -> U32 {
  let t = go light rest() else |e| return code(e)
  t.join(within: 1000) else |e| return code(e)
  return a
}

fn rest() {
}

fn lag() {
  let _n = slow(1)
}

fn with_list(f: fn(U32) -> U32) -> U32
  ensures result == 0
{
  let a = f(1)
  var held = most() else |e| return spent(e) * 0
  let b = f(1)
  held = []
  return if a == b { 0 } else { held.len + 1 }
}

fn with_chan(f: fn(U32) -> U32) -> U32
  ensures result == 0
{
  let a = f(1)
  let held: Chan[U8, max 1] = chan() else |e| return code(e) * 0
  let b = f(1)
  held.close()
  return if a == b { 0 } else { 1 }
}

fn hands(n: U32) -> U32 {
  return once(n, f: timely)
}

fn once(n: U32, f: fn(U32) -> U32) -> U32 {
  return f(n)
}

fn timely(a: U32) -> U32 {
  return heavy slow(a) within: 1 else |e| code(e)
}

fn code(e: TaskError) -> U32 {
  return if e == Full { 8 } else { 9 }
}

fn slow(n: U32) -> U32 {
  var a = n
  for i in 0..9000000 { a = (a * 31 + i % 7) % 65521 }
  return a % 2
}`

const proofTable = "table items: Item[max 4] {\n  n:  U32\n  xs: Bytes[max 4]\n}\n\n"

// given is what the functions of a program have beside their numbers, and how
// main comes by it.
type given struct{ params, args, writes, table, start, more, place, kind string }

const proofFailed = " else |e| {\n    sys.stderr.write_line(describe(e))\n    return Exit.Failure\n  }"

var proofGiven = []given{
	{writes: "seen", start: "all(sys.stdout)"},
	{params: ", id: ItemId", args: "id: id, ", writes: "items, seen", place: "row.n",
		table: proofTable,
		start: "let id = items.insert(Item { n: 0, xs: [] })" + proofFailed + "\n  all(sys.stdout, id)"},
	{params: ", net: Net, conn: Conn", args: "net, conn, ", writes: "seen", kind: "receive",
		start: "talk(sys.stdout, net: sys.net)" + proofFailed,
		more: `
fn talk(out: Out, net: Net) -> or NetError
  writes seen
{
  let l = net.listen(0, address: "127.0.0.1")?
  let far = net.connect("127.0.0.1", port: net.port(l)?, within: 1000)?
  let conn = net.accept(l, within: 1000)?
  var sent: Bytes[max 4096] = []
  for _i in 0..4096 { sent.push(6) else |e| { if e == Full { break } } }
  let _ = net.write(far, sent, within: 1000)?
  net.drop(far)
  all(out, net, conn)
  net.drop(conn)
  net.close(l)?
}
`},
}

// edges are the arguments of the functions: a U64, an I64 and a U32.
var edges = []string{
	"a: 0, b: 0, d: 0", "a: 18446744073709551615, b: 9223372036854775807, d: 4294967295",
	"a: 9223372036854775809, b: -9223372036854775808, d: 1", "a: 5, b: 9223372036854775806, d: 2",
	"a: 18446744073709551614, b: -1, d: 3", "a: 4, b: 9, d: 8",
}
