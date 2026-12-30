// Unary and binary operators, comparison and equality.

package check

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// floatWant passes an expected float type down to a literal operand, so
// -2.5 and 1.5 * x take the F32 the context asks for. Integer contexts get
// nil: integer literals carry their own range.
func floatWant(want types.Type) types.Type {
	if isFloat(want) {
		return want
	}
	return nil
}

// isFloatConst reports whether e is made of float literals alone, with
// parentheses, negation and + - * /: its float type comes from its context.
func isFloatConst(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Binary:
		switch x.Op.String() {
		case "+", "-", "*", "/":
			return isFloatConst(x.X) && isFloatConst(x.Y)
		}
		return false
	case *ast.Paren:
		return isFloatConst(x.X)
	case *ast.Unary:
		return x.Op.String() == "-" && isFloatConst(x.X)
	}
	return isFloatLit(e)
}

// isFloatLit reports whether e is a float literal, possibly negated or in
// parentheses: an operand whose float type comes from the other side.
func isFloatLit(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.FloatLit:
		return true
	case *ast.Paren:
		return isFloatLit(x.X)
	case *ast.Unary:
		return x.Op.String() == "-" && isFloatLit(x.X)
	}
	return false
}

// fitsF32Lit reports whether e is a float literal no larger in magnitude
// than the largest F32.
func fitsF32Lit(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.FloatLit:
		v, err := strconv.ParseFloat(strings.ReplaceAll(x.Text, "_", ""), 64)
		return err == nil && v <= math.MaxFloat32
	case *ast.Paren:
		return fitsF32Lit(x.X)
	case *ast.Unary:
		return x.Op.String() == "-" && fitsF32Lit(x.X)
	}
	return false
}

func (fc *fnCtx) unary(x *ast.Unary, want types.Type) val {
	switch x.Op.String() {
	case "!":
		v := fc.value(x.X, types.Bool)
		if v.t == invalid {
			return v
		}
		return val{t: types.Bool, smt: "(not " + v.smt + ")"}
	case "-":
		v := fc.value(x.X, floatWant(want))
		if isFloat(v.t) {
			if v.smt == "" {
				return fc.freshVal(v.t)
			}
			return val{t: v.t, smt: "(fp.neg " + v.smt + ")"}
		}
		if types.ParamHas(v.t, types.Number) {
			return val{t: v.t}
		}
		it, ok := isInt(v.t)
		if !ok {
			if v.t != invalid {
				fc.errorf(diag.CheckOperator, x.Span, "- is not defined for %s", v.t)
			}
			return bad()
		}
		if fc.mayWrap(x.X.ExprSpan(), it) {
			return bad()
		}
		r := types.RangeOf(new(big.Int).Neg(it.Hi), new(big.Int).Neg(it.Lo))
		smt := "(- " + v.smt + ")"
		r, ok = fc.fits(r, smt, x.Span, "-"+exprString(x.X))
		if !ok {
			return bad()
		}
		return val{t: r, smt: smt, untyped: v.untyped}
	}
	fc.errorf(diag.CheckOperator, x.Span, "unknown operator %s", x.Op)
	return bad()
}

