package fuzz

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
)

// GenTasks makes a program of tasks that wait in every kind of place: in
// loops, branches, matches, selects and the middle of an expression, several
// calls deep, with lists, records and views held across the waits. What each
// task answers depends on every value it held, and not on time: so the same
// program with light and with heavy tasks says the same (EvalTasks).
//
// The mutations of mutate.go change programs that exist; none would make a new
// arrangement of waits.
func GenTasks(r *rand.Rand) Tree {
	g := &taskGen{maker: newMaker(r, taskRules)}
	g.scope = g.inScope
	const roots = 4
	for i := range 4 + r.IntN(4) {
		g.sigs = append(g.sigs, g.signature(i < roots))
	}
	code, runs := "", ""
	for i := range g.sigs { // each calls later ones only
		code += "\n" + g.function(i, i < roots)
	}
	for i := range roots {
		args := ""
		for _, p := range g.sigs[i] {
			args += ", " + p.name + ": " + map[string]string{"num": "7", "pair": "Pair { a: 3, b: 9 }", "row": "Row { name: \"root\", n: 5 }"}[p.kind]
		}
		code += fmt.Sprintf(taskRoot, i, args)
		runs += fmt.Sprintf("  out.push(one%d()?) else fail Room\n", i)
	}
	code = strings.Replace(taskPrelude, "$runs", runs, 1) + code
	if r.IntN(2) == 0 { // names like those of what a light task is made of in C++
		for i, name := range []string{"f0_run", "f0_at", "f0_loop1"} {
			code = regexp.MustCompile(fmt.Sprintf(`\bf%d\b`, 1+i)).ReplaceAllString(code, name)
		}
	}
	return program("heap_max = 4194304\ntask_max = 4\nchan_max = 8\n", code)
}

const taskRoot = `
fn task%[1]d(d: Desk) {
  let n = f%[1]d(d%[2]s) else |e| code(e)
  d.gives.send(n, within: 5000) else { d.gives.close() }
  d.gives.close()
}

fn one%[1]d() -> U32 or Bad {
  let d = desk()?
  let t = go light task%[1]d(copy(d)) else fail Room
  let n = feed(d) else |e| late(e)
  t.join(within: 5000) else fail Shut
  return n
}
`

const taskPrelude = `type Desk {
  asks:  Chan[U32, max 2]
  gives: Chan[U32, max 1]
}

type Pair {
  a: U32
  b: U32
}

type Row {
  name: Text[max 24]
  n:    U32
}

type Trio { of: Array[U32, 3] }

enum Job { One(U32), Two(U32, U32), Rest }

error Bad { Shut, Odd(U32), Room }

fn run() -> List[U32, max 16] or Bad {
  var out: List[U32, max 16] = []
$runs  return out
}

fn main(sys: System) -> Exit {
  let out = run() else |e| {
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
  for n in out { sys.stdout.write_line(describe(n)) }
  return Exit.Success
}

fn desk() -> Desk or Bad {
  let asks: Chan[U32, max 2] = chan() else fail Room
  let gives: Chan[U32, max 1] = chan() else fail Room
  return Desk { asks, gives }
}

fn feed(d: Desk) -> U32 or ChanError {
  var i: U32 = 1
  var n: U32 = 3
  while !d.gives.closed() {
    if d.gives.take() is some(x) { n = x }
    d.asks.send(i * 7919 % 10007, within: 5) else |e| {
      if e == Closed { fail e }
      continue
    }
    i = i % 100000 + 1
  }
  while d.asks.take() is some(_) {}
  d.asks.close()
  return n
}

fn mix(a: U32, b: U32) -> U32 { return (a % 65536) * 31 + b % 65536 }

fn turned(p: Pair, by: U32) -> Pair { return Pair { a: mix(p.b, b: by), b: p.a } }

fn longer(xs: Bytes[max 40], n: U32) -> Bytes {
  var out: Bytes = []
  for x in xs {
    out.push((x + n) % 256) else |e| { return if describe(e).len == 0 { [] } else { out } }
  }
  return out
}

fn stop(e: TaskError) -> U32 { return if e == Full { 1002 } else { 1003 } }

fn late(e: ChanError) -> U32 { return if e == Timeout { 4 } else { 5 } }

fn code(e: Bad) -> U32 {
  return match e {
    Shut   -> 1000
    Odd(n) -> n
    Room   -> 1001
  }
}

fn next(d: Desk) -> U32 or Bad { return d.asks.recv(within: 5000) else fail Shut }

fn pair_of(d: Desk) -> Pair or Bad {
  let a = next(d)?
  return Pair { a, b: next(d)? }
}

fn bytes_of(d: Desk) -> Bytes or Bad {
  var out: Bytes = []
  for _ in 0..3 { out.push(next(d)? % 256) else fail Room }
  return out
}

fn take_list(d: Desk, xs: sink Bytes) -> U32 or Bad {
  let n = xs.len % 1000
  let x = next(d)?
  if x % 3 == 0 { fail Odd(x % 1000) }
  return mix(n, b: x)
}

fn few_of(d: Desk) -> Bytes[max 40] or Bad {
  var out: Bytes[max 40] = [1, 2]
  out.push(next(d)? % 256) else fail Room
  return out
}

fn job_of(n: U32) -> Job {
  if n % 3 == 0 { return One(n) }
  if n % 3 == 1 { return Two(n, n / 2) }
  return Rest
}

fn name_of(n: U32) -> Text[max 24] { return if n % 2 == 0 { "even" } else { "an odd one" } }
`

