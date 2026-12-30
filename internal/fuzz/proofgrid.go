package fuzz

import (
	"slices"
	"strings"
)

// The grid has a row for each place where the grammar (SPEC 18) lets an expression or a
// block stand, and a column for each thing that it can change there. The checker goes
// through a place once, and what runs may do so never or many times, or before what
// stands beside it. A cell is the setup of its column, the row, and a use of what was
// known before.

// gridRows are the places. $I is a value 0 or 1, $K a statement, $N what stands beside,
// $L a list with two elements; $maybe and $times tell whether, and how many times. In a
// row that starts with ! nothing may change.
var gridRows = map[string]string{
	"let": "let _@ = $I", "let_": "let _ = $I", "value": "last = $I", "block": "$K", "paren": "let _@ = ($I)",
	"target_idx": "ar[$I] = $N", "target_opidx": "ar[$I] *= 1", "opvalue": "var @: Int in 0..=5 = 0\n@ += $I\nlast = @",
	"own_target": "$L[$I] = 7", "own_idx": "last = $L[$I]", "own_view": "wipes($L[0..$I])", "own_from": "let @ = $L[$I..]\nlast = @.len",
	// Loops.
	"for_lo": "for @ in $I..n % 4 + 2 { unseen(@) }", "for_hi": "for @ in 0..$I { unseen(@) }", "for_list": "for @ in listed($I) { unseen(@) }",
	"for_body": "for _@ in 0..$times {\n$K\n}", "for_after": "for @ in 0..$times {\nif @ == 1 { continue }\nif @ == 2 { break }\n$K\n}",
	"for_table": "for @ in items {\nunseen(@.n)\n$K\n}", "for_edit": "for @ in edit items {\n@.n = 1\n$K\n}",
	"while_cond": "var @: U32 = 0\nwhile $I == 1 {\nif @ > 3 { break }\n@ += 1\n}", "while_and": "var @: U32 = 0\nwhile $maybe && $I == 1 {\nif @ > 3 { break }\n@ += 1\n}",
	"while_is": "var @: U32 = 0\nwhile maybe($I) is some(@x) {\nif @ > 3 { break }\n@ = @ + @x % 2 + 1\n}", "while_body": "var @: U32 = 0\nwhile @ < 3 && $maybe {\n@ += 1\n$K\n}",
	"par_list": "let @z = listed(1)\nparallel for @p in split(@z[$I..], size: 1) { let _ = @p.@z.len }", "par_bound": "let @z = listed(1)\nparallel for @p in split(@z[0..$I], size: 1) { let _ = @p.@z.len }",
	"par_size": "let @z = listed(1)\nparallel for @p in split(@z, size: 1 + $I) { let _ = @p.@z.len }", "par_body": "let @z = listed(1)\nparallel for @p in split(@z, size: 1) {\nlet _ = @p.@z.len\n$K\n}",
	"par_then": "let @z = listed(1)\nparallel for @p in split(@z, size: 1) { @p.@z.len } in order |@m| {\nunseen(@m)\n$K\n}",
	// Channels and tasks.
	"sel_within":  gridChan + "select within: $I {\n@h -> |@x| {\nunseen(@x)\n}\n@h closed -> {\nunseen(1)\n}\ntimeout -> {\nunseen(2)\n}\n}",
	"sel_recv":    gridChan + "if $maybe { @h.send(1, within: 0) else |e| { c = e == Closed } }\nselect within: 0 {\n@h -> |@x| {\nunseen(@x)\n$K\n}\n@h closed -> {\nunseen(1)\n}\ntimeout -> {\nunseen(2)\n}\n}",
	"sel_closed":  gridChan + "if $maybe { @h.close() }\nselect within: 0 {\n@h -> |@x| {\nunseen(@x)\n}\n@h closed -> {\n$K\n}\ntimeout -> {\nunseen(2)\n}\n}",
	"sel_sent":    gridChan + "if !$maybe { @h.close() }\nlet @v: U32 = 1\nselect within: 0 {\n@h <- @v -> {\n$K\n}\n@h closed -> {\nunseen(1)\n}\ntimeout -> {\nunseen(2)\n}\n}",
	"sel_timeout": gridChan + "if !$maybe { @h.close() }\nselect within: 0 {\n@h -> |@x| {\nunseen(@x)\n}\n@h closed -> {\nunseen(1)\n}\ntimeout -> {\n$K\n}\n}",
	"chan_send":   gridChan + "@h.send($I, within: 0) else |e| { c = e == Closed }", "chan_within": gridChan + "let _@ = @h.recv(within: $I) else |e| {\nlast = if e == Closed { 1 } else { 2 }\n0\n}",
	"go_arg":    "let @t = go heavy unseen($I) else |e| {\nlast = code(e)\nreturn\n}\n@t.join(within: 1000) else |e| { last = code(e) }",
	"heavy_arg": "last = heavy least($I, b: 1) within: 1000 else |e| code(e)", "heavy_within": "last = heavy least(1, b: 1) within: 1000 + $I else |e| code(e)",
	// What a failure does, or none.
	"ques": "let _@ = okay($I) else |e| {\nc = e == Odd\nreturn\n}", "else_opt": "let _@ = maybe(if $maybe { 0 } else { 1 }) else $I",
	"else_bind": "let _@ = okay(if $maybe { 0 } else { 1 }) else |e| {\nc = e == Odd\n$K\n1\n}", "else_val": "let _@ = okay(if $maybe { 0 } else { 1 }) else |e| spent(e) % 2 + $I",
	// Operators.
	"bin_l": "let _@ = $I + $N", "bin_r": "let _@ = $N + $I", "cmp_l": "let _@ = $I == $N", "cmp_r": "let _@ = $N == $I",
	"and_l": "let _@ = $I == 1 && $N == 0", "and_r": "let _@ = $maybe && $I == 1", "or_r": "let _@ = !$maybe || $I == 1", "unary": "let _@ = !($I == 1)", "neg": "let _@ = -$I",
	"member": "let _@ = duo($I).a", "idx_base": "let _@ = arr($I)[$N % 2]", "idx": "let _@ = ar[$I]", "slice_lo": "let _@ = total(ar[$I..])", "slice_hi": "let _@ = total(ar[0..$I])",
	// Arguments.
	"arg_let": "let _@ = least($N, b: $I)", "arg_first": "let _@ = least($I, b: $N)", "arg_inout": "adds(ar[$I], by: $N)", "arg_set": "fills(ar[$I], n: $N)", "arg_view": "clean(ar[0..$I])",
	"arg_beside": "adds(m, by: $I)", "arg_sink": "let @z = listed(1)\nlet _@ = takes(@z, k: $I)", "recv": "xs.push($I) else |e| { c = e == Full }", "recv_trunc": "if xs.len >= 2 { xs.truncate($I) }",
	"recv_append": "xs.append(few($I)) else |e| { c = e == Full }", "word": "var @: Bytes[max 8] = [0, 0, 0, 0, 0]\nwrite_be(@, at: $I, value: m)", "word_val": "var @: Bytes[max 8] = [0, 0, 0, 0, 0]\nwrite_be(@, at: 0, value: least($I, b: 1))",
	"minmax": "let _@ = min($N, $I)", "clamp": "let _@ = clamp($I, lo: 0, hi: 1)", "generic": "let @: U32 = 3\nlet _@ = other(@, b: $I)",
	"fnlit_val": "let _@ = times($times, f: fn(@q) -> @q % 9 + $I > 90)", "fnlit_block": "let _@ = times($times, f: fn(@q) {\n$K\nreturn @q > 90\n})", "fnval": "let _@ = times($times, f: $F)",
	// Two parts, and fields in another order than they are declared in (arguments cannot be).
	"two_args": "let _@ = three($I, b: 1, c: $N)", "two_fields": "let _@ = Duo { b: $I, a: $N }",
	"two_item":  "let _@ = items.insert(Item { n: $N, xs: [$I] }) else |e| {\nc = e == Full\nreturn\n}",
	"two_slice": "let _@ = total(ar[$I..2 + $N % 2])", "two_range": "for @ in $I..2 + $N { unseen(@) }", "two_clamp": "let _@ = clamp(5, lo: $I, hi: 2 + $N)",
	"two_op": "ar[$I] = ar[$I] % 9 + $N", "two_push": "g[$I].push($N % 2) else |e| { c = e == Full }", "two_deep": "rs[$I].of.a = $N",
	"two_word": "var @: Bytes[max 8] = [0, 0, 0, 0, 0]\nwrite_be(@, at: $I, value: least($N, b: 1))", "two_split": "let @z = listed(1)\nparallel for @p in split(@z[$I..], size: 1 + $N) { let _ = @p.@z.len }",
	"two_heavy": "last = heavy least($I, b: 1) within: 1000 + $N else |e| code(e)", "two_heavies": "last = heavy three(1, b: $I, c: $N) within: 1000 else |e| code(e)",
	"two_send": gridChan + "@h.send($I, within: $N % 2) else |e| { c = e == Closed }", "two_go": "let @t = go heavy gone($N, b: $I) else |e| {\nlast = code(e)\nreturn\n}\n@t.join(within: 1000) else |e| { last = code(e) }",
	"two_match": "let _@ = match $I {\n0 -> 1\n_ -> $N\n}", "two_if": "let _@ = if $I == 1 { $N } else { $N }", "two_else": "let _@ = okay(if $I == 9 { 1 } else { 0 }) else |e| spent(e) % 2 + $N",
	// Tables. The condition runs for each row, and may only read.
	"tab_id": "if items.get(row_of($I) else { return }) is some(@) { unseen(@.n) }", "tab_drop": "items.drop(row_of($I) else { return })", "tab_insert": "let _@ = items.insert(new_item($I)) else |e| {\nc = e == Full\nreturn\n}",
	"tab_find": "!let _@ = items.find(.n == $I) != none", "tab_where": "!let _@ = items.remove_where(.n == $I)", "tab_findnot": "!let _@ = items.find(.n < 60 && $I == 0) != none",
	"tab_none": "empties()\nlet _@ = items.find($I == 1) != none", "tab_nowhere": "empties()\nlet _@ = items.remove_where($I == 1)",
	// Values with parts, and ways.
	"some": "let _@ = some($I)", "payload": "let _@ = Kind.One($I)", "field": "let _@ = Duo { a: $N, b: $I }", "elem": "let _@: Array[U32, 2] = [$N, $I]",
	"if_cond": "if $I == 1 { unseen(1) }", "if_is": "if maybe($I) is some(@) { unseen(@) }", "if_then": "if $maybe {\n$K\n}", "if_thenval": "let _@ = if $maybe { $I } else { 0 }",
	"if_else": "if !$maybe { unseen(1) } else {\n$K\n}", "if_elseval": "let _@ = if !$maybe { 0 } else { $I }", "match_x": "let _@ = match $I {\n0 -> 1\n_ -> 0\n}",
	"match_arm": "let _@ = match if $maybe { 1 } else { n % 9 + 2 } {\n2 -> 1\n1 -> $I\n_ -> 0\n}", "match_block": "match if $maybe { 1 } else { n % 9 + 2 } {\n2 -> unseen(1)\n1 -> {\n$K\n}\n_ -> unseen(2)\n}",
}

