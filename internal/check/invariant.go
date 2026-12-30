// Loop invariants. A loop's body is checked once with what is known at its
// head. Without invariants the head knows only the declared ranges of what
// the loop changes, which loses facts like `at <= i <= buf.len` or
// `count <= i`. The checker infers such facts itself, Houdini style: it
// guesses linear candidates from the values the loop mentions, keeps those
// that hold on entry, then checks the body in trial mode and drops every
// candidate some path back to the head breaks, until none is dropped. The
// survivors are proven: they hold on entry and every iteration keeps them.

package check

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// edge is the knowledge on a path that leaves the body: back to the head
// (the end of the body or a continue) or out of the loop (a break).
type edge struct {
	facts []string
	st    state
	ctr   string // the loop counter on this path, or ""
}

// quant is a quantity an invariant can name: an integer variable, the
// length of a collection variable, or the loop's implicit counter.
type quant struct {
	v       *Var
	path    string     // the field of v it is, "/entries", or ""
	of      types.Type // the type of v, or of that field
	isLen   bool
	counter bool
	changed bool
	hi      *big.Int // upper bound of its range, for rate candidates
}

func (qt quant) term(st state, ctr string) string {
	switch {
	case qt.counter:
		return ctr
	case qt.isLen:
		if s, ok := st.ver[qt.v]; ok {
			return q(s + qt.path + "#len")
		}
	default:
		if s, ok := st.ver[qt.v]; ok {
			return q(s + qt.path)
		}
	}
	return ""
}

// cand is one candidate invariant: form, an SMT term where %[1]s and %[2]s are a and
// b, and %[3]s and %[4]s what they were on entry.
type cand struct {
	form   string
	a, b   quant
	a0, b0 string
}

// render is c of the values that st and the counter ctr give, or "" when they do not
// have both.
func (c cand) render(st state, ctr string) string {
	a, b := c.a.term(st, ctr), c.b.term(st, ctr)
	if a == "" || b == "" {
		return ""
	}
	return fmt.Sprintf(c.form, a, b, c.a0, c.b0)
}

// assumeAll assumes cs of the values there are now. The solver is told of a field when
// code reads it, and here one may be named that no code has read yet.
func (fc *fnCtx) assumeAll(cs []cand, ctr string) {
	for _, c := range cs {
		for _, qt := range []quant{c.a, c.b} {
			if qt.path != "" {
				fc.declareSym(fc.st.ver[qt.v]+qt.path, qt.of)
			}
		}
		fc.assume(c.render(fc.st, ctr))
	}
}

// loopPlan is what is known of a loop before its body is checked.
type loopPlan struct {
	span     ast.Span
	pre      state  // on entry, before what the loop changes was forgotten
	head     state  // where each turn starts
	changed  []*Var // what a turn may change
	ctrEntry string
	ctr      string // the counter symbol at the head, or ""
	ctrHi    *big.Int
	inv      []cand // what every turn keeps
	before   int    // the number of facts without inv
}

