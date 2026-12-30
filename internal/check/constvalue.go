// The values of constant expressions: sizes, bounds, and the elements of
// constant arrays.

package check

import (
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/token"
	"github.com/LituDev/blaise/internal/types"
)

// constArray reads the array literal e as the value of constant k of type t:
// a table built into the program.
func (c *checker) constArray(x ctx, f *project.SourceFile, k *Const, t *types.Coll, e ast.Expr) {
	if t.Kind != types.KindArray {
		c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a constant collection is an Array, whose length never changes, not %s", t)
		return
	}
	lit, ok := e.(*ast.ArrayLit)
	if !ok {
		c.errorf(diag.CheckDecl, f, e.ExprSpan(), "an array constant must be an array literal")
		return
	}
	if int64(len(lit.Elems)) != t.Cap {
		c.errorf(diag.CheckLiteral, f, lit.Span, "%d elements where %s has %d", len(lit.Elems), t, t.Cap)
		return
	}
	for i, el := range lit.Elems {
		sub := &Const{Name: k.Name + "[" + strconv.Itoa(i) + "]", Mod: k.Mod, Type: t.Elem, state: 2}
		c.constValue(x, f, sub, el)
		k.Fields = append(k.Fields, sub)
	}
}

// constTypeOf resolves the type named by a record literal: Name or
// module.Name.
func (c *checker) constTypeOf(x ctx, e ast.Expr) Object {
	switch n := e.(type) {
	case *ast.Name:
		return c.lookup(x, n.Name)
	case *ast.Member:
		if m, ok := n.X.(*ast.Name); ok {
			o, _ := c.lookupIn(x, m.Name, n.Name.Name)
			return o
		}
	}
	return nil
}

// constInt evaluates a constant integer expression: literals, integer
// constants, unary minus, + - * / %, and parentheses.
func (c *checker) constInt(x ctx, e ast.Expr) (*big.Int, bool) {
	switch e := e.(type) {
	case *ast.IntLit:
		v, ok := ParseInt(e.Text)
		if !ok {
			c.errorf(diag.CheckLiteral, x.f, e.Span, "malformed integer literal")
		}
		return v, ok
	case *ast.Paren:
		return c.constInt(x, e.X)
	case *ast.Unary:
		if e.Op.String() == "-" {
			v, ok := c.constInt(x, e.X)
			if ok {
				v = new(big.Int).Neg(v)
			}
			return v, ok
		}
	case *ast.Binary:
		a, ok1 := c.constInt(x, e.X)
		b, ok2 := c.constInt(x, e.Y)
		if !ok1 || !ok2 {
			return nil, false
		}
		r := new(big.Int)
		switch e.Op.String() {
		case "+":
			return r.Add(a, b), true
		case "-":
			return r.Sub(a, b), true
		case "*":
			return r.Mul(a, b), true
		case "/", "%":
			if b.Sign() == 0 {
				c.errorf(diag.ProveDivisor, x.f, e.Y.ExprSpan(), "division by zero in a constant")
				return nil, false
			}
			if e.Op.String() == "/" {
				return r.Quo(a, b), true
			}
			return r.Rem(a, b), true
		}
	case *ast.Name:
		if k, ok := c.lookup(x, e.Name).(*Const); ok {
			c.resolveConst(k)
			c.info.Refs[e] = k
			if k.Int != nil {
				return k.Int, true
			}
		}
	case *ast.Member:
		if mn, ok := e.X.(*ast.Name); ok {
			if o, _ := c.lookupIn(x, mn.Name, e.Name.Name); o != nil {
				if k, ok := o.(*Const); ok {
					c.resolveConst(k)
					c.info.Refs[e] = k
					if k.Int != nil {
						return k.Int, true
					}
				}
			}
		}
	}
	c.errorf(diag.CheckDecl, x.f, e.ExprSpan(), "expected a constant integer expression")
	return nil, false
}

func (c *checker) constSize(x ctx, e ast.Expr) int64 {
	v, ok := c.constInt(x, e)
	if !ok {
		return 1
	}
	if v.Sign() <= 0 || !v.IsInt64() || v.Int64() > 1<<24 {
		c.errorf(diag.CheckDecl, x.f, e.ExprSpan(), "a capacity must be between 1 and %d", 1<<24)
		return 1
	}
	return v.Int64()
}

// sizeArg is constSize, with the capacity parameter e names, if it is one.
func (c *checker) sizeArg(x ctx, e ast.Expr) (int64, *types.Record) {
	var of *types.Record
	if n, ok := e.(*ast.Name); ok {
		if k, ok := c.lookup(x, n.Name).(*Const); ok {
			of = k.Param
		}
	}
	return c.constSize(x, e), of
}

// constFloat reads the value of a float constant: a number literal, maybe
// negated, that is finite. It returns the C++ literal, or "0.0".
func (c *checker) constFloat(f *project.SourceFile, e ast.Expr) string {
	sign := ""
	x := e
	if u, ok := x.(*ast.Unary); ok && u.Op == token.Minus {
		sign, x = "-", u.X
	}
	var text string
	switch l := x.(type) {
	case *ast.FloatLit:
		text = strings.ReplaceAll(l.Text, "_", "")
	case *ast.IntLit:
		text = strings.ReplaceAll(l.Text, "_", "") + ".0"
		if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0b") || strings.HasPrefix(text, "0o") {
			text = ""
		}
	}
	if v, err := strconv.ParseFloat(text, 64); text == "" || err != nil || math.IsInf(v, 0) {
		c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a float constant must be a decimal number literal")
		return "0.0"
	}
	return sign + text
}
