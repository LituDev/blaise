package fuzz

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
)

// GenLoops makes a program of parallel for loops. Each is written twice: as it
// is, and as an ordinary loop that calls its first block, then its second, for a
// part after the other. The program writes what the first ways give and what
// they leave in the lists and the state, then madeHalf, then the same of the
// second ways: the halves must be equal, on any number of threads (evalLoops).
func GenLoops(r *rand.Rand) Tree {
	g := newMaker(r, loopRules)
	n := 2 + r.IntN(2) // a file has a size
	code := loopPrelude
	calls := ""
	for i := range n {
		g.set("i", fmt.Sprint(i), "len", g.pick("1", "5", "32", "33", "64", "100", "170"))
		code += g.loop(i > 0)
		g.rules["earlier"] = append(g.rules["earlier"], fmt.Sprint(i)) // the next may call it
		for range 2 {
			calls += g.fill("  show_WAY$i(out, k: $500)\n")
		}
	}
	for _, way := range []string{"p", "o"} {
		code += strings.ReplaceAll("\nfn all_WAY(out: Out)\n  writes seen\n{\n"+calls+"}\n", "WAY", way)
	}
	return program("", code)
}

// madeHalf is the line between what the loops give and what ordinary ones do.
const madeHalf = "----"

const loopPrelude = `type Pair {
  a: U32
  b: U32
}

type Kept { n: U32? }

type Seen { all: List[U32, max 256] }

error Bad { Odd(U32), Room }

state seen: Seen = Seen { all: [] }

fn main(sys: System) -> Exit
  writes seen
{
  all_p(sys.stdout)
  sys.stdout.write_line("` + madeHalf + `")
  all_o(sys.stdout)
  return Exit.Success
}

fn mix(a: U32, b: U32) -> U32 { return ((a % 65536) * 31 + b % 65536) % 65536 }

fn code(e: Bad) -> U32 {
  return match e {
    Odd(n) -> n
    Room   -> 70000
  }
}

fn short(i: U64) -> U32 { return i % 65536 }

fn keep(was: U32?, e: Bad) -> U32? { return if was is some(n) { some(n) } else { some(code(e)) } }

fn at_of(xs: View[U32], i: U32) -> U32 { return if i < xs.len { xs[i] } else { 9 } }

fn three(n: U32) -> List[U32, max 9] { return [n, 2, n] }

fn sum_of(xs: List[U32, max 9]) -> U32 {
  var n: U32 = 1
  for x in xs { n = mix(n, b: x) }
  return n
}

fn maybe(n: U32) -> U32? { return if n % 2 == 0 { some(n) } else { none } }

fn or_else(n: U32?) -> U32 { return if n is some(x) { x } else { 11 } }
`

const loopShow = `
fn show_$way$i(out: Out, k: U32)
  writes seen
{
  var xs: Array[U32, $len] = filled(3)
  var ys: Array[U32, $len] = filled(5)
  for i in 0..$len {
    xs[i] = mix(i, b: k)
    ys[i] = mix(k, b: i)
  }
  seen.all = []
  let n = $way$i(xs, ys, k) else |e| code(e)
  out.write_line(describe(n))
  for x in xs { out.write_line(describe(x)) }
  for x in seen.all { out.write_line(describe(x)) }
}
`

const loopHead = `
fn $way$i(xs: inout View[U32], ys: View[U32], k: U32) -> U32 or Bad
  requires ys.len == xs.len
`

// loopParallel is a loop as it is. In p the second block notes what it had in a
// state; a part of another loop may only call calm, which does not.
const loopParallel = loopHead + `$writes{
  var sum: U32 = k % 1000
$note  parallel for part in split($what, size: $size) {
$first$gives  }
  sum = mix(sum, b: 1)
  return sum
}
`

// loopOrdinary has the blocks of a loop as functions: every part's first block
// runs, and the second until something failed.
const loopOrdinary = loopHead + `  writes seen
{
  var sum: U32 = k % 1000
  seen.all.push(sum) else fail Room
  var bad: U32? = none
  var at: U32 = 0
  var number: U64 = 0
  let step: U32 = $size
  while at < xs.len {
    let from = at
    at = min(at + step, xs.len)
    number = min(number + 1, 1000)
    $got
  }
  if bad is some(n) { fail Odd(n) }
  sum = mix(sum, b: 1)
  return sum
}

fn first$i($params) -> $typ or Bad
{
$first$return}

fn second$i(was: U32, v: $typ) -> U32 or Bad
  writes seen
{
  var sum = was
$second  seen.all.push(sum) else fail Room
  return sum
}
`

