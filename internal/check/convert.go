// Conversions to an expected type and the integer range checks behind them.

package check

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

func isInt(t types.Type) (*types.Int, bool) {
	i, ok := t.(*types.Int)
	return i, ok
}

func isFloat(t types.Type) bool { return t == types.Type(types.F32) || t == types.Type(types.F64) }

// convert checks that v can be used where want is expected, proving range
// obligations, and records the conversion on e (which may be nil).
func (fc *fnCtx) convert(e ast.Expr, v val, want types.Type) val {
	if want == nil || v.t == invalid || want == invalid || v.t == types.Type(types.Never) {
		return v
	}
	c := &conversion{fc: fc, e: e, v: v, want: want}
	if e != nil {
		c.sp = e.ExprSpan()
	}
	switch w := want.(type) {
	case *types.Int:
		return c.toInt(w)
	case types.Basic:
		if v.t == want {
			return v
		}
		return c.mismatch()
	case *types.Text:
		return c.toText(w)
	case *types.Coll:
		return c.toColl(w)
	case *types.Optional:
		return c.toOptional(w)
	}
	if v.t == types.Type(FsCap) && want == types.Type(FsReadCap) {
		v.t = want
	}
	if types.Identical(v.t, want) {
		return v
	}
	if _, ok := v.t.(*types.Int); ok && v.untyped && types.ParamHas(want, types.Number) {
		return val{t: want}
	}
	return c.mismatch()
}

// quantity is the value of e where an amount is wanted, of any type.
func (fc *fnCtx) quantity(e ast.Expr) val {
	v := fc.value(e, nil)
	if it, ok := isInt(v.t); ok && fc.mayWrap(e.ExprSpan(), it) {
		return bad()
	}
	return v
}

// mayWrap reports a value of type t where an amount is wanted. One that may have
// wrapped does not turn into an amount by itself: an overflow would pass through
// unseen (spec 4.1.1).
func (fc *fnCtx) mayWrap(sp ast.Span, t *types.Int) bool {
	if t.Mode != types.IntWrap {
		return false
	}
	fc.errorf(diag.CheckType, sp, "%s may have wrapped; bits(x) takes its bit pattern as %s, or keep it %s", t, types.Named(t.Name), t).Expected = "bits(x)"
	return true
}

// unfit reports that v, the value of e, is not of a type that will do, as takes
// says, unless what is wrong with it was reported already.
func (fc *fnCtx) unfit(e ast.Expr, v val, takes string, args ...any) val {
	if v.t != invalid {
		fc.errorf(diag.CheckType, e.ExprSpan(), takes+", found %s", append(args, v.t)...)
	}
	return bad()
}

// conversion is one use of a value v where want is expected; e is the
// expression giving v, or nil.
type conversion struct {
	fc   *fnCtx
	e    ast.Expr
	v    val
	want types.Type
	sp   ast.Span
}

func (c *conversion) mismatch() val {
	if c.e != nil {
		c.fc.errorf(diag.CheckType, c.sp, "expected %s, found %s", c.want, c.v.t).Expected = c.want.String()
	}
	return bad()
}

// record gives v the type want and notes the conversion for the emitter;
// solver tells it the range was proven, so it keeps a runtime check.
func (c *conversion) record(solver bool) val {
	if c.e != nil && !types.Identical(c.v.t, c.want) {
		c.fc.c.info.Want[c.e] = c.want
		switch w := c.want.(type) {
		case *types.Text:
			c.fc.temporary(w, true) // the wider copy the callee reads
		case *types.Coll:
			c.fc.temporary(w, w.Kind == types.KindList)
		}
		if solver {
			c.fc.c.info.Checked[c.e] = true
		}
	}
	c.v.t = c.want
	return c.v
}

func (c *conversion) toInt(w *types.Int) val {
	vt, ok := isInt(c.v.t)
	if !ok {
		return c.mismatch()
	}
	if w.Mode != types.IntWrap && c.fc.mayWrap(c.sp, vt) {
		return bad()
	}
	if w.Contains(vt) {
		return c.record(false)
	}
	if c.v.untyped {
		c.fc.errorf(diag.CheckLiteral, c.sp, "%s is outside %s", vt.Lo, w).Expected = w.String()
		return bad()
	}
	what := "value"
	if c.e != nil {
		what = exprString(c.e)
	}
	if !c.fc.owe(diag.ProveRange, c.sp,
		fmt.Sprintf("%s has range %s..=%s, not proven to fit %s", what, vt.Lo, vt.Hi, w),
		fmt.Sprintf("%s <= %s <= %s", w.Lo, what, w.Hi),
		"(<= %[1]s %[2]s %[3]s)", constant(w.Lo), c.v, constant(w.Hi)) {
		return bad()
	}
	return c.record(true)
}

func (c *conversion) toText(w *types.Text) val {
	vt, ok := c.v.t.(*types.Text)
	if !ok {
		return c.mismatch()
	}
	if vt.Max <= w.Max {
		return c.record(false)
	}
	_, isLit := c.e.(*ast.TextLit)
	if isLit {
		c.fc.errorf(diag.CheckLiteral, c.sp, "text of %d bytes does not fit %s", vt.Max, w).Expected = w.String()
		return bad()
	}
	return c.noLonger(w.Max)
}

