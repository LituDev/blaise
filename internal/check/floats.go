// The functions of floats (spec 17).

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

func anyFloatLit(args []ast.Expr) bool {
	for _, a := range args {
		if isFloatLit(a) {
			return true
		}
	}
	return false
}

func anyFloat(vs ...val) bool {
	for _, v := range vs {
		if isFloat(v.t) {
			return true
		}
	}
	return false
}

// floatCall checks a function of floats: floor, abs, min, max and
// pow, and min, max, abs and clamp when an argument is a float. Every
// argument has the one float type, which is the result's; a literal takes
// the type of the other arguments, or the one the context expects. Like the
// operators, these never fail: a result that does not exist is a NaN.
// pre holds the arguments when the caller has evaluated them already.
func (fc *fnCtx) floatCall(name string, args []ast.Expr, want types.Type, info *CallInfo, pre []val) val {
	vals := pre
	var t types.Type
	if vals == nil {
		vals = make([]val, len(args))
		for i, a := range args {
			if isLit(a) {
				continue
			}
			vals[i] = fc.value(a, nil)
			if t == nil && isFloat(vals[i].t) {
				t = vals[i].t
			}
		}
		if t == nil {
			t = floatWant(want)
		}
		if t == nil {
			t = types.F64
		}
		for i, a := range args {
			if isLit(a) {
				vals[i] = fc.value(a, t)
			}
		}
	}
	for _, v := range vals {
		if v.t == invalid {
			return bad()
		}
		if t == nil && isFloat(v.t) {
			t = v.t
		}
	}
	for i, a := range args {
		// A literal the caller read as an integer is a float here.
		if vals[i].t != t && isLit(a) {
			vals[i] = fc.value(a, t)
		}
	}
	for i, v := range vals {
		if v.t != t {
			fc.errorf(diag.CheckType, args[i].ExprSpan(), "%s here takes %s like its other arguments, found %s", name, t, v.t).Expected = "to_f32(...) or to_f64(...) around it, or a literal with a point"
			return bad()
		}
	}
	info.T = t
	return fc.floatVal(t, fpCall(name, vals))
}

// isLit reports whether e is a number literal, possibly negated or in
// parentheses.
func isLit(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.FloatLit, *ast.IntLit:
		return true
	case *ast.Paren:
		return isLit(x.X)
	case *ast.Unary:
		return x.Op.String() == "-" && isLit(x.X)
	}
	return false
}