const (
	loopFirst  = "first$i($args, at: from, end: at, number: number - 1, k) else |e| {\nbad = keep(bad, e)\ncontinue\n}"
	loopSecond = "\nif bad is some(_) { continue }\nsum = second$i(sum, v: got) else |e| {\nbad = keep(bad, e)\ncontinue\n}"
)

// loopRules are the statements of a first block, with P. before what it has of
// a part, and of a second one.
var loopRules = grammar{
	"size": {"1", "2", "4", "5", "7", "9", "k % 7 + 1", "k % 7 + 1"},
	"do": {"if acc % 3 == 1 { acc = mix(acc, b: $99) } else { acc = mix(k, b: acc) }", "for i in P.at..P.end { acc = mix(acc, b: i) }",
		"if acc % $mod == $3 { fail Odd(mix(acc, b: 1)) }", "$reads", "$reads", "$calls"},
	"split":  {"for i in 0..P.xs.len { P.xs[i] = mix(P.xs[i], b: acc) }", "for y in P.ys { acc = mix(acc, b: y) }"},
	"ranged": {"for i in P.at..P.end { acc = mix(acc, b: at_of(xs, i)) }"},
	"calls": {"var @: List[U32, max 12] = [acc, 2, 3, k, 5, 6, 7]\nlet @_was: List[U32, max 12] = copy(@)\n" +
		"acc = calm$earlier(@, ys: @_was, k: acc) else |e| code(e)\nfor x in @ { acc = mix(acc, b: x) }"},
	"mod":  {"3", "4", "7", "13", "20"},
	"fail": {"", "if sum % $mod == $3 { fail Odd(sum) }\n"},
	// With no second block, a loop shows what it did in its lists and in which
	// part failed first.
	"shown": {"if P.xs.len > 0 { P.xs[0] = mix(P.xs[0], b: acc) }\n"},
	"alone": {"if acc % $mod == 0 { fail Odd(acc) }\n"},
}

// gives are the types that a part gives: how to make one of a number, and how
// the second block makes a number of it.
var gives = [][3]string{
	{"U32", "acc", "v"}, {"Pair", "Pair { a: acc, b: 4 }", "mix(v.a, b: v.b)"}, {"List[U32, max 9]", "three(acc)", "sum_of(v)"},
	{"Kept", "Kept { n: maybe(acc) }", "or_else(v.n)"}, {"Text[max 128]", "describe(acc)", "short(v.len)"},
}

// loop writes one loop in its ways.
func (m *maker) loop(calls bool) string {
	of, what, args, params := "split", "xs, ys", "xs[from..at], ys: ys[from..at]", []string{"xs: inout View[U32]", "ys: View[U32]"}
	if m.r.IntN(3) == 0 { // a range is split, and the lists are read whole
		of, what, args, params = "ranged", "0..xs.len", "xs", []string{"xs: View[U32]"}
	}
	do := loopRules["do"]
	if !calls {
		do = do[:len(do)-1]
	}
	m.rules["do"], m.rules["reads"] = do, loopRules[of]
	first := "var acc: U32 = mix(short(P.number), b: k)\n"
	for range 1 + m.r.IntN(4) {
		first += m.fill("$do\n")
	}
	typ, made, got, back, second := "", "", loopFirst, "", ""
	if m.r.IntN(3) != 0 {
		give := gives[m.r.IntN(len(gives))]
		typ, got, back = give[0], "let got = "+loopFirst+loopSecond, "return "+give[1]+"\n"
		second = m.fill("sum = mix(sum, b: " + give[2] + ")\n$fail")
		made = give[1] + "\n} in order |v| {\n" + second + "$note"
	} else {
		if of == "split" {
			first += m.fill("$shown")
		}
		first += m.fill("$alone")
	}
	own := strings.ReplaceAll(first, "P.", "")
	for i, p := range append(params, "at: U32", "end: U32", "number: U64", "k: U32") {
		name, _, _ := strings.Cut(p, ":")
		if !regexp.MustCompile(`\b` + name + `\b([^:]|$)`).MatchString(own) { // one that nothing uses says so
			p = name + " _" + p
		}
		params = append(params[:i], p)
	}
	m.set("what", what, "size", m.fill("$size"), "args", args, "params", strings.Join(params, ", "), "typ", typ, "return", back, "second", second,
		"first", strings.ReplaceAll(first, "P.", "part."), "gives", made)
	const note = "seen.all.push(sum) else fail Room\n"
	out := ""
	for _, way := range [][3]string{{"calm", "", ""}, {"p", "  writes seen\n", note}} {
		m.set("way", way[0], "writes", way[1], "note", way[2])
		out += m.fill(loopParallel)
	}
	out += m.fill(loopShow)
	m.set("way", "o", "first", own, "got", got)
	out += m.fill(loopOrdinary + loopShow)
	m.rules["size"] = loopRules["size"]
	return out
}
