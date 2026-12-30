// Loops: for over a range or a collection, and while.

package check

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// bounds checks the range r and gives it as lo..hi, with hi past the last value. Its
// integers are least at the least, and hi is most at the most. What the bounds read
// counts in the order that the caller checks them in.
func (fc *fnCtx) bounds(r *ast.RangeExpr) (lo, hi val, least, most *big.Int, ok bool) {
	lo, hi = fc.quantity(r.Lo), fc.quantity(r.Hi)
	from, ok1 := isInt(lo.t)
	to, ok2 := isInt(hi.t)
	if !ok1 || !ok2 {
		if lo.t != invalid && hi.t != invalid {
			fc.errorf(diag.CheckType, r.Span, "a range has integer bounds")
		}
		return bad(), bad(), nil, nil, false
	}
	most = to.Hi
	if r.Inclusive {
		hi.smt, most = "(+ "+hi.smt+" 1)", new(big.Int).Add(most, big.NewInt(1))
	}
	return lo, hi, from.Lo, maxOf([]*big.Int{from.Lo, most}), true
}

// walked is what a for goes over: a range, or the elements of a list or an array.
type walked struct {
	elem       types.Type
	first, end string   // where the counter starts, and what it stays below; or ""
	most       *big.Int // of end
	elems      string   // the solver's array of the elements, or ""; none for a range
	root       *Var     // the variable the elements are in, if any
}

func (fc *fnCtx) walkedRange(r *ast.RangeExpr) walked {
	var lo, hi val
	var least, most *big.Int
	ok := false
	fc.inOrder(true, func() { lo, hi, least, most, ok = fc.bounds(r) })
	if !ok {
		return walked{elem: invalid}
	}
	w := walked{first: lo.smt, end: hi.smt, most: most}
	last := maxOf([]*big.Int{least, new(big.Int).Sub(most, big.NewInt(1))})
	// It is an integer like any other: its range must fit I64 or U64 (spec 4.1),
	// or the emitted counter cannot hold it.
	if t := types.RangeOf(least, last); t.Fits64() {
		w.elem = t
		fc.loopMax(r, lo, hi)
	} else {
		w.elem = invalid
		fc.errorf(diag.CheckRange, r.Span, "the loop variable has range %s..=%s, which does not fit I64 or U64", t.Lo, t.Hi).Expected = "bounds whose range fits I64 or U64"
	}
	return w
}

func (fc *fnCtx) walkedList(x *ast.ForStmt) walked {
	var v val
	if fc.walksInPlace(x) {
		v = fc.inPlace(x.Iter, nil)
	} else {
		v = fc.value(x.Iter, nil)
	}
	t, ok := v.t.(*types.Coll)
	if !ok {
		if v.t != invalid {
			fc.errorf(diag.CheckType, x.Iter.ExprSpan(), "%s cannot be iterated", v.t)
		}
		return walked{elem: invalid}
	}
	if t.Kind != types.KindList && t.Kind != types.KindArray {
		fc.errorf(diag.CheckType, x.Iter.ExprSpan(), "a %s is not iterated; take its elements with pop", t)
	}
	return walked{elem: t.Elem, first: "0", end: v.len, most: big.NewInt(t.Cap), elems: v.elems, root: v.root}
}

func (fc *fnCtx) forStmt(x *ast.ForStmt) {
	if to := fc.tableRef(x.Iter); to != nil {
		fc.tableFor(x, to)
		return
	}
	if x.Key != nil || x.Edit {
		fc.errorf(diag.CheckType, x.Span, "keys and edit apply to loops over tables")
		return
	}
	var w walked
	r, isRange := x.Iter.(*ast.RangeExpr)
	if isRange {
		w = fc.walkedRange(r)
	} else {
		w = fc.walkedList(x)
	}
	lp := fc.loopHead(x.Span, x.Body)
	counted := w.first != "" && w.end != ""
	if counted {
		lp.ctr, lp.ctrEntry, lp.ctrHi = fc.newCounter(), w.first, w.most
	}
	loop := fc.turns(lp, x, func(loop *loopCtx) {
		fc.pushScope()
		v := fc.newVar(x.Var.Name, w.elem, false)
		fc.c.def(fc.x.f, &x.Var, v)
		if counted {
			fc.assume(fmt.Sprintf("(<= %s %s)", w.first, lp.ctr))
			fc.assume(fmt.Sprintf("(< %s %s)", lp.ctr, w.end))
			if isRange {
				fc.bind(v, val{t: w.elem, smt: lp.ctr})
			} else if w.elems != "" && !hasVar(lp.changed, w.root) {
				fc.bind(v, val{t: w.elem, smt: fmt.Sprintf("(select %s %s)", w.elems, lp.ctr)})
			}
		}
		fc.turn(lp, loop, x.Body)
		fc.popScope()
	})
	fc.loopKeeps(x, lp.changed, w.root)
	if !fc.exitLoop(loop, lp) && counted {
		// With no break the loop ran to its end and no further: the counter
		// stopped at the bound, or where it started when that is past it.
		// The upper half is what bounds a length the loop grew (xs.len == n
		// after n pushes).
		fc.assume(fmt.Sprintf("(>= %s %s)", lp.ctr, w.end))
		fc.assume(fmt.Sprintf("(<= %s (ite (<= %s %s) %s %s))", lp.ctr, w.first, w.end, w.end, w.first))
	}
}

