// What one part of an expression reads, a later part may not change.

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// An expression runs from left to right, and the checker proves it so: in
// xs[i + bump(i)], the first i is the value before the call. The C++ makes
// the call first and reads i after it. Rather than copy every operand in
// case, such an expression is refused (C035): a person reading it has to
// think about the order too. Every place that something may change has a
// version, so the check compares versions and needs no list of what changes
// what. A move leaves the version and is a change all the same (stamp).

// operands is one expression whose parts run in order: the variables,
// states and tables read by the parts seen so far, with their versions then.
type operands struct {
	ordered bool // whether the parts are read together, after all have run
	reads   []operandRead
	rows    []*Var // the views of rows that are read or written once all have run
}

type operandRead struct {
	v     *Var     // a variable, a state, or the rows or the length of a table
	table bool     // it is of a table
	e     ast.Expr // the place that is read
	ver   string
}

// readTogether reports whether the C++ of e may read its operands only after all
// of them have run. The others give each part a statement or a branch.
func readTogether(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Binary:
		op := x.Op.String()
		return op != "&&" && op != "||"
	case *ast.Call, *ast.Index, *ast.Slice, *ast.ArrayLit, *ast.RangeExpr:
		return true
	}
	return false
}

// inOrder runs check, which checks the parts of one expression or statement.
func (fc *fnCtx) inOrder(ordered bool, check func()) {
	outer := fc.parts
	fc.parts = &operands{ordered: ordered}
	check()
	fc.parts = outer
}

// ran says that the part e has just been checked: it may not have changed
// what the parts before it read.
func (fc *fnCtx) ran(e ast.Expr) {
	p := fc.parts
	if p == nil || !p.ordered || e == nil {
		return
	}
	for _, v := range p.rows {
		fc.useView(v, e.ExprSpan().End)
	}
	for i, r := range p.reads {
		if fc.stamp(r.v) == r.ver {
			continue
		}
		if !r.table && fc.changesBeside(e, r) {
			p.reads[i].ver = fc.stamp(r.v)
			continue
		}
		fc.changedLater(r.e, e, "a let on the line before that holds "+exprString(r.e))
		p.reads = nil
		return
	}
	fc.lateReads(e, func(r operandRead) {
		p.reads = append(p.reads, r)
		p.holdRow(r.v)
	})
}

// holdRow says that v, if it is the view of a row, is used after the parts that follow:
// its table may not change under it in them (C021).
func (p *operands) holdRow(v *Var) {
	if _, isRow := v.Type.(*types.View); isRow && p != nil {
		p.rows = append(p.rows, v)
	}
}

func (fc *fnCtx) changedLater(read, by ast.Expr, expected string) {
	fc.errorf(diag.CheckOrder, read.ExprSpan(), "%s is read here and changed by %s later in the same expression", exprString(read), exprString(by)).Expected = expected
}

// stamp is the version of v, and whether it was moved: it differs once anything may
// have changed what v holds.
func (fc *fnCtx) stamp(v *Var) string {
	if fc.st.moved[v] {
		return fc.st.ver[v] + " moved"
	}
	return fc.st.ver[v]
}

// gave says that v was just moved by naming it as n, where a part of an expression
// gives its value away. What was read of it before, the C++ may read after.
func (fc *fnCtx) gave(n *ast.Name, v *Var) {
	p := fc.parts
	if p == nil || !p.ordered {
		return
	}
	for i, r := range p.reads {
		if r.v != v {
			continue
		}
		if r.e != ast.Expr(n) {
			fc.changedLater(r.e, n, "a let on the line before that holds "+exprString(r.e))
			p.reads = nil
			return
		}
		p.reads[i].ver = fc.stamp(v)
	}
}

// foundBy refuses a written place in base, a part of root, when e, which finds it there
// and was just checked, changes base: root had the stamp was before. The proof is about
// what base was, and the C++ looks in what e left. what is what a let can hold.
func (fc *fnCtx) foundBy(e, base ast.Expr, root *Var, was, what string) {
	if fc.stamp(root) == was || fc.changesBeside(e, operandRead{v: root, e: base}) {
		return
	}
	fc.changedLater(base, e, "a let on the line before that holds "+what)
}