// taskRules are the values and the statements. A line +name kind puts a
// variable in scope to the end of its block, with ! when it may change, and
// $kind is then one of them; $block is a few statements.
var taskRules = grammar{
	"num2": {"$num0", "$num0", "(next(d)?)", "mix($num1, b: $num1)", "(next(d) else |e| mix(code(e), b: $num0))",
		"(heavy mix($num1, b: $num0) within: 5000 else |e| stop(e))"},
	"num1": {"$num0", "$num0", "(next(d)?)", "mix($num0, b: $num0)", "(next(d) else |e| mix(code(e), b: $num0))",
		"(heavy mix($num0, b: $num0) within: 5000 else |e| stop(e))"},
	"num0": {"$1000", "$num", "$num", "$pair.a", "$pair.b", "$few.len", "$row.n"},
	"cond": {"$num1 % $some == $2", "$num1 % $some == $2", "$num1 % $some == $2 $or $num1 % 3 != 1"},
	"or":   {"&&", "||"},
	"some": {"2", "3", "4", "5"},
	"many": {"1", "3", "7", "12"},
	"how":  {"return n", "fail Odd(n % 1000)", "fail Room", "$jump", "$jump", "$jump"},
	"each": {"x", "mix(next(d)?, b: x)"}, // a wait while only the loop still holds the list

	"new_num": {"var @: U32 = $num1\n+@ num!"},
	"new_pair": {"var @ = Pair { a: $num1, b: $num1 }\n+@ pair!", "var @ = pair_of(d)?\n+@ pair!",
		"var @ = heavy turned(copy($pair), by: $num1) within: 5000 else |e| Pair { a: stop(e), b: 0 }\n+@ pair!"},
	"new_row": {"let @ = Row { name: name_of($num1), n: $num1 }\n+@ row"},
	"new_list": {"var @ = bytes_of(d)?\n+@ list!", "var @: Bytes = []\n+@ list!\nfor i in 0..$many { @.push((i * 7 + n) % 256) else fail Room }",
		"var @ = heavy longer(copy($few), n: $num1) within: 5000 else |e| { return stop(e) }\n+@ list!"},
	"new_few": {"var @ = few_of(d)?\n+@ few!", "var @: Bytes[max 40] = [$200]\n+@ few!\nfor i in 0..$many { @.push((i * 7 + n) % 256) else fail Room }"},
	"plain": {"let @: U32 = $num2\n+@ num", "let @: U32 = $num2\n+@ num", "n = mix(n, b: $num2)", "$call", "if $num1 % 7 == $7 { $how }",
		"for x in $any { n = mix(n, b: mix(x, b: $num1)) }", "$pair!.a = $num1", "$num! = $num2",
		"let @ = bytes_of(d)?\nif $cond { n = mix(n, b: take_list(d, xs: @)?) }"}, // gone on one path only
	"block": {
		"if $cond {\n$block\n}", "if $cond {\n$block\n} else {\n$one\nn = mix(n, b: 5)\n}",
		"for @ in 0..$some {\n+@ num\n$loop\n}", "for @ in 0..$some {\n+@ num\n$loop\n}",
		"var @: U32 = 0\nwhile @ < $some && $num1 != 12 {\n@ = @ + 1\n$loop\n}",
		"match job_of($num1) {\nOne(@a) -> {\n+@a num\n$block\n}\nTwo(@b, @c) -> {\n+@b num\n+@c num\n$block\n}\nRest -> { n = mix(n, b: $num1) }\n}",
		"select within: 5000 {\nd.asks -> |@| {\n+@ num\n$block\n}\nd.asks closed -> { fail Shut }\ntimeout -> { fail Shut }\n}",
		"let @s: List[Row, max 2] = [Row { name: name_of(n), n: 4 }, Row { name: \"b\", n: $num1 }]\nfor @ in @s {\n+@ row\n$loop\n}",
		"if (if $cond { some(Row { name: \"c\", n }) } else { none }) is some(@) {\n+@ row\n$block\n}",
		// What is sent is an index too, which C++ has wider than its type.
		"let @c: Chan[U32, max 1] = chan() else fail Room\nlet @s: Array[U32, 4] = [1, 2, $num1, 4]\nvar @: U32 = 0\nwhile @ < 4 && @s[@] < 3 { @ = @ + 1 }\nselect within: 5000 {\n@c <- @ -> {}\n@c closed -> { fail Shut }\ntimeout -> { fail Shut }\n}\nn = mix(n, b: @c.take() else 9)\n@c.close()",
		// A loop over part of an element, whose list nothing else names.
		"let @s: Array[Trio, 2] = [Trio { of: [n, 2, $num1] }, Trio { of: [4, n, 6] }]\nfor @ in @s[n % 2].of {\n+@ num\nn = mix(n, b: next(d)?)\n$loop\n}",
	},

	// How a variable is used, # that is, at the end of its block.
	"use_num":  {"n = mix(n, b: #)"},
	"use_num!": {"n = mix(n, b: #)\n# = n % 1000"},
	"use_pair": {"n = mix(#.a, b: mix(n, b: #.b))"}, "use_pair!": {"n = mix(#.a, b: mix(n, b: #.b))\n#.b = n % 1000"},
	"use_row":   {"n = mix(mix(n, b: #.name.len), b: #.n)"},
	"use_view":  {"for x in # { n = mix(n, b: $each) }"},
	"use_list!": {"#.push(n % 256) else fail Room\nfor x in # { n = mix(n, b: $each) }"}, "use_few!": {"#.push(n % 256) else fail Room\nfor x in # { n = mix(n, b: $each) }"},
	"use_list": {"for x in # { n = mix(n, b: $each) }"},
}