// loopKeeps refuses a loop whose body changes the growable list it walks, or moves
// it. A bounded list is copied first; a growable one cannot be.
func (fc *fnCtx) loopKeeps(x *ast.ForStmt, changed []*Var, walked *Var) {
	v := walked
	if !hasVar(changed, v) {
		v = fc.givenAway(x)
	}
	if v != nil && types.Growable(v.Type) {
		fc.errorf(diag.CheckType, x.Iter.ExprSpan(), "the loop over %s changes it, and a growable list is not copied; count over 0..%s.len, or change it after", v.Name, v.Name)
	}
}

// givenAway is the growable list that x walks, all of it or a slice, when the
// body moves it, or nil: another then owns what the loop reads, and may change
// it. A return of the list ends the loop with it.
func (fc *fnCtx) givenAway(x *ast.ForStmt) *Var {
	n := rootName(x.Iter)
	if n == nil {
		return nil
	}
	var given *Var
	info, last := fc.c.info, map[ast.Expr]bool{}
	ast.Walk(x.Body, func(m any) {
		switch m := m.(type) {
		case *ast.ReturnStmt:
			last[ast.Unparen(m.Value)] = true
		case *ast.Name:
			if v, ok := info.Refs[m].(*Var); ok && info.Moves[m] && !last[m] && v == info.Refs[n] {
				given = v
			}
		}
	})
	return given
}

// unforgotten names something that end, the state where a turn ends, does not have
// as base does, though base has it as it was before the loop: changedIn
// reads what a body changes from its text, and passed this over. Of several it is the
// first by name.
func unforgotten(pre, base, end state) string {
	var names []string
	for v, was := range base.ver {
		if end.ver[v] != was && pre.ver[v] == was {
			names = append(names, v.Name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return slices.Min(names)
}

// alsoMoved adds to the state what the paths es moved out of the variables it has.
func (fc *fnCtx) alsoMoved(es []edge) {
	for _, e := range es {
		for v := range e.st.moved {
			if _, has := fc.st.ver[v]; has {
				fc.st.moved[v] = true
			}
		}
	}
}

func hasVar(vs []*Var, v *Var) bool {
	for _, w := range vs {
		if w == v {
			return true
		}
	}
	return false
}

func (fc *fnCtx) whileStmt(x *ast.WhileStmt) bool {
	lp := fc.loopHead(x.Span, x) // the condition runs each time too
	// tested is what is known where the loop ends without a break: right after
	// the condition, which may have changed something, was found false.
	var tested edge
	loop := fc.turns(lp, x, func(loop *loopCtx) {
		fc.pushScope()
		test, bind := fc.cond(x.Cond)
		tested = edge{facts: slices.Clone(fc.facts), st: fc.st.clone()}
		if x.Cond.Pat == nil {
			tested.facts = append(tested.facts, "(not "+test+")")
		}
		bind()
		fc.assume(test)
		fc.turn(lp, loop, x.Body)
		fc.popScope()
	})
	b, ok := x.Cond.X.(*ast.BoolLit)
	forever := ok && b.Value && x.Cond.Pat == nil // never ends without a break
	if !loop.hasBreak {
		fc.facts, fc.st = tested.facts, tested.st
		return forever
	}
	if !forever {
		loop.breaks = append(loop.breaks, tested)
	}
	fc.exitLoop(loop, lp)
	return false
}

// loopMax proves that a loop over the range it, with the bounds lo and hi
// (hi past the last value), runs at most the project's loop_max times,
// when the project sets one. Tests are not bound by it.
func (fc *fnCtx) loopMax(it *ast.RangeExpr, lo, hi val) {
	max := fc.c.prog.Proj.Manifest.LoopMax
	if max <= 0 || fc.test != nil {
		return
	}
	count := exprString(it.Hi) + " - " + exprString(it.Lo)
	if it.Inclusive {
		count += " + 1"
	}
	fc.owe(diag.ProveLoop, it.Span,
		fmt.Sprintf("the loop is not proven to run at most %d times (loop_max)", max),
		fmt.Sprintf("%s <= %d", count, max), "(<= (- %[1]s %[2]s) %[3]s)", hi, lo, number(max))
}
