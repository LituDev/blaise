package fuzz

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"strings"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/lexer"
	"github.com/LituDev/blaise/internal/token"
)

// A mutation edits the text of one source file. Mutations work on tokens and
// lines, not on the syntax tree: a change that no longer parses is refused
// by the parser in a few microseconds, and the text of every program tried
// is what a reproducer holds.

// families are the operators a mutation swaps for one another. Each family
// keeps the shape of the expression, so the result usually still parses and
// often still type-checks: what is left to stop it is the prover.
var families = [][]token.Kind{
	{token.Lt, token.Le, token.Gt, token.Ge, token.Eq, token.Ne},
	{token.Plus, token.Minus, token.Star, token.Slash, token.Percent},
	{token.Amp, token.Pipe, token.Caret, token.Shl, token.Shr},
	{token.AndAnd, token.OrOr},
	{token.PlusEq, token.MinusEq, token.StarEq},
	{token.DotDot, token.DotDotEq},
	{token.KwTrue, token.KwFalse},
}

var familyOf = func() map[token.Kind][]token.Kind {
	m := map[token.Kind][]token.Kind{}
	for _, f := range families {
		for _, k := range f {
			m[k] = f
		}
	}
	return m
}()

var kindText = map[token.Kind]string{
	token.Lt: "<", token.Le: "<=", token.Gt: ">", token.Ge: ">=", token.Eq: "==", token.Ne: "!=",
	token.Plus: "+", token.Minus: "-", token.Star: "*", token.Slash: "/", token.Percent: "%",
	token.Amp: "&", token.Pipe: "|", token.Caret: "^", token.Shl: "<<", token.Shr: ">>",
	token.AndAnd: "&&", token.OrOr: "||",
	token.PlusEq: "+=", token.MinusEq: "-=", token.StarEq: "*=",
	token.DotDot: "..", token.DotDotEq: "..=",
	token.KwTrue: "true", token.KwFalse: "false",
}

// boundaries are the integers where proofs about ranges and storage types
// change: the ends of the standard integer types, powers of two and the
// values around them.
var boundaries = func() []*big.Int {
	var out []*big.Int
	add := func(v *big.Int) {
		for _, d := range []int64{-1, 0, 1} {
			out = append(out, new(big.Int).Add(v, big.NewInt(d)))
		}
	}
	// Past 64 bits: a literal no storage type holds, which the checker must
	// refuse rather than wrap (a count of 2^64 once proved in range).
	for _, b := range []uint{1, 2, 3, 4, 7, 8, 15, 16, 31, 32, 63, 64, 65, 127, 128} {
		add(new(big.Int).Lsh(big.NewInt(1), b))
	}
	add(big.NewInt(0))
	add(big.NewInt(10))
	add(big.NewInt(100))
	add(big.NewInt(1000))
	return out
}()

// Edit is one mutation applied to a file, for the report.
type Edit struct {
	File     string `json:"file"`
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	From, To string
}

func (e Edit) String() string {
	return fmt.Sprintf("%s:%d:%d: %s -> %s", e.File, e.Line, e.Col, oneLine(e.From), oneLine(e.To))
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(nothing)"
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ..."
	}
	if len(s) > 60 {
		s = s[:57] + "..."
	}
	return s
}

// offsets maps a line and a byte column (both from 1) to a byte offset.
type offsets []int

func lineStarts(src string) offsets {
	o := offsets{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			o = append(o, i+1)
		}
	}
	return o
}

func (o offsets) at(p diag.Pos) int {
	if p.Line < 1 || p.Line > len(o) {
		return -1
	}
	return o[p.Line-1] + p.Col - 1
}

// A kind of mutation. Each campaign step draws a swarm, the kinds it may use
// (swarm testing, Groce et al. 2012): with every kind always on, the common
// ones crowd out the programs that only a few kinds together reach, such as
// constants pushed to a boundary with the guards around them left alone.
type kind int

const (
	mOp     kind = iota // an operator swapped for one of its family
	mInt                // an integer literal moved or set to a boundary
	mSwap               // the two operands of an operator exchanged
	mDelete             // a line deleted
	mDup                // a line duplicated
	mMove               // a line moved next to another
	mIdent              // a variable operand replaced by a boundary
	numKinds
)