// binary checks a binary operator. want is the type the context expects,
// which an operation on float literals alone takes: 8.0 + 64.0 is an F32
// where an F32 is expected.
func (fc *fnCtx) binary(x *ast.Binary, want types.Type) val {
	op := x.Op.String()
	switch op {
	case "&&", "||":
		return fc.logical(x, op)
	case "==", "!=", "<", "<=", ">", ">=":
		return fc.compare(x, op)
	}
	var a, b val
	switch {
	case isFloatConst(x.X) && isFloatConst(x.Y):
		a = fc.value(x.X, floatWant(want))
		b = fc.value(x.Y, floatWant(a.t))
	case isFloatConst(x.X):
		// 1.5 * x: the literal takes the type of x.
		b = fc.value(x.Y, nil)
		a = fc.value(x.X, floatWant(b.t))
	default:
		a = fc.value(x.X, nil)
		b = fc.value(x.Y, floatWant(a.t))
	}
	if a.t == invalid || b.t == invalid {
		return bad()
	}
	if p := numberParam(a, b); p != nil && !bitOps[op] {
		return val{t: p} // each type it is called with is proven apart
	}
	if isFloat(a.t) || isFloat(b.t) {
		if a.t != b.t || bitOps[op] {
			fc.errorf(diag.CheckOperator, x.Span, "%s is not defined for %s and %s", op, a.t, b.t)
			return bad()
		}
		return fc.freshVal(a.t) // arithmetic on floats is not encoded (floatsmt.go)
	}
	ai, ok1 := isInt(a.t)
	bi, ok2 := isInt(b.t)
	if !ok1 || !ok2 {
		fc.errorf(diag.CheckOperator, x.Span, "%s is not defined for %s and %s", op, a.t, b.t)
		return bad()
	}
	if op == "+" && (ai.Mode == types.IntCount || bi.Mode == types.IntCount) {
		if v, done := fc.countAdd(x, a, b, ai, bi); done {
			return v
		}
	}
	if ai.Mode == types.IntWrap || bi.Mode == types.IntWrap {
		if v, done := fc.wrapOp(x, op, a, b, ai, bi); done {
			return v
		}
	}
	untyped := a.untyped && b.untyped
	what := exprString(x)
	switch op {
	case "+", "-":
		var r *types.Int
		if op == "+" {
			r = types.RangeOf(new(big.Int).Add(ai.Lo, bi.Lo), new(big.Int).Add(ai.Hi, bi.Hi))
		} else {
			r = types.RangeOf(new(big.Int).Sub(ai.Lo, bi.Hi), new(big.Int).Sub(ai.Hi, bi.Lo))
		}
		smt := opTerm(op, a.smt, b.smt)
		r, ok := fc.fits(r, smt, x.Span, what)
		if !ok {
			return bad()
		}
		return val{t: r, smt: smt, untyped: untyped}
	case "*":
		if !single(ai) && !single(bi) {
			fc.nonlinear = true
		}
		smt := fmt.Sprintf("(* %s %s)", a.smt, b.smt)
		r, ok := fc.fits(corners((*big.Int).Mul, ai, bi), smt, x.Span, what)
		if !ok {
			return bad()
		}
		return val{t: r, smt: smt, untyped: untyped}
	case "/", "%":
		if bi.Lo.Sign() <= 0 && bi.Hi.Sign() >= 0 {
			if !fc.owe(diag.ProveDivisor, x.Y.ExprSpan(),
				fmt.Sprintf("divisor %s is not proven nonzero", exprString(x.Y)), exprString(x.Y)+" != 0",
				"(not (= %[1]s 0))", b) {
				return bad()
			}
		}
		return fc.divide(op, a, b, ai, bi, untyped)
	case "&", "|", "^", "<<", ">>":
		return fc.bitwise(x, op, a, b, ai, bi)
	}
	fc.errorf(diag.CheckOperator, x.Span, "unknown operator %s", op)
	return bad()
}