const gridChan = "let @h: Chan[U32, max 1] = chan() else |e| {\nlast = code(e)\nreturn\n}\n"

// gridColumn is one change. What a column leaves out, the rows that ask for it do not have.
type gridColumn struct {
	setup, value, after string
	beside, list, named string // $N, $L and $F
	times               string // what calls a function that does this, when not times: it says what that writes
	reads               bool   // it changes nothing, and may stand in a condition
}

const (
	gridBig = "big = []\nbig.push(7) else |e| {\nc = e == NoMemory\nreturn\n}\nbig.push(7) else |e| {\nc = e == NoMemory\nreturn\n}\n"
	gridRow = "empties()\nlet @_i = items.insert(Item { n: 1, xs: [1, 2] }) else |e| {\nc = e == Full\nreturn\n}\nunseen(items.at(@_i).n)\n"
	gridSet = gridRow + "let @_r = items.edit(@_i) else return\n@_r.xs = [1, 2]\n"
)

var gridColumns = map[string]gridColumn{
	"plain": {setup: "xs = [1, 2, 3]\n", value: "plain()", list: "xs", named: "plain_of", reads: true},
	// What was known before is used after.
	"var":   {setup: "n = 0\n", value: "nine(n)", after: "last = ar[n]"},
	"once":  {setup: "n = 0\n", value: "counts(n)", after: "last = ar[n + 1]"},
	"ran":   {setup: "n = 0\n", value: "counts(n)", after: "last = ar[3 - n]"},
	"move":  {setup: gridBig, value: "eaten(big)", after: "last = big[0]\nbig = []"},
	"state": {setup: "seen.n = 0\n", value: "nine_seen()", after: "last = ar[seen.n]", times: "times_seen("},
	"rows":  {setup: gridRow, value: "swaps()", after: "last = items.at(@_i).n", times: "times_all("},
	"view":  {setup: gridSet, value: "swaps()", after: "last = @_r.n", times: "times_all("},
	"init":  {setup: "var @_z: Int in 5..=7\n", value: "sets(@_z)", after: "last = ar[@_z - 5]"},
	"fact":  {setup: "m = d % 9\n", value: "(small(m) else |e| {\nleaves(e)\nreturn\n})", after: "last = ar[m]", reads: true},
	// It never returns, so what is after it could be proven of anything.
	"never": {value: "spins()", after: "last = ar[n]", named: "spins_of", reads: true},
	// Both change it, and the one after the other gives 3, or 4 the other way round.
	"both":       {setup: "n = 1\n", value: "counts(n)", beside: "twos(n)", after: "last = ar[n - 4]\nlast = ar[n - 1]"},
	"both_state": {setup: "seen.n = 1\n", value: "counts(seen.n)", beside: "twos(seen.n)", after: "last = ar[seen.n - 4]\nlast = ar[seen.n - 1]"},
	// What stands beside it reads what it changes.
	"by_var":   {setup: "n = 0\n", value: "nine(n)", beside: "ar[n] % 9"},
	"by_state": {setup: "seen.n = 0\n", value: "nine_seen()", beside: "ar[seen.n] % 9", times: "times_seen("},
	"by_list":  {setup: "xs = [1, 2, 3]\n", value: "cuts(xs)", beside: "xs[2] % 9", list: "xs"},
	"by_move":  {setup: gridBig, value: "eaten(big)", after: "big = []", beside: "big[0] % 9", list: "big"},
	"by_at":    {setup: gridRow, value: "swaps()", beside: "items.at(@_i).n % 9", times: "times_all("},
	"by_view":  {setup: gridSet, value: "swaps()", beside: "@_r.n % 9", list: "@_r.xs", times: "times_all("},
}

