// Views (spec 4.3.2): lists, arrays, slices and texts read where they are.

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// lent checks e where a View is wanted. The view is of what e gives on its
// own, except that a list literal is an array of the view's elements and
// that a slice needs no capacity, as nothing is copied.
func (fc *fnCtx) lent(e ast.Expr, want *types.Coll) val {
	lit, ok := ast.Unparen(e).(*ast.ArrayLit)
	if !ok {
		return fc.inPlace(e, nil)
	}
	if n := int64(len(lit.Elems)); n > 0 {
		return fc.expr(e, &types.Coll{Kind: types.KindArray, Elem: want.Elem, Cap: n})
	}
	return fc.expr(e, &types.Coll{Kind: types.KindList, Elem: want.Elem, Cap: 1})
}

// inPlace checks e where it is only read, and before anything can change
// it: a slice is then a view of its base and not a copy.
func (fc *fnCtx) inPlace(e ast.Expr, want types.Type) val {
	if _, ok := ast.Unparen(e).(*ast.Slice); !ok || want != nil && !types.Lent(want) && !isColl(want) {
		return fc.value(e, want)
	}
	was := fc.anyCap
	fc.anyCap = true
	v := fc.expr(e, nil)
	fc.anyCap = was
	return v
}

// edited checks a, a list, an array, a part of one or another such view, whose
// elements are changed where they are. It gives the variable it is in, its value, the
// suffix of a write through it and the path of the whole collection, or "-" for one
// with none. fits says of the type of the whole whether it may be; where it may not,
// or a is no place, there is no variable.
func (fc *fnCtx) edited(a ast.Expr, fits func(types.Type) bool) (root *Var, v val, suffix, path string) {
	sl, isPart := ast.Unparen(a).(*ast.Slice)
	if isPart {
		a = sl.X
	}
	root, v, path = fc.place(a, false)
	if root == nil || !fits(v.t) {
		return nil, bad(), "", ""
	}
	suffix = elemSuffix(path)
	if isPart {
		in, was := v.in, fc.stamp(root)
		v = fc.sliceOf(sl, v, true)
		fc.foundBy(sl, sl.X, root, was, "the bounds")
		v.in = in
		fc.c.info.Types[sl] = v.t
	}
	if isPart || !fieldPath(path) {
		path = "-"
	}
	return root, v, suffix, path
}

// growPlace is place for the receiver of a method that changes its length.
func (fc *fnCtx) growPlace(f *ast.Member) (*Var, val, string) {
	root, cur, suffix := fc.place(f.X, false)
	if types.Lent(cur.t) {
		fc.errorf(diag.CheckAssign, f.Name.Span, "%s is a View: its elements can be changed, its length cannot", exprString(f.X))
		return nil, bad(), ""
	}
	return root, cur, suffix
}

func isColl(t types.Type) bool {
	_, ok := t.(*types.Coll)
	return ok
}

// toView lends what c.v is to a View parameter: the solver goes on knowing
// its length and elements, and nothing is copied.
func (c *conversion) toView(w *types.Coll) val {
	elem := types.Type(nil)
	switch t := c.v.t.(type) {
	case *types.Coll:
		if t.Kind != types.KindQueue {
			elem = t.Elem
		}
	case *types.Text:
		elem = types.Named("U8")
	}
	if elem == nil || !types.Alike(elem, w.Elem) {
		return c.mismatch()
	}
	if c.e != nil && (!types.Lent(c.v.t) || types.Edited(c.v.t)) {
		c.fc.c.info.Want[c.e] = w
	}
	c.v.t = w
	return c.v
}

// walksInPlace reports whether x walks a slice of a local list that its body
// cannot change, and so needs no copy of it.
func (fc *fnCtx) walksInPlace(x *ast.ForStmt) bool {
	sl, ok := x.Iter.(*ast.Slice)
	if !ok {
		return false
	}
	n, ok := sl.X.(*ast.Name)
	if !ok {
		return false
	}
	v := fc.scope.find(n.Name)
	return v != nil && isColl(v.Type) && !hasVar(fc.changedIn(x.Body), v)
}