// quantities lists what the invariants of loop n can name: integer and
// collection variables in scope that the loop mentions, tables it mentions
// or resizes, and the counter.
func (fc *fnCtx) quantities(n any, lp *loopPlan) []quant {
	var out []quant
	type place struct {
		v    *Var
		path string
	}
	seen := map[place]bool{}
	addPart := func(v *Var, path string, t types.Type) {
		if seen[place{v, path}] {
			return
		}
		seen[place{v, path}] = true
		fc.declareSym(lp.pre.ver[v]+path, t) // a candidate names it, and maybe no code has yet
		qt := quant{v: v, path: path, of: t, changed: hasVar(lp.changed, v)}
		switch t := t.(type) {
		case *types.Int:
			qt.hi = t.Hi
		case *types.Coll, *types.Text:
			qt.isLen, qt.hi = true, big.NewInt(capOf(t))
			if c, ok := t.(*types.Coll); ok && c.Kind == types.KindArray {
				qt.changed = false
			}
		default:
			return
		}
		out = append(out, qt)
	}
	add := func(v *Var) { addPart(v, "", v.Type) }
	for _, v := range lp.changed {
		add(v)
	}
	ast.Walk(n, func(x any) {
		if m, ok := x.(*ast.Member); ok {
			// Of a list in a record, only that its length stays, as it does
			// in `m.entries[i].n = 1`: every pair of quantities costs a proof.
			if v, path, t := fc.fieldOf(m); path != "" && hasVar(lp.changed, v) && isColl(t) {
				addPart(v, path, t)
			}
			return
		}
		nm, ok := x.(*ast.Name)
		if !ok {
			return
		}
		if v := fc.scope.find(nm.Name); v != nil {
			add(v)
			return
		}
		if to, ok := fc.c.lookup(fc.x, nm.Name).(*TableObj); ok {
			add(fc.tables[to.T].size)
		}
	})
	if lp.ctr != "" {
		out = append(out, quant{counter: true, changed: true, hi: lp.ctrHi})
	}
	return out
}