// gridInner are places in a place: what stands where $I does in a row, in one program.
var gridInner = []string{"$I", "$I", "min($I, 1)", "least($I, b: 1) % 2", "(1 - $I)", "ar[$I] % 2", "arr($I)[0] % 2", "duo($I).a % 2",
	"total(ar[$I..]) % 2", "(maybe(0) else $I) % 2", "(if $maybe { $I } else { 0 })", "(if $maybe && $I == 1 { 1 } else { 0 })"}

// gridCell gives the statements of a cell, or nothing when there is none.
func gridCell(row, column, inner string) string {
	text, col := gridRows[row], gridColumns[column]
	text, strict := strings.CutPrefix(text, "!")
	if col.beside != "" && !strings.Contains(text, "$N") && !strings.Contains(text, "$L") ||
		strings.Contains(text, "$L") && col.list == "" || strings.Contains(text, "$F") && col.named == "" {
		return ""
	}
	if !strings.Contains(col.value, "\n") { // blaise fmt has its own ways with a block in brackets
		text = strings.ReplaceAll(text, "$I", inner)
	}
	maybe, times := "$maybe", "$times"
	if column == "never" { // only where it does not run: the program has to end
		if !strings.Contains(text, "$maybe") && !strings.Contains(text, "$times") && !strings.Contains(text, "empties()") {
			return ""
		}
		maybe, times = "no()", "nought()"
	}
	if col.beside == "" {
		col.beside = "p.a % 2"
	}
	if strict && !col.reads {
		text = "!" + text
	}
	if col.times != "" {
		text = strings.ReplaceAll(text, "times(", col.times)
	}
	text = strings.NewReplacer("$maybe", maybe, "$times", times, "$K", "let _ = "+col.value, "$I", col.value,
		"$N", col.beside, "$L", col.list, "$F", col.named).Replace(text)
	return strings.TrimSuffix(col.setup+text+"\n"+col.after, "\n")
}