// noLonger proves that the length of v is at most n, which want can hold.
func (c *conversion) noLonger(n int64) val {
	if !c.fc.owe(diag.ProveRange, c.sp,
		fmt.Sprintf("%s is not proven to fit %s", c.v.t, c.want), fmt.Sprintf("length <= %d", n),
		"(<= %[1]s %[2]s)", c.v, number(n)) {
		return bad()
	}
	return c.record(true)
}

func (c *conversion) toColl(w *types.Coll) val {
	if w.Lent {
		return c.toView(w)
	}
	vt, ok := c.v.t.(*types.Coll)
	if !ok || vt.Kind != w.Kind || !types.Alike(vt.Elem, w.Elem) {
		return c.mismatch()
	}
	if vt.Grow != w.Grow || vt.Lent {
		c.fc.errorf(diag.CheckType, c.sp, "%s is not %s: a growable list and a bounded one are stored differently, and a copy from one to the other is an append", c.v.t, w).Expected = "append"
		return bad()
	}
	if vt.Cap == w.Cap {
		return c.record(false)
	}
	if w.Kind == types.KindArray {
		return c.mismatch()
	}
	if vt.Cap < w.Cap {
		return c.record(false)
	}
	return c.noLonger(w.Cap)
}

func (c *conversion) toOptional(w *types.Optional) val {
	if c.v.t == types.Type(types.None) {
		return c.record(false)
	}
	vt, ok := c.v.t.(*types.Optional)
	if !ok {
		if c.e != nil {
			c.fc.errorf(diag.CheckType, c.sp, "expected %s, found %s; write some(...)", c.want, c.v.t).Expected = c.want.String()
		}
		return bad()
	}
	if types.Alike(vt.Elem, w.Elem) {
		return c.v
	}
	vi, ok1 := isInt(vt.Elem)
	wi, ok2 := isInt(w.Elem)
	if ok1 && ok2 && (vi.Mode != types.IntWrap || wi.Mode == types.IntWrap) && wi.Contains(vi) {
		return c.record(false)
	}
	return c.mismatch()
}

// fits gives the range an integer expression is typed with: r, what the
// ranges of its operands allow, when that fits 64 bits. When it does not,
// what is known here may still bound the value (a test before it, a
// requires): if smt, the expression for the solver, is proven inside I64 or
// U64, the range is r cut to that type. Otherwise it is an error.
func (fc *fnCtx) fits(r *types.Int, smt string, sp ast.Span, what string) (*types.Int, bool) {
	if r.Fits64() {
		return r, true
	}
	if fc.wide > 0 && r.Lo.Cmp(i127Min) >= 0 && r.Hi.Cmp(i127Max) <= 0 {
		return r, true // exact, and checked by the narrow around it
	}
	if smt != "" {
		bounds := [][2]*big.Int{{types.I64Min, types.I64Max}, {big.NewInt(0), types.U64Max}}
		if r.Lo.Sign() >= 0 {
			bounds = bounds[1:]
		}
		for _, b := range bounds {
			if r.Lo.Cmp(b[1]) > 0 || r.Hi.Cmp(b[0]) < 0 {
				// Disjoint: only a contradiction could prove it, and the cut
				// would be an empty range. Declared, an empty range makes
				// every fact of the function false, so every later proof holds.
				continue
			}
			// A question and not an obligation, so a trial run asks it too.
			yes, answered := fc.answer(fc.facts, fmt.Sprintf("(and (<= %s %s) (<= %s %s))", smtInt(b[0]), smt, smt, smtInt(b[1])))
			if !answered {
				return nil, false // which of the two it is, nobody said
			}
			if yes {
				return types.RangeOf(maxOf([]*big.Int{r.Lo, b[0]}), minOf([]*big.Int{r.Hi, b[1]})), true
			}
		}
	}
	fc.errorf(diag.CheckRange, sp, "%s has range %s..=%s, which does not fit I64 or U64, and nothing known here bounds it", what, r.Lo, r.Hi).Expected = "a test that bounds it before this line, narrow(...) else ..., or a Wrap type"
	return nil, false
}

// needsContext reports whether an expression takes its type from the other
// operand of a comparison.
func needsContext(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.NoneLit, *ast.ArrayLit, *ast.IntLit, *ast.FloatLit:
		return true
	case *ast.Paren:
		return needsContext(x.X)
	case *ast.Name:
		return len(x.Name) > 0 && x.Name[0] >= 'A' && x.Name[0] <= 'Z' && strings.ToUpper(x.Name) != x.Name
	case *ast.Call:
		if n, ok := x.Fn.(*ast.Name); ok {
			return len(n.Name) > 0 && n.Name[0] >= 'A' && n.Name[0] <= 'Z'
		}
	}
	return false
}

// contextFor is the expected type an operand gives the other side of a
// comparison.
func contextFor(t types.Type) types.Type {
	switch t.(type) {
	case *types.Int:
		return nil
	case *types.Text:
		return nil
	}
	if types.Lent(t) {
		return t // the other side is read as a view too: a list, a literal, a text
	}
	if t == invalid || types.Growable(t) {
		return nil // a growable list is compared with a bounded one as it is
	}
	return t
}

var (
	i127Max = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1))
	i127Min = new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 127))
)