// changesBeside reports whether all that e changes in the variable of r are
// other fields than r reads: calls given w.rng leave w.way as it was.
func (fc *fnCtx) changesBeside(e ast.Expr, r operandRead) bool {
	var changed []ast.Expr
	known := true
	inV := func(x ast.Expr) bool {
		o := fc.c.info.Root(x)
		_, isState := o.(*StateObj)
		return isState || o != nil && o == Object(r.v)
	}
	ast.Walk(e, func(n any) {
		switch x := n.(type) {
		case *ast.BlockExpr, *ast.FnLit, *ast.GoExpr:
			known = false // statements: what they change is not looked for
		case *ast.Call:
			ci := fc.c.info.Calls[x]
			if ci == nil {
				known = false
				return
			}
			if ci.Func == nil {
				// A builtin that changes a place is on it, or given it.
				for _, a := range append([]ast.Expr{ci.Recv}, ci.Args...) {
					if a != nil && inV(a) {
						changed = append(changed, a)
					}
				}
				return
			}
			known = known && len(ci.Func.Writes) == 0
			for i, p := range ci.Func.Params {
				if p.Mode != ast.ModeLet && i < len(ci.Args) && inV(ci.Args[i]) {
					changed = append(changed, ci.Args[i])
				}
			}
		}
	})
	return known && len(changed) > 0 && !overlaps(r.e, changed)
}

// heldPlaces are the inout arguments of a call, by position, that are a
// variable or a field: the call is given what the other arguments leave there.
type heldPlaces map[int]heldPlace

type heldPlace struct {
	root *Var
	ver  string
}

// hold notes argument i, the place a in root. One found through an index is
// found before the other arguments run, which may not change it.
func (h heldPlaces) hold(fc *fnCtx, i int, a ast.Expr, root *Var) {
	if _, whole := fieldsTo(a); whole && root != nil {
		h[i] = heldPlace{root, fc.stamp(root)}
		return
	}
	fc.ran(a)
}

// readAgain gives vals the present value of each place that an argument after
// it has changed.
func (h heldPlaces) readAgain(fc *fnCtx, fn *Func, args []ast.Expr, vals []val) {
	for i, p := range fn.Params {
		if h[i].changed(fc) {
			_, vals[i], _ = fc.place(args[i], p.Mode == ast.ModeSet)
		}
	}
}

func (p heldPlace) changed(fc *fnCtx) bool { return p.root != nil && fc.stamp(p.root) != p.ver }

// lateReads gives what the C++ of e may read where e is used rather than
// where e stands: not what a call to a function was given, nor what an if or
// a match looked at, as those leave their value in a variable of its own.
func (fc *fnCtx) lateReads(e ast.Expr, add func(operandRead)) {
	// whole is the longest place around x: w.way, and not the w in it.
	named := func(x, whole ast.Expr) bool {
		o, ok := fc.c.info.Refs[x]
		if !ok {
			return false
		}
		read := func(v *Var, table bool) { add(operandRead{v, table, whole, fc.stamp(v)}) }
		switch o := o.(type) {
		case *Var:
			read(o, false)
		case *StateObj:
			if o.Type == nil || o.Type == invalid {
				return true
			}
			read(fc.stateVar(o), false)
		case *TableObj:
			read(fc.tables[o.T].rows, true)
			read(fc.tables[o.T].size, true)
		}
		return true
	}
	switch x := e.(type) {
	case *ast.Name:
		named(x, x)
	case *ast.Paren:
		fc.lateReads(x.X, add)
	case *ast.Unary:
		fc.lateReads(x.X, add)
	case *ast.SomeExpr:
		fc.lateReads(x.X, add)
	case *ast.Binary:
		fc.lateReads(x.X, add)
		fc.lateReads(x.Y, add)
	case *ast.Member:
		for in := ast.Expr(x); ; {
			if named(in, x) {
				break
			}
			m, ok := in.(*ast.Member)
			if !ok {
				fc.lateReads(in, add)
				break
			}
			in = m.X
		}
	case *ast.Index:
		fc.lateReads(x.X, add)
		fc.lateReads(x.Idx, add)
	case *ast.Slice:
		fc.lateReads(x.X, add)
		if x.Lo != nil {
			fc.lateReads(x.Lo, add)
		}
		if x.Hi != nil {
			fc.lateReads(x.Hi, add)
		}
	case *ast.ArrayLit:
		for _, el := range x.Elems {
			fc.lateReads(el, add)
		}
	case *ast.Handled:
		fc.lateReads(x.X, add)
	case *ast.Call:
		ci := fc.c.info.Calls[x]
		if ci == nil || ci.Func != nil || ci.does(changes|shows|looks) {
			return
		}
		if ci.Recv != nil {
			fc.lateReads(ci.Recv, add)
		}
		for _, a := range ci.Args {
			if a != nil {
				fc.lateReads(a, add)
			}
		}
	}
}