// weights are how often each kind is drawn among those the swarm allows and
// the file offers.
var weights = [numKinds]int{mOp: 30, mInt: 30, mSwap: 8, mDelete: 12, mDup: 10, mMove: 10, mIdent: 10}

// swarm is a set of kinds, one bit each.
type swarm uint32

// allKinds lets every kind be drawn.
const allKinds swarm = 1<<numKinds - 1

func (s swarm) has(k kind) bool { return s&(1<<k) != 0 }

// newSwarm draws each kind with even odds, and at least one.
func newSwarm(r *rand.Rand) swarm {
	for {
		if s := swarm(r.Uint32()) & allKinds; s != 0 {
			return s
		}
	}
}

// offers reports whether a kind in s is among those offered.
func (s swarm) offers(offered [numKinds]bool) bool {
	for k := range numKinds {
		if offered[k] && s.has(k) {
			return true
		}
	}
	return false
}

// draw picks a kind in s among those offered, by weight. One must be: see
// offers.
func (s swarm) draw(r *rand.Rand, offered [numKinds]bool) kind {
	total := 0
	for k := range numKinds {
		if offered[k] && s.has(k) {
			total += weights[k]
		}
	}
	pick := r.IntN(total)
	for k := range numKinds {
		if offered[k] && s.has(k) {
			if pick < weights[k] {
				return k
			}
			pick -= weights[k]
		}
	}
	panic("unreachable: draw with no kind offered")
}

// mutateOnce applies one random mutation of a kind in sw to src, the text of
// file, that changes it. It returns false when the file offers nothing to
// mutate.
func mutateOnce(r *rand.Rand, file, src string, sw swarm) (string, Edit, bool) {
	for range 16 {
		out, ed, ok := tryMutation(r, file, src, sw)
		if !ok {
			return src, Edit{}, false
		}
		if out != src {
			return out, ed, true
		}
	}
	return src, Edit{}, false
}

