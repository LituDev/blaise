// What a program has to keep to: an index inside its list, a value inside its
// type, a divisor that is not 0. Each is an obligation, proven here and nowhere
// else, but for the clauses of functions, which clause.go translates.

package check

import (
	"fmt"
	"math/big"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// owe proves goal, in which %[1]s is the term of the first of the values it is
// about, or reports msg. It takes the values and not their terms, so that no
// obligation is left out for want of one: a value without a term is any value of
// its type. Only one with an error that was reported already owes nothing.
func (fc *fnCtx) owe(code string, sp ast.Span, msg, expected, goal string, of ...val) bool {
	terms := make([]any, len(of))
	for i, v := range of {
		if v.t == invalid {
			return false
		}
		t := fc.termOf(v)
		if t == "" {
			return fc.prove("false", code, sp, msg, expected)
		}
		terms[i] = t
	}
	return fc.prove(fmt.Sprintf(goal, terms...), code, sp, msg, expected)
}

// termOf is what the solver calls a value: a number, a Bool, or the length of a
// list or a text. It is "" for a type of which it knows nothing.
func (fc *fnCtx) termOf(v val) string {
	switch v.t.(type) {
	case *types.Coll, *types.Text:
		return fc.lenOf(v)
	}
	if v.smt == "" {
		return fc.freshVal(v.t).smt
	}
	return v.smt
}

// lenOf is the term of the length of a list or a text. One in an element of a
// list has no name, so what is known of it is its type.
func (fc *fnCtx) lenOf(v val) string {
	if v.len == "" {
		return fc.freshVal(v.t).len
	}
	return v.len
}

// number is n as a value, for a goal.
func number(n int64) val { return constant(big.NewInt(n)) }

func constant(n *big.Int) val { return val{t: types.RangeOf(n, n), smt: smtInt(n)} }

// inside owes that the index i of xs, of the expression x, is one of its elements.
func (fc *fnCtx) inside(x *ast.Index, xs, i val) {
	it, ok1 := isInt(i.t)
	ct, ok2 := xs.t.(*types.Coll)
	if ok1 && ok2 && ct.Kind == types.KindArray && types.NewInt(0, ct.Cap-1).Contains(it) {
		return
	}
	fc.owe(diag.ProveIndex, x.Idx.ExprSpan(),
		fmt.Sprintf("index %s is not proven below %s.len", exprString(x.Idx), exprString(x.X)),
		fmt.Sprintf("0 <= %s < %s.len", exprString(x.Idx), exprString(x.X)),
		"(and (<= 0 %[1]s) (< %[1]s %[2]s))", i, xs)
}