// gridCells are all of them: those that any program can have, and those about a table.
func gridCells(inner string) (plain, table []string) {
	for row := range gridRows {
		for column := range gridColumns {
			cell := gridCell(row, column, inner)
			switch {
			case cell == "":
			case slices.ContainsFunc(gridTables, func(t string) bool { return strings.Contains(cell, t) }):
				table = append(table, cell)
			default:
				plain = append(plain, cell)
			}
		}
	}
	slices.Sort(plain) // a seed makes the same program each time
	slices.Sort(table)
	return plain, table
}

var gridTables = []string{"items", "swaps", "empties", "row_of", "new_item", "times_all"}

const gridTypes = `type Duo {
  a: U32
  b: U32
}

type Two[T] {
  a: T
  b: T
}

enum Kind { One(U32), Nil }

`

const gridHelpers = `

fn yes() -> Bool { return true }

fn no() -> Bool { return false }

fn nought() -> Int in 0..=3 { return 0 }

fn some_times() -> Int in 0..=3 { return 3 }

fn plain() -> Int in 0..=1 { return 1 }

fn plain_of(q: U32) -> Bool { return q > 90 }

fn nine(n: inout U32) -> Int in 0..=1 {
  n = 9
  return 1
}

fn counts(n: inout U32) -> Int in 0..=1
  ensures n == old(n) % 50 + 1
{
  n = n % 50 + 1
  return if n > 3 { 0 } else { 1 }
}

fn twos(n: inout U32) -> Int in 0..=1
  ensures n == old(n) % 50 * 2
{
  n = n % 50 * 2
  return if n > 90 { 0 } else { 1 }
}

fn three(a: U32, b: U32, c: U32) -> U32 { return max(a, max(b, c)) }

fn gone(a: U32, b: U32) {
  unseen(max(a, b))
}

fn eaten(xs: sink Bytes) -> Int in 0..=1 { return if xs.len > 5 { 0 } else { 1 } }

fn nine_seen() -> Int in 0..=1
  writes seen
{
  seen.n = 9
  return 1
}

fn empties()
  writes items
{
  let _ = items.remove_where(.n >= 0)
}

fn swaps() -> Int in 0..=1
  writes items, seen
{
  empties()
  let _ = items.insert(Item { n: 77, xs: [] }) else {
    seen.n = 1
    return 1
  }
  return 1
}

fn new_item(n: U32) -> Item { return Item { n, xs: [] } }

fn row_of(n: U32) -> ItemId?
  reads items
{
  return items.find(.n == n)
}

fn sets(z: set Int in 5..=7) -> Int in 0..=1 {
  z = 6
  return 1
}

fn small(n: U32) -> Int in 0..=1 or Bad
  ensures n < 2
{
  if n >= 2 { fail Odd }
  return n
}

fn leaves(e: Bad)
  writes seen
{
  seen.n = spent(e)
}

fn spins() -> Int in 0..=1
  ensures 1 == 2
{
  while true {}
}

fn spins_of(q: U32) -> Bool
  ensures 1 == 2
{
  while q >= 0 {}
  return spins() == 1
}

fn maybe(n: U32) -> U32? { return if n > 0 { some(n) } else { none } }

fn okay(n: U32) -> Int in 0..=1 or Bad {
  if n == 0 { fail Odd }
  return 1
}

fn listed(n: U32) -> List[U32, max 4]
  ensures result.len == 3
{
  return [n, 0, 1]
}

fn few(n: Int in 0..=1) -> Bytes[max 8] { return [n] }

fn duo(n: U32) -> Duo { return Duo { a: n, b: 1 } }

fn arr(n: U32) -> Array[U32, 2] { return [n, 1] }

fn total(xs: View[U32]) -> U32 {
  var s: U32 = 0
  for x in xs { s = max(s, x) }
  return s
}

fn clean(xs: inout View[U32]) {
  for i in 0..xs.len { xs[i] = 0 }
}

fn adds(a: inout U32, by: U32) { a = max(a, by) }

fn takes(xs: sink List[U32, max 4], k: U32) -> U32 { return if xs.len > 5 { 0 } else { k } }

fn other[T](a: T, b: T) -> Two[T] { return Two { a, b } }

fn times(n: U32, f: fn(U32) -> Bool) -> Bool {
  for i in 0..n { if f(i) { return true } }
  return false
}

fn times_seen(n: U32, f: fn(U32) -> Bool) -> Bool
  writes seen
{
  for i in 0..n { if f(i) { return true } }
  return false
}

fn times_all(n: U32, f: fn(U32) -> Bool) -> Bool
  writes items, seen
{
  for i in 0..n { if f(i) { return true } }
  return false
}`