// tryMutation applies one random mutation, which may leave the text as it
// was (a number replaced by itself, a line moved where it already is).
func tryMutation(r *rand.Rand, file, src string, sw swarm) (string, Edit, bool) {
	var d diag.List
	toks := lexer.Lex(file, src, &d)
	if d.Len() > 0 {
		return src, Edit{}, false
	}
	starts := lineStarts(src)
	var ops, ints, operands, idents []int
	for i, t := range toks {
		switch {
		case familyOf[t.Kind] != nil:
			ops = append(ops, i)
			if i > 0 && i+1 < len(toks) && simple(toks[i-1]) && simple(toks[i+1]) {
				operands = append(operands, i)
			}
		case t.Kind == token.Int:
			ints = append(ints, i)
		case t.Kind == token.Ident && operandOf(toks, i):
			idents = append(idents, i)
		}
	}
	// Lines that hold code: not blank, not a comment, not the header of a
	// declaration (deleting one only makes a parse error).
	var lines []int
	for i := range starts {
		l := lineText(src, starts, i)
		s := strings.TrimSpace(l)
		if s == "" || strings.HasPrefix(s, "//") || l == s {
			continue
		}
		lines = append(lines, i)
	}
	offered := [numKinds]bool{
		mOp: len(ops) > 0, mInt: len(ints) > 0, mSwap: len(operands) > 0,
		mDelete: len(lines) > 0, mDup: len(lines) > 0, mMove: len(lines) > 1,
		mIdent: len(idents) > 0,
	}
	if !sw.offers(offered) {
		return src, Edit{}, false
	}
	replace := func(t token.Token, to string) (string, Edit, bool) {
		a, b := starts.at(t.Pos), starts.at(t.End)
		if a < 0 || b < a || b > len(src) {
			return src, Edit{}, false
		}
		return src[:a] + to + src[b:], Edit{file, t.Pos.Line, t.Pos.Col, t.Text, to}, true
	}
	for range 8 {
		switch sw.draw(r, offered) {
		case mOp:
			t := toks[ops[r.IntN(len(ops))]]
			fam := familyOf[t.Kind]
			to := fam[r.IntN(len(fam))]
			if to == t.Kind {
				continue
			}
			return replace(t, kindText[to])
		case mInt:
			t := toks[ints[r.IntN(len(ints))]]
			return replace(t, newInt(r, t.Text))
		case mIdent:
			t := toks[idents[r.IntN(len(idents))]]
			return replace(t, newInt(r, "0"))
		case mSwap:
			i := operands[r.IntN(len(operands))]
			x, y := toks[i-1], toks[i+1]
			a, b := starts.at(x.Pos), starts.at(y.End)
			if a < 0 || b > len(src) {
				continue
			}
			mid := src[starts.at(x.End):starts.at(y.Pos)]
			to := y.Text + mid + x.Text
			return src[:a] + to + src[b:], Edit{file, x.Pos.Line, x.Pos.Col, src[a:b], to}, true
		case mDelete:
			// Delete a line: a guard, a check, an update of a bound.
			i := lines[r.IntN(len(lines))]
			l := lineText(src, starts, i)
			out := src[:starts[i]] + src[min(starts[i]+len(l)+1, len(src)):]
			return out, Edit{file, i + 1, 1, l, ""}, true
		case mDup:
			// Duplicate a line: an update done twice, a second insert.
			i := lines[r.IntN(len(lines))]
			l := lineText(src, starts, i)
			out := src[:starts[i]] + l + "\n" + src[starts[i]:]
			return out, Edit{file, i + 1, 1, l, l + "\n" + l}, true
		case mMove:
			// Move a line next to another one in the file: a check after the
			// access it guarded, a statement into another block.
			i, j := lines[r.IntN(len(lines))], lines[r.IntN(len(lines))]
			if i == j {
				continue
			}
			l := lineText(src, starts, i)
			without := src[:starts[i]] + src[min(starts[i]+len(l)+1, len(src)):]
			at := starts[j]
			if j > i {
				at -= len(l) + 1
			}
			if at < 0 || at > len(without) {
				continue
			}
			out := without[:at] + l + "\n" + without[at:]
			return out, Edit{file, i + 1, 1, l, fmt.Sprintf("moved to line %d", j+1)}, true
		}
	}
	return src, Edit{}, false
}

// operandOf reports whether the identifier toks[i] is a plain operand of an
// operator, so that a literal can stand in its place: next to an operator of
// a family, and neither a field, a call, an index, the head of a path nor
// the target of an update.
func operandOf(toks []token.Token, i int) bool {
	if i > 0 && toks[i-1].Kind == token.Dot {
		return false
	}
	if i+1 < len(toks) {
		switch toks[i+1].Kind {
		case token.Dot, token.LParen, token.LBrack:
			return false
		case token.PlusEq, token.MinusEq, token.StarEq:
			// The target of an update: a literal there does not parse.
			return false
		}
	}
	return (i > 0 && familyOf[toks[i-1].Kind] != nil) || (i+1 < len(toks) && familyOf[toks[i+1].Kind] != nil)
}

func simple(t token.Token) bool { return t.Kind == token.Ident || t.Kind == token.Int }

func lineText(src string, starts offsets, i int) string {
	end := len(src)
	if i+1 < len(starts) {
		end = starts[i+1] - 1
	}
	if starts[i] > end {
		return ""
	}
	return src[starts[i]:end]
}

// newInt replaces an integer literal by a nearby value or a boundary.
func newInt(r *rand.Rand, text string) string {
	v, ok := check.ParseInt(text)
	if !ok {
		v = big.NewInt(0)
	}
	switch r.IntN(4) {
	case 0:
		return new(big.Int).Add(v, big.NewInt(int64(r.IntN(5)-2))).String()
	case 1:
		if r.IntN(2) == 0 {
			return new(big.Int).Lsh(v, 1).String()
		}
		return new(big.Int).Rsh(v, 1).String()
	default:
		b := boundaries[r.IntN(len(boundaries))]
		if b.Sign() < 0 {
			return "0"
		}
		return b.String()
	}
}