// gaps lists the constant gaps a bound candidate may have in loop n: the
// small positive literals it mentions and their differences. A loop that
// reads four bytes ahead under `at + 9 <= buf.len` and steps by 4 keeps
// `at + 5 <= buf.len`, a gap no single literal names.
func gaps(n any) []int64 {
	var lits []int64
	ast.Walk(n, func(x any) {
		if l, ok := x.(*ast.IntLit); ok {
			if v, ok := ParseInt(l.Text); ok && v.Sign() > 0 && v.Cmp(big.NewInt(maxGap)) <= 0 {
				lits = append(lits, v.Int64())
			}
		}
	})
	out := slices.Clone(lits)
	for _, a := range lits {
		for _, b := range lits {
			if a > b {
				out = append(out, a-b)
			}
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	return out[:min(len(out), maxGaps)]
}

// fieldOf gives the variable, the path and the type of e when it is a field
// of a record in a variable, `m` or `m.entries`.
func (fc *fnCtx) fieldOf(e ast.Expr) (*Var, string, types.Type) {
	switch x := ast.Unparen(e).(type) {
	case *ast.Name:
		if v := fc.scope.find(x.Name); v != nil {
			return v, "", v.Type
		}
	case *ast.Member:
		v, path, t := fc.fieldOf(x.X)
		if r, ok := t.(*types.Record); ok {
			if ft, ok := r.Field(x.Name.Name); ok {
				return v, path + "/" + x.Name.Name, ft
			}
		}
	}
	return nil, "", nil
}

// maxGap and maxGaps bound the gap candidates: gaps are the widths of
// fields and look-aheads, and each one costs solver calls on every loop.
const (
	maxGap  = 64
	maxGaps = 8
)

// candidates builds the candidate invariants over qs that hold on entry: of each
// quantity a that changes, that it only grows or only shrinks; of a and another one b,
// that a stays on one side of b, with a gap of ks or none; and when b changes too, that
// the two draw no closer or no further apart, and that a takes few steps for each of b.
func (fc *fnCtx) candidates(qs []quant, lp *loopPlan, ks []int64) []cand {
	var out, bounds, gapped []cand
	for _, a := range qs {
		a0 := a.term(lp.pre, lp.ctrEntry)
		if !a.changed || a0 == "" {
			continue
		}
		out = append(out, cand{"(<= %[1]s %[3]s)", a, a, a0, a0}, cand{"(>= %[1]s %[3]s)", a, a, a0, a0})
		if a.path != "" {
			continue
		}
		for _, b := range qs {
			b0 := b.term(lp.pre, lp.ctrEntry)
			if b == a || b0 == "" || b.path != "" {
				continue
			}
			bounds = append(bounds, cand{"(<= %[1]s %[2]s)", a, b, a0, b0}, cand{"(>= %[1]s %[2]s)", a, b, a0, b0})
			if !b.changed {
				continue
			}
			out = append(out, cand{"(<= (- %[1]s %[2]s) (- %[3]s %[4]s))", a, b, a0, b0},
				cand{"(>= (- %[1]s %[2]s) (- %[3]s %[4]s))", a, b, a0, b0})
			if b.hi != nil && b.hi.Sign() > 0 && a.hi != nil && a.hi.Sign() > 0 {
				k := new(big.Int).Add(a.hi, new(big.Int).Sub(b.hi, big.NewInt(1)))
				k.Quo(k, b.hi)
				if k.Cmp(big.NewInt(1)) > 0 && k.IsInt64() {
					out = append(out, cand{fmt.Sprintf("(<= (- %%[1]s %%[3]s) (* %d (- %%[2]s %%[4]s)))", k), a, b, a0, b0})
				}
			}
		}
	}
	entry := edge{facts: fc.facts, st: lp.pre, ctr: lp.ctrEntry}
	// Where a bound does not hold on entry, one with a gap does not either.
	bounds = fc.keep(bounds, []edge{entry})
	for _, c := range bounds {
		for _, k := range ks {
			g := c
			if strings.HasPrefix(c.form, "(<=") {
				g.form = fmt.Sprintf("(<= (+ %%[1]s %d) %%[2]s)", k)
			} else {
				g.form = fmt.Sprintf("(>= %%[1]s (+ %%[2]s %d))", k)
			}
			gapped = append(gapped, g)
		}
	}
	return slices.Concat(out, bounds, fc.keep(gapped, []edge{entry}))
}

// holds reports whether facts imply goal. It is a question: the answer decides
// what the checker does next, and no is no error. So a trial run asks it as any
// other does, where it takes an obligation (prove) as met: the last trial has the
// facts of the run that proves, and has to go the same way.
func (fc *fnCtx) holds(facts []string, goal string) bool {
	yes, answered := fc.answer(facts, goal)
	return yes || !answered
}

// answer is holds for what a yes that nobody gave (unanswered) would be wrong for.
func (fc *fnCtx) answer(facts []string, goal string) (yes, answered bool) {
	if goal == "" || fc.c.solver == nil {
		return false, true
	}
	a, err := fc.c.solver.Check(fc.decls, facts, goal, fc.limit())
	if err != nil {
		fc.unanswered(err, fc.here())
		return false, false
	}
	return a == Proven, true
}

func (fc *fnCtx) limit() int {
	if fc.nonlinear {
		return NonlinearSteps
	}
	return LinearSteps
}

// guesses reports which of the goals the facts imply. They are about integers, so
// floats are left out of the facts: they slow every proof tenfold.
func (fc *fnCtx) guesses(facts, goals []string) []bool {
	out := make([]bool, len(goals))
	if len(goals) == 0 || fc.c.solver == nil {
		return out
	}
	decls, facts := fc.withoutFloats(facts)
	declared := map[string]bool{}
	for _, d := range decls {
		if parts := strings.SplitN(d, "|", 3); len(parts) == 3 {
			declared[parts[1]] = true
		}
	}
	// A guess may name what is not known yet; it is wrong then.
	var ask []string
	var at []int
	for i, g := range goals {
		if g != "" && namesOnly(g, declared) {
			ask, at = append(ask, g), append(at, i)
		}
	}
	yes, err := fc.c.solver.Implied(decls, facts, ask, fc.limit())
	for k, i := range at {
		out[i] = yes[k] || err != nil && fc.unanswered(err, fc.here())
	}
	return out
}

// keep returns the candidates that hold on every edge.
func (fc *fnCtx) keep(cs []cand, edges []edge) []cand {
	for _, e := range edges {
		terms := make([]string, len(cs))
		for i, c := range cs {
			terms[i] = c.render(e.st, e.ctr)
		}
		var kept []cand
		for i, ok := range fc.guesses(e.facts, terms) {
			if ok {
				kept = append(kept, cs[i])
			}
		}
		cs = kept
	}
	return cs
}

// try checks something and leaves nothing behind but the symbols it declared, whose
// names say which trial it was. What it owes is taken as met: whatever counts is
// checked again, and proven then.
func (fc *fnCtx) try(check func()) {
	facts, views, accesses := len(fc.facts), len(fc.views), len(fc.accesses)
	diags, defs := len(fc.c.diags.Items), len(fc.c.defs)
	nvars, frame, st, outer := fc.nvars, fc.frame, fc.st.clone(), fc.trial
	fc.trials++
	fc.trial = fc.trials
	check()
	fc.trial = outer
	fc.facts, fc.views, fc.accesses = fc.facts[:facts], fc.views[:views], fc.accesses[:accesses]
	fc.c.diags.Items, fc.c.defs = fc.c.diags.Items[:diags], fc.c.defs[:defs]
	fc.nvars, fc.frame, fc.st = nvars, frame, st
}

// maxRounds bounds the rounds of the inference of one loop. A round checks
// the body once; a loop whose candidates need more rounds to settle gets
// no invariant.
const maxRounds = 32

// infer finds the invariants of the loop n whose head state is the current
// state. run checks the head and body once and records the loop's edges.
func (fc *fnCtx) infer(n any, lp *loopPlan, run func(*loopCtx)) []cand {
	if fc.c.solver == nil {
		return nil
	}
	cs := fc.candidates(fc.quantities(n, lp), lp, gaps(n))
	// Only the fixed point is proven: candidates still being dropped when
	// the rounds run out are not invariants, and assuming them can make the
	// facts after the loop contradict each other, which proves anything
	// (found by blaise fuzz: after `for i in 16..80` with eight gaps, one
	// dropped per round, h[1001] passed). Every round drops one candidate
	// at least, so this ends; maxRounds only bounds the cost, and when it
	// is reached nothing is kept.
	for round := 0; len(cs) > 0; round++ {
		if round == maxRounds {
			return nil
		}
		loop := &loopCtx{}
		fc.try(func() {
			fc.assumeAll(cs, lp.ctr)
			run(loop)
		})
		next := fc.keep(cs, loop.backs)
		if len(next) == len(cs) {
			break
		}
		cs = next
	}
	return cs
}

// edgeHere records the current knowledge as an edge of the innermost loop.
func (fc *fnCtx) edgeHere(back bool) {
	if len(fc.loops) == 0 {
		return
	}
	l := fc.loops[len(fc.loops)-1]
	e := edge{facts: append([]string(nil), fc.facts...), st: fc.st.clone(), ctr: l.ctr}
	if back {
		if l.ctr != "" {
			e.ctr = "(+ " + l.ctr + " 1)"
		}
		l.backs = append(l.backs, e)
	} else {
		l.breaks = append(l.breaks, e)
	}
}

// newCounter declares a fresh loop counter symbol. It is an integer of the solver
// and no value of the program: a loop up to the largest U64 ends one past it, and
// a range here would make every fact false.
func (fc *fnCtx) newCounter() string {
	fc.fresh++
	c := q(fmt.Sprintf("~k%d", fc.fresh))
	fc.decls = append(fc.decls, fmt.Sprintf("(declare-const %s Int)", c))
	return c
}

// exitLoop sets the knowledge after a loop: the head state, which the
// caller extends with the exit condition, or, when the body can break,
// fresh values that keep the invariants every break also keeps.
func (fc *fnCtx) exitLoop(loop *loopCtx, lp *loopPlan) bool {
	if !loop.hasBreak {
		return false
	}
	fc.alsoMoved(loop.breaks)
	kept := fc.keep(lp.inv, loop.breaks)
	fc.facts = fc.facts[:lp.before] // inv is of the head, which is gone
	fc.havoc(lp.changed)
	ctr := ""
	if loop.ctr != "" {
		ctr = fc.newCounter()
	}
	fc.assumeAll(kept, ctr)
	return true
}