// logical checks a && b and a || b: b only runs when a holds (for &&) or does
// not (for ||), so it is a branch of its own, joined with the one where nothing
// ran.
func (fc *fnCtx) logical(x *ast.Binary, op string) val {
	a := fc.value(x.X, types.Bool)
	reached := a.smt // when b is evaluated
	if reached == "" {
		reached = fc.freshBool()
	}
	skipped := "(not " + reached + ")"
	if op == "||" {
		reached, skipped = skipped, reached
	}
	base, mark := fc.st.clone(), len(fc.facts)
	fc.assume(reached)
	first := len(fc.facts)
	b := fc.value(x.Y, types.Bool)
	if len(fc.facts) == first && sameState(fc.st, base) {
		fc.facts = fc.facts[:mark] // b changed nothing and taught nothing
	} else {
		ran := fc.endBranch(mark, base, reached, false)
		fc.join([]branch{ran, {guard: skipped, st: base}})
	}
	if a.t == invalid || b.t == invalid {
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	return val{t: types.Bool, smt: opTerm(op, a.smt, b.smt)}
}

// sameState reports whether nothing changed between a and b.
func sameState(a, b state) bool {
	return maps.Equal(a.ver, b.ver) && maps.Equal(a.uninit, b.uninit) && maps.Equal(a.moved, b.moved) &&
		maps.Equal(a.pending, b.pending)
}

func single(t *types.Int) bool { return t.Lo.Cmp(t.Hi) == 0 }

func minOf(xs []*big.Int) *big.Int {
	m := xs[0]
	for _, x := range xs[1:] {
		if x.Cmp(m) < 0 {
			m = x
		}
	}
	return new(big.Int).Set(m)
}

func maxOf(xs []*big.Int) *big.Int {
	m := xs[0]
	for _, x := range xs[1:] {
		if x.Cmp(m) > 0 {
			m = x
		}
	}
	return new(big.Int).Set(m)
}

func absBig(x *big.Int) *big.Int { return new(big.Int).Abs(x) }

// corners is the range of op over a and b, when it is at its least and its most at
// their bounds.
func corners(op func(z, x, y *big.Int) *big.Int, a, b *types.Int) *types.Int {
	var ps []*big.Int
	for _, x := range []*big.Int{a.Lo, a.Hi} {
		for _, y := range []*big.Int{b.Lo, b.Hi} {
			ps = append(ps, op(new(big.Int), x, y))
		}
	}
	return types.RangeOf(minOf(ps), maxOf(ps))
}

// floored are the solver's quotient and remainder, which round down.
var floored = map[string]string{"/": "div", "%": "mod"}

// opTerm is the solver's term of a op b, of two integers or two Bools, or "" for an
// operator that has none. A quotient cuts towards zero, and the divisor is above 0.
func opTerm(op, a, b string) string {
	switch op {
	case "+", "-", "*", "<", "<=", ">", ">=":
		return fmt.Sprintf("(%s %s %s)", op, a, b)
	case "==":
		return fmt.Sprintf("(= %s %s)", a, b)
	case "!=":
		return fmt.Sprintf("(not (= %s %s))", a, b)
	case "&&":
		return fmt.Sprintf("(and %s %s)", a, b)
	case "||":
		return fmt.Sprintf("(or %s %s)", a, b)
	case "/", "%":
		return fmt.Sprintf("(ite (>= %[1]s 0) (%[3]s %[1]s %[2]s) (- (%[3]s (- %[1]s) %[2]s)))", a, b, floored[op])
	}
	return ""
}

// divide gives the range of a truncating division or remainder.
func (fc *fnCtx) divide(op string, a, b val, ai, bi *types.Int, untyped bool) val {
	var r *types.Int
	// The divisor is proven nonzero before divide is called, so a divisor
	// whose range starts at 0 is positive here: a % xs.len stays tied to
	// xs.len.
	nonneg := ai.Lo.Sign() >= 0 && bi.Lo.Sign() >= 0
	if op == "/" {
		// Both bounds on one side of zero: the quotient is monotone in the
		// divisor. An empty range (lo > hi) never reaches here, but the
		// test is on both bounds so that a bound of 0 is never divided by.
		if bi.Lo.Sign()*bi.Hi.Sign() > 0 {
			r = corners((*big.Int).Quo, ai, bi)
		} else {
			m := maxOf([]*big.Int{absBig(ai.Lo), absBig(ai.Hi)})
			r = types.RangeOf(new(big.Int).Neg(m), m)
		}
	} else {
		m := new(big.Int).Sub(maxOf([]*big.Int{absBig(bi.Lo), absBig(bi.Hi)}), big.NewInt(1))
		switch {
		case ai.Lo.Sign() >= 0:
			r = types.RangeOf(big.NewInt(0), minOf([]*big.Int{ai.Hi, m}))
		case ai.Hi.Sign() <= 0:
			r = types.RangeOf(maxOf([]*big.Int{ai.Lo, new(big.Int).Neg(m)}), big.NewInt(0))
		default:
			r = types.RangeOf(maxOf([]*big.Int{ai.Lo, new(big.Int).Neg(m)}), minOf([]*big.Int{ai.Hi, m}))
		}
	}
	if nonneg {
		if !single(bi) {
			fc.nonlinear = true
		}
		smt := fmt.Sprintf("(%s %s %s)", floored[op], a.smt, b.smt)
		if op == "%" && !single(bi) {
			// The solver's nonlinear arithmetic does not always find these
			// on its own; they are what a remainder is.
			fc.assume(fmt.Sprintf("(and (<= 0 %s) (< %s %s) (<= %s %s))", smt, smt, b.smt, smt, a.smt))
		}
		return val{t: r, smt: smt, untyped: untyped}
	}
	v := fc.freshVal(r)
	v.untyped = untyped
	if single(bi) && bi.Lo.Sign() > 0 {
		// Truncation, said exactly: by a constant it is linear, and a
		// dividend such as high - low, whose type alone allows a negative,
		// is halved with nothing lost.
		fc.assume(fmt.Sprintf("(= %s %s)", v.smt, opTerm(op, a.smt, b.smt)))
	}
	if op == "%" {
		// What a truncating remainder is: nearer to 0 than the divisor, and
		// on the dividend's side of it.
		fc.assume(fmt.Sprintf("(and (< (abs %s) (abs %s)) (=> (>= %s 0) (>= %s 0)) (=> (<= %s 0) (<= %s 0)))",
			v.smt, b.smt, a.smt, v.smt, a.smt, v.smt))
	}
	return v
}

// bitOps are the operators defined on integers only.
var bitOps = map[string]bool{"&": true, "|": true, "^": true, "<<": true, ">>": true, "%": true}

func (fc *fnCtx) bitwise(x *ast.Binary, op string, a, b val, ai, bi *types.Int) val {
	if ai.Lo.Sign() < 0 || bi.Lo.Sign() < 0 {
		fc.errorf(diag.CheckOperator, x.Span, "%s is defined on unsigned values only; found %s and %s", op, ai, bi)
		return bad()
	}
	w := ai.Width()
	switch op {
	case "&", "|", "^":
		if bw := bi.Width(); bw > w {
			w = bw
		}
	case "<<", ">>":
		// An exact << is bounded by what its result can hold, not by the
		// width of its operand: 255 << 16 is 16711680.
		lim := w
		if op == "<<" {
			lim = 64
		}
		if bi.Hi.Cmp(big.NewInt(int64(lim))) >= 0 {
			if !fc.owe(diag.ProveShift, x.Y.ExprSpan(),
				fmt.Sprintf("shift amount %s is not proven below the width %d", exprString(x.Y), lim),
				fmt.Sprintf("%s < %d", exprString(x.Y), lim), "(< %[1]s %[2]s)", b, number(int64(lim))) {
				return bad()
			}
		}
	}
	full := types.NamedFor(w, false)
	// Past this point a shift amount is below the width, or the facts here
	// contradict each other (code that cannot run) and proved it so. In
	// that case the amount may be any constant: computing 1 << it would
	// take all the memory there is, so the result is left unknown.
	if (op == "<<" || op == ">>") && bi.Lo.Cmp(big.NewInt(64)) >= 0 {
		return fc.freshVal(full)
	}
	if op == "<<" {
		// Exact, as * is: a bit shifted out of an ordinary integer is an
		// overflow. Only a Wrap drops bits (wrapOp).
		hi := new(big.Int).Lsh(ai.Hi, uint(minOf([]*big.Int{bi.Hi, big.NewInt(63)}).Int64()))
		r := types.RangeOf(new(big.Int).Lsh(ai.Lo, uint(bi.Lo.Int64())), hi)
		smt := ""
		if single(bi) {
			smt = fmt.Sprintf("(* %s %s)", a.smt, new(big.Int).Lsh(big.NewInt(1), uint(bi.Lo.Int64())))
		}
		if smt == "" {
			v := fc.freshVal(r)
			smt = v.smt
		}
		r, ok := fc.fits(r, smt, x.Span, exprString(x))
		if !ok {
			return bad()
		}
		return val{t: r, smt: smt}
	}
	switch op {
	case "&":
		r := types.RangeOf(big.NewInt(0), minOf([]*big.Int{ai.Hi, bi.Hi}))
		if single(bi) && isMask(bi.Lo) {
			return val{t: r, smt: fmt.Sprintf("(mod %s %s)", a.smt, new(big.Int).Add(bi.Lo, big.NewInt(1)))}
		}
		if single(ai) && isMask(ai.Lo) {
			return val{t: r, smt: fmt.Sprintf("(mod %s %s)", b.smt, new(big.Int).Add(ai.Lo, big.NewInt(1)))}
		}
		v := fc.freshVal(r)
		fc.assume(fmt.Sprintf("(and (<= %s %s) (<= %s %s))", v.smt, a.smt, v.smt, b.smt))
		return v
	case ">>":
		if single(bi) {
			k := uint(bi.Lo.Int64())
			r := types.RangeOf(new(big.Int).Rsh(ai.Lo, k), new(big.Int).Rsh(ai.Hi, k))
			return val{t: r, smt: fmt.Sprintf("(div %s %s)", a.smt, new(big.Int).Lsh(big.NewInt(1), k))}
		}
		return fc.freshVal(types.RangeOf(big.NewInt(0), ai.Hi))
	case "|", "^":
		// No bit above the highest bit of either operand is set.
		n := maxOf([]*big.Int{ai.Hi, bi.Hi}).BitLen()
		hi := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(n)), big.NewInt(1))
		r := full // keeps the name: trailing_zeros wants U32 or U64
		if hi.Cmp(full.Hi) < 0 {
			r = types.RangeOf(big.NewInt(0), hi)
		}
		v := fc.freshVal(r)
		// Putting bits together carries nothing, so it is at most the sum;
		// setting bits takes none away.
		fc.assume(fmt.Sprintf("(<= %s (+ %s %s))", v.smt, a.smt, b.smt))
		if op == "|" {
			fc.assume(fmt.Sprintf("(and (>= %s %s) (>= %s %s))", v.smt, a.smt, v.smt, b.smt))
		}
		return v
	}
	return fc.freshVal(full)
}

