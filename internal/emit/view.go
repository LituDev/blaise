// Slices, and views (spec 4.3.2).

package emit

import (
	"fmt"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// lent returns e as a view of type t.
func (f *fnEm) lent(e ast.Expr, t types.Type) string {
	if from := f.info.Types[e]; types.Lent(from) && !types.Edited(from) {
		return f.expr(e)
	}
	return fmt.Sprintf("%s(%s)", ctype(t), f.expr(e))
}

// edited returns the argument e of an inout View parameter of type t.
func (f *fnEm) edited(e ast.Expr, t types.Type) string {
	x, isPart := ast.Unparen(e).(*ast.Slice)
	if !isPart {
		if types.Edited(f.info.Types[e]) {
			return f.place(e)
		}
		return fmt.Sprintf("%s(%s)", ctype(t), f.place(e))
	}
	base := f.place(x.X)
	lo, hi := f.sliceBounds(x, base)
	return fmt.Sprintf("%s(%s).part(static_cast<std::size_t>(%s), static_cast<std::size_t>(%s))", ctype(t), base, lo, hi)
}

// operand returns one side of an operator, as a view where the checker
// compares it with one.
func (f *fnEm) operand(e ast.Expr) string {
	if t := f.info.Want[e]; types.Lent(t) {
		return f.lent(e, t)
	}
	return f.expr(e)
}

// slice returns the slice x as a C++ expression: a view whose capacity is
// that of the collection or text it is cut from.
func (f *fnEm) slice(x *ast.Slice) string {
	base := f.expr(x.X)
	lo, hi := f.sliceBounds(x, base)
	if t := f.info.Types[x]; types.Lent(t) {
		return fmt.Sprintf("%s(%s).part(static_cast<std::size_t>(%s), static_cast<std::size_t>(%s))", ctype(t), base, lo, hi)
	}
	var cp int64
	switch t := f.info.Types[x].(type) {
	case *types.Coll:
		cp = t.Cap
	case *types.Text:
		cp = t.Max
	}
	return fmt.Sprintf("%s.slice<%d>(static_cast<std::size_t>(%s), static_cast<std::size_t>(%s))", base, cp, lo, hi)
}

// sliced is the list that e is a slice of, its C++ and the bounds as arguments, for
// what takes the elements from where they are, with no temporary list.
func (f *fnEm) sliced(e ast.Expr) (of ast.Expr, base, bounds string) {
	x, ok := ast.Unparen(e).(*ast.Slice)
	if ok {
		_, ok = f.info.Types[x.X].(*types.Coll)
	}
	if !ok {
		return nil, "", ""
	}
	base = f.expr(x.X)
	lo, hi := f.sliceBounds(x, base)
	return x.X, base, fmt.Sprintf(", static_cast<std::size_t>(%s), static_cast<std::size_t>(%s)", lo, hi)
}

// sliceBounds emits both bounds of x[lo..hi], of which base is the C++ of x: that is
// made first, and once, as a call in it may change something.
func (f *fnEm) sliceBounds(x *ast.Slice, base string) (lo, hi string) {
	lo = "0"
	if x.Lo != nil {
		lo = f.value(x.Lo, nil)
	}
	hi = base + ".len"
	if x.Hi != nil {
		hi = f.value(x.Hi, nil)
		if x.Inclusive {
			hi = "bz::I(" + hi + ") + 1"
		}
	}
	return lo, hi
}