// taskVar is a variable or a parameter, and what it is: num, pair, row, list (it
// grows), few (it does not) or view, or "" when it was given away.
type taskVar struct {
	name, typ, kind string
	mutable         bool
}

var paramKinds = []taskVar{
	{typ: "U32", kind: "num"}, {typ: "Pair", kind: "pair"}, {typ: "Row", kind: "row"}, // what a task may be given
	{typ: "inout U32", kind: "num", mutable: true}, {typ: "inout Pair", kind: "pair", mutable: true},
	{typ: "inout Bytes", kind: "list", mutable: true}, {typ: "inout Bytes[max 40]", kind: "few", mutable: true},
	{typ: "View[U8]", kind: "view"}, {typ: "sink Bytes", kind: "list"},
}

type taskGen struct {
	maker
	sigs  [][]taskVar
	b     strings.Builder
	vars  []taskVar
	loops int // how many loops of this function are open
	left  int // statements still to write
	at    int // the function being written
}

func (g *taskGen) signature(root bool) (out []taskVar) {
	of := paramKinds
	if root {
		of = of[:3]
	}
	for j := range g.r.IntN(4) {
		p := of[g.r.IntN(len(of))]
		p.name = fmt.Sprintf("q%d", j)
		out = append(out, p)
	}
	return out
}

func (g *taskGen) function(i int, root bool) string {
	g.b.Reset()
	g.vars, g.at, g.left = append([]taskVar{}, g.sigs[i]...), i, 3+g.r.IntN(6)
	fmt.Fprintf(&g.b, "fn f%d(d: Desk", i)
	for _, p := range g.vars {
		fmt.Fprintf(&g.b, ", %s: %s", p.name, p.typ)
	}
	g.b.WriteString(") -> U32 or Bad {\n")
	g.write("var n: U32 = next(d)?\n+n num!", 1)
	for g.left > 0 {
		g.statement(1)
	}
	if root { // what every program has, and the functions that no other may have
		g.write("let z = pair_of(d)?\nn = mix(z.a, b: mix(n, b: z.b))\nfor x in bytes_of(d)? { n = mix(n, b: x) }\n"+
			"n = mix(n, b: take_list(d, xs: bytes_of(d)?) else |e| code(e))\nfor x in few_of(d)? { n = mix(n, b: x) }", 1)
		for j := 4 + i; j < len(g.sigs); j += 4 {
			g.call(j)
		}
	}
	g.use(0)
	g.b.WriteString("return n\n}\n")
	return g.b.String()
}

