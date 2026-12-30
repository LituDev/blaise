package fuzz

import (
	"maps"
	"strings"
)

// Half of the programs have a second module, whose things have the names that the
// first gives to others of its own: what is known of the one must not be held of the
// other. Only a module reads its own states and tables, so its functions give what
// is in them.
var twin = Tree{
	"src/twin.api.blz": `const STEPS: Array[U32, 3] = [7, 8, 9]

type Seen {
  n:   Int in 0..=5
  buf: Bytes[max 2]
}

type Inner {
  a: Int in 3..=4
}

table items: Item[max 2] {
  n: Int in 0..=5
}

state seen: Seen = Seen { n: 5, buf: [1] }

/// Another number than that of main.
fn level(n: Int in 0..=9) -> Int in 0..=9

/// The same, by a promise.
fn rank(n: Int in 0..=9) -> Int in 0..=9
  ensures result == level(n)

/// Changes the state.
fn touch()
  writes seen

/// Changes the state, and answers yes or no.
fn turns() -> Bool
  writes seen

/// What the state has.
fn now() -> Int in 0..=5
  reads seen

/// How long its list is.
fn long() -> U32
  reads seen

/// Adds a row, if there is room.
fn fill() -> Bool
  writes items
  ensures items.len >= 1

/// How many rows there are.
fn count() -> U32
  reads items
  ensures result == items.len

/// A record.
fn made(n: U32) -> Inner
  ensures result.a == n % 2 + 3
`,
	"src/twin.blz": `fn level(n: Int in 0..=9) -> Int in 0..=9 {
  return 9 - n
}

fn rank(n: Int in 0..=9) -> Int in 0..=9 {
  return level(n)
}

fn touch() {
  seen = Seen { n: 1, buf: [] }
}

fn turns() -> Bool {
  seen.n = (seen.n + 1) % 6
  seen.buf = if seen.n % 2 == 0 { [1, 2] } else { [3] }
  return seen.n > 2
}

fn now() -> Int in 0..=5 {
  return seen.n
}

fn long() -> U32 {
  return seen.buf.len
}

fn fill() -> Bool {
  let _ = items.insert(Item { n: 5 }) else |e| return e != Full
  return true
}

fn count() -> U32 {
  return items.len
}

fn made(n: U32) -> Inner {
  return Inner { a: n % 2 + 3 }
}
`,
}

// twinRules are what a program with a twin has beside proofRules.
var twinRules = grammar{
	"act": {"twin.turns()", "twin.turns()", "twin.fill()"},
	"twin": {"twin.touch()", "c = twin.fill()", "if $test { twin.touch() }\ntouch()", "if $test { twin.touch() }\nseen.n = $value", "if $test { c = twin.fill() }",
		"$place = twin.now()", "$place = twin.long()", "$place = twin.count()", "$place = seen.n",
		"$place = $steps[$place % 3]", "$place = $ranks($small)", "$place = $ranks(m % 9)",
		"let @ = m % 3\nn = STEPS[@]\np.a = twin.STEPS[@]", "let @ = m % 9\nn = rank(@)\np.a = twin.rank(@)",
		"$place = twin.made($place).a", "let @ = twin.made($place)\nrs[0].of = Inner { a: $value }\n$place = @.a"},
	"asks":  {".n == look(ar, k: n)", "next(n)", ".n == $effect", "eats(big) == 3", "clears()", "twin.turns()", "$act", ".n > 60 && $act"},
	"steps": {"STEPS", "twin.STEPS"},
	"ranks": {"rank", "twin.rank", "level", "twin.level"},
}

// twinTable are those about a table of main, in a program that holds no row of it all
// the time: that one cannot ask how long it is.
var twinTable = []string{"$place = items.len",
	// The condition is asked for each row, and may only read.
	"rows() else |e| {\nc = e == Full\nreturn\n}\nn = 0\n!c = items.find($asks) != none\nlast = ar[n]\nbig = []",
	"rows() else |e| {\nc = e == Full\nreturn\n}\nn = 0\n!last = items.remove_where($asks)\nlast = ar[n]\nbig = []",
	"if items.len > $small { $place = items.len }",
	"let @a = items.insert(Item { n: $value, xs: [] }) else |e| {\nc = e == Full\nreturn\n}\nif $test { c = twin.fill() }\nlet @b = items.edit(@a) else return\n@b.n = 90\nif $test { c = twin.fill() }\n$place = @b.n\nitems.drop(@a)",
	// A loop walks what the list had, though another view adds to it.
	"let @a = items.insert(Item { n: 1, xs: [1] }) else |e| {\nc = e == Full\nreturn\n}\nn = 0\nlet @r = items.edit(@a) else return\n@r.xs = [1]\nfor _@ in @r.xs {\nlet @b = items.edit(@a) else return\n@b.xs.push(1) else |e| { c = e == Full }\nn = min(n + 1, 9)\n}\nlast = ar[n]\nitems.drop(@a)"}

const twinHelpers = `

fn level(n: Int in 0..=9) -> Int in 0..=9 {
  return n / 2
}

fn rank(n: Int in 0..=9) -> Int in 0..=9
  ensures result == level(n)
{
  return level(n)
}`

// twinned gives the program a twin.
func (g *proofGen) twinned() {
	g.twin = true
	all := g.given.writes + ", twin.items, twin.seen"
	if g.given.table == "" {
		all = "items, " + all
	}
	g.given.more = strings.ReplaceAll(g.given.more, "writes "+g.given.writes+"\n", "writes "+all+"\n")
	g.given.writes = all
	g.kinds = append(g.kinds, "twin", "twin", "twin")
	for name, texts := range twinRules {
		g.rules[name] = append(append([]string{}, proofRules[name]...), texts...)
	}
	if g.given.table == "" {
		g.given.table = proofTable
		g.rules["twin"] = append(g.rules["twin"], twinTable...)
	}
}

// withTwin is t with the files of the twin.
func withTwin(t Tree) Tree {
	maps.Copy(t, twin)
	return t
}
