// Indexing, slicing and array literals, with capacity inference.

package check

import (
	"fmt"
	"math/big"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

func lenType(k types.CollKind, n int64) *types.Int {
	if k == types.KindArray {
		return types.NewInt(n, n)
	}
	return types.NewInt(0, n)
}

func (fc *fnCtx) index(x *ast.Index) val {
	base := fc.value(x.X, nil)
	idx := fc.quantity(x.Idx)
	if base.t == invalid || idx.t == invalid {
		return bad()
	}
	if tt, ok := base.t.(*types.Text); ok {
		// Reading one byte of a text is safe; writing one could break its
		// UTF-8, so a text is never an indexed place (spec 4.3).
		ct := &types.Coll{Kind: types.KindList, Elem: types.Named("U8"), Cap: tt.Max}
		base = val{t: ct, len: base.len, root: base.root}
	}
	ct, ok := base.t.(*types.Coll)
	if !ok || (ct.Kind != types.KindList && ct.Kind != types.KindArray) {
		fc.errorf(diag.CheckOperator, x.Span, "%s cannot be indexed", base.t)
		return bad()
	}
	if _, ok := isInt(idx.t); !ok {
		return fc.unfit(x.Idx, idx, "an index is an integer")
	}
	fc.inside(x, base, idx)
	v := val{t: ct.Elem}
	switch {
	case idx.smt == "":
		v = fc.freshVal(ct.Elem)
	case base.elems != "":
		v.smt = fmt.Sprintf("(select %s %s)", base.elems, idx.smt)
		if it, ok := ct.Elem.(*types.Int); ok {
			fc.assume(fmt.Sprintf("(<= %s %s %s)", smtInt(it.Lo), v.smt, smtInt(it.Hi)))
		}
	case base.path != "":
		v = fc.at(&spot{coll: base.path, elem: ct.Elem, idx: idx.smt}, ct.Elem)
	default:
		v = fc.freshVal(ct.Elem)
	}
	v.declared = true
	v.root = base.root
	return v
}

func (fc *fnCtx) slice(x *ast.Slice) val {
	anyCap := fc.anyCap
	fc.anyCap = false // for the operands
	base := fc.value(x.X, nil)
	return fc.sliceOf(x, base, anyCap)
}

// sliceOf checks the bounds of the slice x of base: a copy, or with inPlace
// a view of it.
func (fc *fnCtx) sliceOf(x *ast.Slice, base val, inPlace bool) val {
	lo := fc.quantity(x.Lo)
	if base.t == invalid || lo.t == invalid {
		return bad()
	}
	ct, ok := base.t.(*types.Coll)
	if !ok || (ct.Kind != types.KindList && ct.Kind != types.KindArray) {
		fc.errorf(diag.CheckOperator, x.Span, "%s cannot be sliced", base.t)
		return bad()
	}
	li, ok := isInt(lo.t)
	if !ok {
		return fc.unfit(x.Lo, lo, "a slice bound is an integer")
	}
	base.len = fc.lenOf(base)
	hi := val{t: types.NewInt(0, ct.Cap), smt: base.len}
	var capN int64
	if x.Hi == nil {
		c := new(big.Int).Sub(big.NewInt(ct.Cap), maxOf([]*big.Int{li.Lo, big.NewInt(0)}))
		capN = clampCap(c, ct.Cap)
	} else {
		hi = fc.quantity(x.Hi)
		if hi.t == invalid {
			return bad()
		}
		hiT, ok := isInt(hi.t)
		if !ok {
			fc.errorf(diag.CheckType, x.Hi.ExprSpan(), "a slice bound is an integer, found %s", hi.t)
			return bad()
		}
		hiMax := hiT.Hi
		if x.Inclusive {
			hi.smt = "(+ " + hi.smt + " 1)"
			hiMax = new(big.Int).Add(hiMax, big.NewInt(1))
		}
		capN = clampCap(new(big.Int).Sub(hiMax, li.Lo), ct.Cap)
	}
	width := fmt.Sprintf("(- %s %s)", hi.smt, lo.smt)
	if fc.owe(diag.ProveIndex, x.Span,
		fmt.Sprintf("slice bounds of %s are not proven within 0..=%s.len", exprString(x.X), exprString(x.X)),
		fmt.Sprintf("0 <= start <= end <= %s.len", exprString(x.X)),
		"(and (<= 0 %[1]s) (<= %[1]s %[2]s) (<= %[2]s %[3]s))", lo, hi, base) {
		if !inPlace {
			capN = fc.tightCap(x, width, capN)
		}
	}
	r := val{t: &types.Coll{Kind: types.KindList, Elem: ct.Elem, Cap: capN}, len: width}
	if inPlace {
		// Read where it is, not copied: what may not overlap base may not
		// overlap this.
		r.t = types.ViewOf(ct.Elem)
		r.root = base.root
	}
	return r
}

// tightCap is the smallest capacity c <= max for which the facts prove
// width <= c (spec 4.3: the largest value end - start can have) for the slice x.
// It is a binary search over questions to the solver; without one it keeps max.
func (fc *fnCtx) tightCap(x *ast.Slice, width string, max int64) int64 {
	if fc.c.solver == nil {
		return max
	}
	lo, hi := int64(1), max // hi is always provable
	try := func(c int64) {
		if fc.holds(fc.facts, fmt.Sprintf("(<= %s %d)", width, c)) {
			hi = c
		} else {
			lo = c + 1
		}
	}
	// The code of a loop is checked more than once, mostly with one outcome.
	if was, ok := fc.c.info.Types[x].(*types.Coll); ok && was.Cap < max {
		try(was.Cap)
	}
	if lo < hi {
		try(hi - 1) // most often nothing smaller will do, and that is the end
	}
	for lo < hi {
		try(lo + (hi-lo)/2)
	}
	return hi
}

func clampCap(c *big.Int, max int64) int64 {
	if c.Sign() <= 0 {
		return 1
	}
	if c.Cmp(big.NewInt(max)) > 0 {
		return max
	}
	return c.Int64()
}

func (fc *fnCtx) arrayLit(x *ast.ArrayLit, want types.Type) val {
	ct, ok := want.(*types.Coll) // a Queue's literal is front first
	if !ok {
		fc.errorf(diag.CheckLiteral, x.Span, "the type of this list literal is not known; annotate it")
		for _, el := range x.Elems {
			fc.expr(el, nil)
		}
		return bad()
	}
	for _, el := range x.Elems {
		fc.value(el, ct.Elem)
	}
	n := int64(len(x.Elems))
	if ct.Kind == types.KindArray && n != ct.Cap {
		fc.errorf(diag.CheckLiteral, x.Span, "%s needs %d elements, found %d", ct, ct.Cap, n)
	}
	if n > ct.Cap {
		fc.errorf(diag.CheckLiteral, x.Span, "%d elements do not fit %s", n, ct)
	}
	if ct.Grow && n != 0 {
		fc.errorf(diag.CheckLiteral, x.Span, "a growable list starts empty: its elements need memory, which push and append ask for and may not get").Expected = "[]"
	}
	return val{t: ct, len: fmt.Sprint(n)}
}