// use mixes every variable made since from into the answer, and ends its scope:
// what a wait lost is then seen, and none is unused.
func (g *taskGen) use(from int) {
	for _, v := range g.vars[from:] {
		how := "$use_" + v.kind
		if v.mutable && v.name != "n" {
			how += "!"
		}
		if v.kind != "" {
			g.b.WriteString(strings.ReplaceAll(g.fill(how), "#", v.name) + "\n")
		}
	}
	g.vars = g.vars[:from]
}

func (g *taskGen) find(kinds string, mutable bool) (taskVar, bool) {
	var out []taskVar
	for _, v := range g.vars {
		if v.kind != "" && strings.Contains(kinds, v.kind) && (v.mutable || !mutable) {
			out = append(out, v)
		}
	}
	if len(out) == 0 {
		return taskVar{}, false
	}
	return out[g.r.IntN(len(out))], true
}

// inScope is a piece that depends on where it is.
func (g *taskGen) inScope(piece string) string {
	switch kind, change := strings.CutSuffix(piece, "!"); kind {
	case "one", "loop":
		return "$" + kind
	case "call":
		if g.at+1 < len(g.sigs) {
			return "$call"
		}
		return ""
	case "jump":
		if g.loops > 0 {
			return g.pick("break", "continue")
		}
		return ""
	case "any":
		v, _ := g.find("list few view", false)
		return v.name
	default:
		v, _ := g.find(kind, change)
		return v.name
	}
}

func (g *taskGen) statement(depth int) {
	g.left--
	of := g.pick("plain", "plain", "plain", "new_pair", "new_row", "new_list", "new_few", "block", "block", "block", "block")
	if depth >= 3 && of == "block" {
		of = "plain" // blocks are nested four deep at most
	}
	g.write(g.choose(g.rules[of]), depth)
}

// write writes the lines of text, a statement at depth.
func (g *taskGen) write(text string, depth int) {
	g.names++
	var open []int // the first variable of each block
	for _, l := range strings.Split(strings.ReplaceAll(text, "@", fmt.Sprintf("v%d", g.names)), "\n") {
		if l[0] == '}' {
			last := len(open) - 1
			g.use(open[last])
			open = open[:last]
		}
		switch {
		case l == "$block" || l == "$loop":
			if l == "$loop" {
				g.loops++
				defer func() { g.loops-- }()
			}
			for range 1 + g.r.IntN(3) {
				g.statement(depth + len(open))
			}
		case l == "$one":
			g.statement(depth + len(open))
		case l == "$call":
			g.call(g.at + 1 + g.r.IntN(len(g.sigs)-g.at-1))
		case l[0] == '+':
			name, kind, _ := strings.Cut(l[1:], " ")
			kind, mutable := strings.CutSuffix(kind, "!")
			g.vars = append(g.vars, taskVar{name: name, kind: kind, mutable: mutable})
		default:
			g.b.WriteString(g.fill(l) + "\n")
		}
		if strings.HasSuffix(l, "{") {
			open = append(open, len(g.vars))
		}
	}
}

// call calls the j-th function with what is in scope, or what it makes.
func (g *taskGen) call(j int) {
	call := fmt.Sprintf("f%d(d", j)
	used := map[string]bool{"n": true}
	for _, p := range g.sigs[j] {
		kinds := p.kind
		if kinds == "view" {
			kinds = "list few view"
		}
		sink := strings.HasPrefix(p.typ, "sink")
		v, ok := g.find(kinds, p.mutable)
		if !ok || used[v.name] || sink { // given away, one from outside a loop is gone in its next turn
			g.write(g.choose(g.rules["new_"+strings.Replace(p.kind, "view", "few", 1)]), 1)
			v = g.vars[len(g.vars)-1]
		}
		used[v.name] = true
		if sink {
			g.vars[len(g.vars)-1].kind = ""
		}
		call += ", " + p.name + ": " + v.name
	}
	g.write(g.pick("n = mix(n, b: "+call+")?)", "n = mix(n, b: "+call+") else |e| code(e))", "n = mix(n, b: "+call+") else |e| code(e))"), 1)
}
