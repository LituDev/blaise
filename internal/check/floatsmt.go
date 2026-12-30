// What the solver knows of floats: IEEE 754 values in the theory of
// floating point, so a comparison or a NaN test is a fact like any other.

package check

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// The solver is told what comparisons, literals and float constants,
// negation, abs, floor, min, max and clamp give, the range of an integer
// converted to a float, and the exact float of a constant integer. The
// results of + - * / and of sqrt, sin, cos, exp, atan2 and pow are unknown floats:
// encoding them would make every query in a function of floats slow. So a
// program proves a conversion by comparing the value it converts, as in
// `if f >= 0.0 && f <= 55.0 { let i: Int in 0..=55 = to_int(f) else fail }`.

// fpSort is the SMT sort of a float type, or "".
func fpSort(t types.Type) string {
	switch t {
	case types.Type(types.F64):
		return "(_ FloatingPoint 11 53)"
	case types.Type(types.F32):
		return "(_ FloatingPoint 8 24)"
	}
	return ""
}

// fpWidths are the exponent and significand widths of a float type.
func fpWidths(t types.Type) (int, int) {
	if t == types.Type(types.F32) {
		return 8, 24
	}
	return 11, 53
}

// fpBits is the exact SMT literal of a float of type t.
func fpBits(f float64, t types.Type) string {
	eb, sb := fpWidths(t)
	var bits uint64
	if eb == 8 {
		bits = uint64(math.Float32bits(float32(f)))
	} else {
		bits = math.Float64bits(f)
	}
	mant := sb - 1
	sign := bits >> uint(eb+mant)
	exp := (bits >> uint(mant)) & (1<<uint(eb) - 1)
	frac := bits & (1<<uint(mant) - 1)
	return fmt.Sprintf("(fp #b%d #b%0*b #b%0*b)", sign, eb, exp, mant, frac)
}

// fpLit is the SMT literal of a number literal read as type t, or "".
func fpLit(e ast.Expr, t types.Type) string {
	text, neg := "", false
	for e != nil && text == "" {
		switch x := e.(type) {
		case *ast.FloatLit:
			text = x.Text
		case *ast.IntLit:
			text = x.Text
		case *ast.Paren:
			e = x.X
			continue
		case *ast.Unary:
			if x.Op.String() != "-" {
				return ""
			}
			neg = !neg
			e = x.X
			continue
		default:
			return ""
		}
	}
	text = strings.ReplaceAll(text, "_", "")
	size := 64
	if eb, _ := fpWidths(t); eb == 8 {
		size = 32
	}
	var f float64
	if n, ok := ParseInt(text); ok {
		f, _ = new(big.Float).SetInt(n).Float64()
		if size == 32 {
			f = float64(float32(f))
		}
	} else {
		v, err := strconv.ParseFloat(text, size)
		if err != nil {
			return ""
		}
		f = v
	}
	if neg {
		f = -f
	}
	return fpBits(f, t)
}

// fpBound is the float of type t nearest the integer n, rounded with mode
// (RTN down, RTP up).
func fpBound(n *big.Int, t types.Type, mode string) string {
	eb, sb := fpWidths(t)
	r := new(big.Int).Abs(n).String() + ".0"
	if n.Sign() < 0 {
		r = "(- " + r + ")"
	}
	return fmt.Sprintf("((_ to_fp %d %d) %s %s)", eb, sb, mode, r)
}

// floatVal is a float with the given SMT term, or an unknown float when the
// term is "".
func (fc *fnCtx) floatVal(t types.Type, smt string) val {
	if smt == "" {
		return fc.freshVal(t)
	}
	return val{t: t, smt: smt}
}

// fpCompare is the SMT term of a comparison of two floats, or "".
func fpCompare(op, a, b string) string {
	if a == "" || b == "" {
		return ""
	}
	switch op {
	case "==":
		return fmt.Sprintf("(fp.eq %s %s)", a, b)
	case "!=":
		return fmt.Sprintf("(not (fp.eq %s %s))", a, b)
	case "<":
		return fmt.Sprintf("(fp.lt %s %s)", a, b)
	case "<=":
		return fmt.Sprintf("(fp.leq %s %s)", a, b)
	case ">":
		return fmt.Sprintf("(fp.gt %s %s)", a, b)
	case ">=":
		return fmt.Sprintf("(fp.geq %s %s)", a, b)
	}
	return ""
}

// fpCall is the SMT term of a function of floats on known arguments, or ""
// when the solver is not told what it gives.
func fpCall(name string, vs []val) string {
	for _, v := range vs {
		if v.smt == "" {
			return ""
		}
	}
	// min(a, b) is a when a < b and b otherwise; max the same with >.
	minOf := func(a, b string) string { return fmt.Sprintf("(ite (fp.lt %s %s) %s %s)", a, b, a, b) }
	maxOf := func(a, b string) string { return fmt.Sprintf("(ite (fp.gt %s %s) %s %s)", a, b, a, b) }
	switch {
	case name == "floor" && len(vs) == 1:
		return fmt.Sprintf("(fp.roundToIntegral RTN %s)", vs[0].smt)
	case name == "abs" && len(vs) == 1:
		return fmt.Sprintf("(fp.abs %s)", vs[0].smt)
	case name == "min" && len(vs) == 2:
		return minOf(vs[0].smt, vs[1].smt)
	case name == "max" && len(vs) == 2:
		return maxOf(vs[0].smt, vs[1].smt)
	case name == "clamp" && len(vs) == 3:
		return maxOf(vs[1].smt, minOf(vs[0].smt, vs[2].smt))
	}
	return ""
}

// toIntFacts are the facts of to_int(x) as type t succeeding and failing:
// it succeeds when x is a number whose part towards zero is inside t.
func toIntFacts(x val, t *types.Int) (ok, fail []string) {
	if x.smt == "" {
		return nil, nil
	}
	cut := fmt.Sprintf("(fp.roundToIntegral RTZ %s)", x.smt)
	// cut is a whole float, so cut <= hi exactly when cut <= the largest
	// float not above hi, and the same below.
	inside := fmt.Sprintf("(and (not (fp.isNaN %s)) (fp.leq %s %s) (fp.leq %s %s))",
		x.smt, fpBound(t.Lo, x.t, "RTP"), cut, cut, fpBound(t.Hi, x.t, "RTN"))
	return []string{inside}, []string{"(not " + inside + ")"}
}

// intToFloatFacts are the facts of an integer of type it converted to a
// float r: a number inside the type's range, rounded outwards.
func intToFloatFacts(r string, it *types.Int, t types.Type) []string {
	return []string{fmt.Sprintf("(and (not (fp.isNaN %s)) (fp.leq %s %s) (fp.leq %s %s))",
		r, fpBound(it.Lo, t, "RTN"), r, r, fpBound(it.Hi, t, "RTP"))}
}