func isMask(v *big.Int) bool {
	p := new(big.Int).Add(v, big.NewInt(1))
	return v.Sign() > 0 && new(big.Int).And(p, v).Sign() == 0
}

func (fc *fnCtx) compare(x *ast.Binary, op string) val {
	var a, b val
	if needsContext(x.X) && !needsContext(x.Y) {
		b = fc.inPlace(x.Y, nil)
		a = fc.inPlace(x.X, contextFor(b.t))
	} else {
		a = fc.inPlace(x.X, nil)
		want := contextFor(a.t)
		if byteView(a.t) != nil && !types.Lent(a.t) && !needsContext(x.Y) {
			want = nil // a text, or bytes that are stored otherwise, as they are
		}
		b = fc.inPlace(x.Y, want)
	}
	if a.t == invalid || b.t == invalid {
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	if op == "==" || op == "!=" {
		// A text beside bytes is read as its bytes, as a View[U8] takes it.
		if view := byteView(a.t); view != nil && isText(b.t) {
			b = fc.convert(x.Y, b, view)
		} else if view := byteView(b.t); view != nil && isText(a.t) {
			a = fc.convert(x.X, a, view)
		}
	}
	ai, ok1 := isInt(a.t)
	bi, ok2 := isInt(b.t)
	if ok1 && ok2 {
		if (ai.Mode == types.IntWrap || bi.Mode == types.IntWrap) && op != "==" && op != "!=" {
			// Modulo 2^n, 1 comes after the largest value: an order says
			// nothing. A distance does: (a - b) & 0x8000 == 0.
			fc.errorf(diag.CheckOperator, x.Span, "%s is not defined for %s: wrapping values have no order; compare a distance, as in (a - b) < 32768", op, a.t).Expected = "(" + exprString(x.X) + " - " + exprString(x.Y) + ") ..."
			return val{t: types.Bool, smt: fc.freshBool()}
		}
		return val{t: types.Bool, smt: opTerm(op, a.smt, b.smt)}
	}
	if isFloat(a.t) && a.t == b.t {
		if s := fpCompare(op, a.smt, b.smt); s != "" {
			return val{t: types.Bool, smt: s}
		}
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	if op != "==" && op != "!=" && ordered(a, b) {
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	if op != "==" && op != "!=" {
		fc.errorf(diag.CheckOperator, x.Span, "%s is not defined for %s and %s", op, a.t, b.t)
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	if !equatable(a.t, b.t) && numberParam(a, b) == nil {
		fc.errorf(diag.CheckOperator, x.Span, "== is not defined between %s and %s", a.t, b.t)
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	s := noneTest(a, b)
	if _, isId := a.t.(*types.RowId); s == "" && (isId && a.smt != "" && b.smt != "" || a.t == types.Type(types.Bool)) {
		s = fmt.Sprintf("(= %s %s)", a.smt, b.smt)
	}
	if s != "" {
		if op == "!=" {
			s = "(not " + s + ")"
		}
		return val{t: types.Bool, smt: s}
	}
	return val{t: types.Bool, smt: fc.freshBool()}
}

func isText(t types.Type) bool {
	_, ok := t.(*types.Text)
	return ok
}

// byteView is View[U8] when t is a list or an array of bytes, or a view of
// one, and nil when it is something else.
func byteView(t types.Type) types.Type {
	c, ok := t.(*types.Coll)
	if !ok || c.Kind == types.KindQueue || !types.Identical(c.Elem, types.Named("U8")) {
		return nil
	}
	return types.ViewOf(c.Elem)
}

// numberParam is the type parameter that is a Number which a and b are of, or
// one of them with an integer literal, or nil.
func numberParam(a, b val) types.Type {
	if !types.ParamHas(a.t, types.Number) {
		a, b = b, a
	}
	if _, isInt := b.t.(*types.Int); types.ParamHas(a.t, types.Number) && (a.t == b.t || isInt && b.untyped) {
		return a.t
	}
	return nil
}

// ordered reports whether a < b is defined, for what is not a number: texts,
// by their bytes, and a type parameter that is Ordered.
func ordered(a, b val) bool {
	_, ta := a.t.(*types.Text)
	_, tb := b.t.(*types.Text)
	return ta && tb || a.t == b.t && types.ParamHas(a.t, types.Ordered) || numberParam(a, b) != nil
}

// noneTest is the SMT test "a == b" when one side is none and the other's
// presence is tracked, or "".
func noneTest(a, b val) string {
	if b.some == "false" && a.some != "" {
		return "(not " + a.some + ")"
	}
	if a.some == "false" && b.some != "" {
		return "(not " + b.some + ")"
	}
	return ""
}

func equatable(a, b types.Type) bool {
	if _, ok := a.(*types.Text); ok {
		_, ok := b.(*types.Text)
		return ok
	}
	if b == types.Type(types.None) {
		_, ok := a.(*types.Optional)
		return ok
	}
	if ac, ok := a.(*types.Coll); ok && types.Comparable(a) {
		// A growable list and a bounded one of the same elements: the
		// elements are compared where they are.
		if bc, ok := b.(*types.Coll); ok && types.Identical(ac.Elem, bc.Elem) {
			if ac.Kind == bc.Kind && ac.Grow != bc.Grow || ac.Lent && bc.Kind != types.KindQueue || bc.Lent && ac.Kind != types.KindQueue {
				return true
			}
		}
	}
	return types.Identical(a, b) && types.Comparable(a)
}

// wrapOp checks an operation with a Wrap operand (spec 5): + - * | ^ << are
// modulo 2^n and give the Wrap type; & >> / % give an ordinary range, which
// is how a hash becomes an index. The other operand is a Wrap of the same
// type or an integer proven to fit its width: nothing is reduced on the
// way in.
func (fc *fnCtx) wrapOp(x *ast.Binary, op string, a, b val, ai, bi *types.Int) (val, bool) {
	switch op {
	case "+", "-", "*", "|", "^", "<<":
	default:
		return val{}, false
	}
	t := ai
	if t.Mode != types.IntWrap {
		t = bi
	}
	if ai.Mode == types.IntWrap && bi.Mode == types.IntWrap && ai.Name != bi.Name {
		fc.errorf(diag.CheckOperator, x.Span, "%s mixes %s and %s", op, ai, bi)
		return bad(), true
	}
	plain := types.Named(t.Name)
	if op == "<<" {
		if bi.Mode == types.IntWrap {
			fc.errorf(diag.CheckOperator, x.Y.ExprSpan(), "a shift amount is an ordinary integer, not %s", bi)
			return bad(), true
		}
		w := ai.Width()
		if bi.Lo.Sign() < 0 || bi.Hi.Cmp(big.NewInt(int64(w))) >= 0 {
			if !fc.owe(diag.ProveShift, x.Y.ExprSpan(),
				fmt.Sprintf("shift amount %s is not proven below the width %d", exprString(x.Y), w),
				fmt.Sprintf("%s < %d", exprString(x.Y), w),
				"(and (>= %[1]s 0) (< %[1]s %[2]s))", b, number(int64(w))) {
				return bad(), true
			}
		}
		fc.site(SiteModular, x.Span, exprString(x), func() bool {
			if !single(bi) || bi.Lo.Cmp(big.NewInt(64)) >= 0 {
				return false // a variable shift: assume it can wrap
			}
			limit := new(big.Int).Rsh(t.Hi, uint(bi.Lo.Int64()))
			return fc.holds(fc.facts, fmt.Sprintf("(<= %s %s)", a.smt, smtInt(limit)))
		}, nil)
		return fc.freshVal(t), true
	}
	if ai.Mode != types.IntWrap {
		a = fc.convert(x.X, a, plain)
	}
	if bi.Mode != types.IntWrap {
		b = fc.convert(x.Y, b, plain)
	}
	if a.t == invalid || b.t == invalid {
		return bad(), true
	}
	r := fc.freshVal(t)
	switch op {
	case "+", "-", "*":
		fc.c.info.WrapOps[x] = t
		exact := fmt.Sprintf("(%s %s %s)", op, a.smt, b.smt)
		fc.site(SiteModular, x.Span, exprString(x), func() bool {
			return fc.holds(fc.facts, fmt.Sprintf("(and (>= %s %s) (<= %s %s))", exact, smtInt(t.Lo), exact, smtInt(t.Hi)))
		}, nil)
		if op != "*" || single(ai) || single(bi) {
			// Exact where it fits, which is what a proof needs most often.
			exact := fmt.Sprintf("(%s %s %s)", op, a.smt, b.smt)
			fc.assume(fmt.Sprintf("(=> (and (>= %s %s) (<= %s %s)) (= %s %s))", exact, smtInt(t.Lo), exact, smtInt(t.Hi), r.smt, exact))
		}
	}
	return r, true
}

// countAdd checks c + n with c a Count and n an integer up to a U32 (spec
// 4.1): a U64 that 2^32 additions of the largest amount do not fill, so the
// sum needs no proof. Past 2^64 the program stops, as on a hardware fault.
func (fc *fnCtx) countAdd(x *ast.Binary, a, b val, ai, bi *types.Int) (val, bool) {
	other := bi
	if ai.Mode != types.IntCount {
		other = ai
	}
	if other.Mode == types.IntWrap {
		fc.errorf(diag.CheckType, x.Span, "%s may have wrapped; bits(x) takes its bit pattern as %s before it is counted", other, types.Named(other.Name)).Expected = "c + bits(x)"
		return bad(), true
	}
	if (other.Mode != types.IntCount && other.Hi.Cmp(types.Named("U32").Hi) > 0) || other.Lo.Sign() < 0 {
		return val{}, false // ordinary U64 arithmetic, to be proven
	}
	fc.c.info.CountAdds[x] = true
	r := fc.freshVal(types.CountType())
	fc.assume(fmt.Sprintf("(= %s (+ %s %s))", r.smt, a.smt, b.smt))
	return r, true
}
