package check

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
	"github.com/LituDev/blaise/internal/types"
)

// Compound maps `x += e` to the `x + e` it stands for.
var compoundOps = map[token.Kind]token.Kind{token.PlusEq: token.Plus, token.MinusEq: token.Minus, token.StarEq: token.Star}

// stmt checks a statement and reports whether it always leaves the current
// path (return, fail, break, continue).
func (fc *fnCtx) stmt(s ast.Stmt) bool {
	leaves := false
	_, assigns := s.(*ast.AssignStmt)
	fc.inOrder(assigns, func() { leaves = fc.stmt0(s) })
	return leaves
}

func (fc *fnCtx) stmt0(s ast.Stmt) bool {
	switch x := s.(type) {
	case *ast.Block:
		_, l := fc.blockValue(x, nil, true)
		return l
	case *ast.LetStmt:
		return fc.letStmt(&x.Name, x.Type, x.Value, false)
	case *ast.VarStmt:
		if x.Value == nil {
			if x.Type == nil {
				fc.errorf(diag.CheckType, x.Span, "var %s needs a type or a value", x.Name.Name)
				return false
			}
			t := fc.c.resolveType(fc.x, x.Type)
			if _, ok := t.(*types.Owned); ok {
				fc.errorf(diag.CheckForeign, x.Span, "an owned handle needs a value when it is declared")
			}
			if isTask(t) {
				fc.errorf(diag.CheckTask, x.Span, "a %s needs a value when it is declared", t).Expected = map[bool]string{true: "= tasks()", false: "= go heavy f(...) else ..."}[isGroup(t)]
			}
			v := fc.newVar(x.Name.Name, t, true)
			fc.c.def(fc.x.f, &x.Name, v)
			fc.st.uninit[v] = true
			return false
		}
		return fc.letStmt(&x.Name, x.Type, x.Value, true)
	case *ast.AssignStmt:
		fc.assign(x)
		return false
	case *ast.ReturnStmt:
		if fc.inBody+fc.inSecond > 0 {
			fc.noLeave(s)
			return true
		}
		fc.returnStmt(x)
		return true
	case *ast.FailStmt:
		fc.noTestIn(s)
		fc.failStmt(x)
		return true
	case *ast.BreakStmt, *ast.ContinueStmt:
		if n := len(fc.loops); n > 0 && fc.loops[n-1].parallel {
			fc.noLeave(s)
		} else if n == 0 {
			fc.errorf(diag.CheckLoop, s.StmtSpan(), "break and continue are only allowed in a loop")
		} else if _, ok := s.(*ast.BreakStmt); ok {
			fc.loops[len(fc.loops)-1].hasBreak = true
			fc.leaveLoopBlocks(s.StmtSpan())
			fc.edgeHere(false)
		} else {
			fc.leaveLoopBlocks(s.StmtSpan())
			fc.edgeHere(true)
		}
		return true
	case *ast.ExpectStmt:
		fc.noTestIn(s)
		if fc.test == nil {
			fc.errorf(diag.CheckType, x.Span, "expect is only allowed in examples and tests")
		}
		v := fc.value(x.Cond, types.Bool)
		if v.smt != "" {
			fc.assume(v.smt)
		}
		return false
	case *ast.ForStmt:
		fc.forStmt(x)
		return false
	case *ast.ParallelStmt:
		fc.parallelStmt(x)
		return false
	case *ast.WhileStmt:
		return fc.whileStmt(x)
	case *ast.ExprStmt:
		return fc.exprStmt(x)
	case *ast.SelectStmt:
		return fc.selectStmt(x)
	}
	fc.errorf(diag.CheckUnsupported, s.StmtSpan(), "statement not supported yet")
	return false
}

func (fc *fnCtx) exprStmt(x *ast.ExprStmt) bool {
	var v val
	leaves := false
	switch e := x.X.(type) {
	case *ast.IfExpr:
		v, leaves = fc.ifExpr(e, nil, true)
		fc.c.info.Types[e] = v.t
	case *ast.MatchExpr:
		v, leaves = fc.matchExpr(e, nil, true)
		fc.c.info.Types[e] = v.t
	case *ast.Handled:
		v, leaves = fc.handled(e, nil, true)
		fc.c.info.Types[e] = v.t
	default:
		v = fc.expr(x.X, nil)
		if _, ok := v.t.(*types.Result); ok {
			fc.errorf(diag.CheckUnhandled, x.X.ExprSpan(), "%s can fail and must be handled", exprString(x.X)).Expected = exprString(x.X) + " else ..."
			return false
		}
		if v.t != types.Type(types.Unit) && v.t != types.Type(types.Never) && v.t != invalid {
			fc.errorf(diag.CheckDropped, x.X.ExprSpan(), "the value of %s is dropped; write let _ = ...", exprString(x.X)).Expected = "let _ = " + exprString(x.X)
		}
	}
	return leaves || v.t == types.Type(types.Never)
}

func (fc *fnCtx) letStmt(name *ast.Ident, tt ast.Type, value ast.Expr, mutable bool) bool {
	var want types.Type
	if tt != nil {
		want = fc.c.resolveType(fc.x, tt)
	}
	frame := fc.frame
	v := fc.value(value, want)
	if v.t == types.Type(types.Never) {
		return true
	}
	if part, ok := ast.Unparen(value).(*ast.Slice); ok {
		// Said here and not of the whole stack, which does not say where.
		if ct, ok := v.t.(*types.Coll); ok && !ct.Lent && fc.c.prog.Proj.Manifest.StackMax > 0 && ct.Cap > fc.c.prog.Proj.Manifest.StackMax {
			fc.frame = frame
			fc.errorf(diag.CheckRecursion, value.ExprSpan(), "this part of %s is a copy, of up to %d elements as far as is known here", exprString(part.X), ct.Cap).Expected = "to pass it, unnamed, to a function that takes a View, which copies nothing, or a test on the length before it"
			v = bad()
		}
	}
	fc.moveFrom(value)
	if o, ok := v.t.(*types.Optional); ok {
		if _, isView := o.Elem.(*types.View); isView {
			fc.errorf(diag.CheckHandle, value.ExprSpan(), "%s holds a row view, so it must be handled in the same statement", exprString(value)).Expected = exprString(value) + " else ..."
			v = bad()
		}
	}
	t := v.t
	if want != nil {
		t = want
	}
	if name.Name == "_" {
		if isTask(t) {
			fc.errorf(diag.CheckTask, name.Span, "a task is joined by the code that started it; name it").Expected = "let t = go ...; t.join(within: ms) else ..., or go ... in a group, which is joined as one"
		}
		return false
	}
	switch {
	case t == invalid:
	case t == types.Type(types.Unit):
		fc.errorf(diag.CheckType, value.ExprSpan(), "%s has no value", exprString(value))
		t = invalid
	case t == types.Type(types.None):
		fc.errorf(diag.CheckLiteral, value.ExprSpan(), "the type of none is not known; annotate the binding")
		t = invalid
	case want == nil && v.untyped:
		fc.errorf(diag.CheckLiteral, value.ExprSpan(), "an integer literal needs a type; write %s %s: T = ...", map[bool]string{true: "var", false: "let"}[mutable], name.Name)
		t = invalid
	case want == nil && mutable && !v.declared:
		// Arithmetic on a Wrap or a Count gives that type again: it is
		// what the variable holds, and no range has to be chosen.
		if it, ok := t.(*types.Int); ok && it.Mode == types.IntPlain {
			fc.errorf(diag.CheckType, name.Span, "var %s needs a type: its initialiser has no declared range", name.Name).Expected = fmt.Sprintf("var %s: %s = ...", name.Name, t)
		}
	}
	fc.builtInPlace(value, v.t, t)
	nv := fc.newVar(name.Name, t, mutable)
	nv.Owned = true
	fc.c.def(fc.x.f, name, nv)
	if isTask(t) {
		fc.holdTask(nv, name.Span)
	}
	if _, ok := t.(*types.View); ok {
		if mutable {
			fc.errorf(diag.CheckType, name.Span, "a row view is bound with let")
		}
		fc.addView(nv, value.ExprSpan().End, nil)
	}
	fc.bind(nv, v)
	return false
}

// place checks the target of an assignment or an inout/set argument. It
// returns the root variable, the value currently there, and the field path
// suffix ("" for the variable itself, "-" when it goes through an index).
func (fc *fnCtx) place(e ast.Expr, initialising bool) (*Var, val, string) {
	for _, l := range fc.parLogs {
		l.places = append(l.places, e)
	}
	return fc.placeIn(e, initialising)
}

func (fc *fnCtx) placeIn(e ast.Expr, initialising bool) (*Var, val, string) {
	switch x := e.(type) {
	case *ast.Paren:
		return fc.placeIn(x.X, initialising)
	case *ast.Name:
		v := fc.scope.find(x.Name)
		if v == nil {
			if so := fc.stateRef(x); so != nil {
				fc.access(so, true, x.Span, "assigning "+so.Name)
				if so.Type == nil {
					return nil, bad(), ""
				}
				fc.c.info.Types[e] = so.Type
				sv := fc.stateVar(so)
				return sv, fc.varVal(sv), ""
			}
			fc.expr(e, nil)
			return nil, bad(), ""
		}
		fc.c.info.Refs[x] = v
		if vt, ok := v.Type.(*types.View); ok {
			fc.useView(v, x.Span.End)
			fc.parts.holdRow(v)
			if !vt.Mutable {
				fc.errorf(diag.CheckAssign, x.Span, "%s is a read-only view; get it with edit or edit_at to modify the row", x.Name)
				return nil, bad(), ""
			}
			fc.c.info.Types[e] = v.Type
			return v, fc.varVal(v), ""
		}
		if fc.st.moved[v] && !initialising {
			fc.errorf(diag.CheckMoved, x.Span, "%s was moved; use copy(...) where it was moved to keep using it", x.Name)
		}
		if !v.Mutable {
			what := "declared with let"
			if v.Param {
				what = "a parameter; declare it inout to modify it"
			}
			fc.errorf(diag.CheckAssign, x.Span, "%s is %s", x.Name, what)
			return nil, bad(), ""
		}
		var cur val
		if fc.st.uninit[v] {
			if !initialising {
				fc.errorf(diag.CheckUninit, x.Span, "%s is used before it is initialised", x.Name)
			}
			cur = val{t: v.Type}
		} else {
			cur = fc.varVal(v)
		}
		fc.c.info.Types[e] = v.Type
		return v, cur, ""
	case *ast.Member:
		root, base, suffix := fc.placeIn(x.X, false)
		if root == nil {
			return nil, bad(), ""
		}
		r, ok := base.t.(*types.Record)
		if vt, isView := base.t.(*types.View); isView {
			r, ok = vt.Table.Row, true
		}
		if !ok {
			fc.errorf(diag.CheckAssign, x.Span, "only fields of records can be assigned")
			return nil, bad(), ""
		}
		ft, ok := r.Field(x.Name.Name)
		if !ok {
			fc.errorf(diag.CheckUnknown, x.Name.Span, "%s has no field %s", r, x.Name.Name)
			return nil, bad(), ""
		}
		fc.c.info.Types[e] = ft
		if base.in != nil {
			// A field of an element writes the elements of that collection:
			// its length and the root's other parts are kept.
			return root, fc.placeAt(base.in.field(x.Name.Name), ft), suffix
		}
		if !fieldPath(suffix) || base.path == "" {
			return root, val{t: ft}, "-"
		}
		cur := fc.symVal(base.path+"/"+x.Name.Name, ft)
		return root, cur, suffix + "/" + x.Name.Name
	case *ast.Index:
		root, base, bs := fc.placeIn(x.X, false)
		if root == nil {
			return nil, bad(), ""
		}
		ct, ok := base.t.(*types.Coll)
		if !ok || (ct.Kind != types.KindList && ct.Kind != types.KindArray) {
			fc.errorf(diag.CheckOperator, x.Span, "%s cannot be indexed", base.t)
			return nil, bad(), ""
		}
		was := fc.stamp(root)
		idx := fc.value(x.Idx, nil)
		fc.foundBy(x.Idx, x.X, root, was, "the index")
		fc.inside(x, base, idx)
		fc.c.info.Types[e] = ct.Elem
		in := base.in.contents()
		switch {
		case in != nil:
		case base.path == "" || idx.smt == "":
			return root, val{t: ct.Elem}, "-"
		default:
			in = &spot{coll: base.path, elem: ct.Elem, idx: idx.smt}
		}
		return root, fc.placeAt(in, ct.Elem), elemSuffix(bs)
	}
	fc.errorf(diag.CheckAssign, e.ExprSpan(), "this cannot be assigned")
	return nil, bad(), ""
}

// placeAt is the value at s, for a place: a number there needs no term to be
// written.
func (fc *fnCtx) placeAt(s *spot, t types.Type) val {
	if scalarSort(t) != "" {
		return val{t: t, in: s}
	}
	return fc.at(s, t)
}

func (fc *fnCtx) assign(x *ast.AssignStmt) {
	was := fc.st.clone()
	root, cur, suffix := fc.place(x.Target, x.Op == token.Assign)
	if types.Lent(cur.t) {
		fc.errorf(diag.CheckAssign, x.Target.ExprSpan(), "%s is a View: its elements can be changed, one at a time, and not what it is of", exprString(x.Target))
		root = nil
	}
	if root == nil {
		fc.expr(x.Value, nil)
		return
	}
	if !fieldPath(suffix) {
		fc.ran(x.Target) // xs[i] = f(xs): the element is found first
	}
	if name := unforgotten(was, was, fc.st); name != "" && x.Op != token.Assign {
		// It stands for target = target + value, which would find the target twice.
		fc.errorf(diag.CheckOrder, x.Target.ExprSpan(), "%s reads its target and writes it, and finding it changes %s", x.Op, strings.TrimPrefix(name, "state.")).Expected = "a let on the line before that holds the index"
		fc.expr(x.Value, nil)
		return
	}
	var v val
	if x.Op == token.Assign {
		v = fc.value(x.Value, cur.t)
		fc.moveFrom(x.Value)
	} else {
		op, ok := compoundOps[x.Op]
		if !ok {
			fc.errorf(diag.CheckOperator, x.Span, "unknown assignment operator %s", x.Op)
			return
		}
		if fc.st.uninit[root] {
			fc.errorf(diag.CheckUninit, x.Target.ExprSpan(), "%s is used before it is initialised", exprString(x.Target))
		}
		bin := &ast.Binary{Op: op, X: x.Target, Y: x.Value, Span: x.Span}
		fc.c.info.Compounds[x] = bin
		bv := fc.binary(bin, cur.t)
		fc.c.info.Types[bin] = bv.t
		v = fc.convert(bin, bv, cur.t)
	}
	if suffix == "" {
		if isTask(root.Type) {
			if root.Mode == ast.ModeInout {
				fc.errorf(diag.CheckTask, x.Target.ExprSpan(), "%s is the caller's, who joins it: it stays the group it is", root.Name)
			}
			if fc.st.pending[root] {
				fc.errorf(diag.CheckTask, x.Target.ExprSpan(), "%s may still be running: join it before giving it a new one", root.Name).Expected = root.Name + ".join(within: ms) else ..."
			}
			fc.st.pending[root] = true
		}
		delete(fc.st.uninit, root)
		delete(fc.st.moved, root)
	}
	if raw := fc.write(root, suffix, cur.in, v); fieldPath(suffix) {
		fc.declareSym(raw+suffix, cur.t)
		for _, f := range fc.equate(raw+suffix, cur.t, v) {
			fc.assume(f)
		}
	}
}

func (fc *fnCtx) returnStmt(x *ast.ReturnStmt) {
	if fc.test != nil {
		if x.Value != nil {
			fc.errorf(diag.CheckReturn, x.Span, "return in a test takes no value")
		}
		return
	}
	fn := fc.fn
	if x.Value == nil {
		if fn.Result != types.Type(types.Unit) {
			fc.errorf(diag.CheckReturn, x.Span, "%s must return a %s", fn.Name, fn.Result).Expected = "return <" + fn.Result.String() + ">"
		}
		fc.checkSetParamsInit(x.Span)
		fc.leaveFunction(x.Span)
		fc.proveEnsures(nil, x.Span)
		return
	}
	unit := fn.Result == types.Type(types.Unit)
	want := fn.Result
	if unit {
		want = nil
	}
	v := fc.expr(x.Value, want)
	if holdsOwned(fn.Result) {
		fc.moveFrom(x.Value) // what has one owner leaves with the result
	}
	if r, ok := v.t.(*types.Result); ok {
		// Forwarding: the same result type passes through unchanged, a unit
		// one included (return f() in a function -> or E). The postconditions
		// are owed only when it succeeds.
		if fn.Err == nil || r.Err != fn.Err || !types.Identical(r.Val, fn.Result) {
			fc.errorf(diag.CheckUnhandled, x.Value.ExprSpan(), "%s can fail and must be handled; only a %s can be returned unchanged", exprString(x.Value), (&types.Result{Val: fn.Result, Err: fnErr(fn)}).String())
			return
		}
		for _, f := range v.okFacts {
			fc.assume(f)
		}
		succ := v
		succ.t = r.Val
		succ.okFacts, succ.errFacts, succ.some = nil, nil, ""
		fc.checkSetParamsInit(x.Span)
		fc.leaveFunction(x.Span)
		if unit {
			fc.proveEnsures(nil, x.Span)
		} else {
			fc.proveEnsures(&succ, x.Span)
		}
		return
	}
	if unit {
		if v.t != invalid {
			fc.errorf(diag.CheckReturn, x.Value.ExprSpan(), "%s returns nothing", fn.Name)
		}
		return
	}
	v = fc.convert(x.Value, v, fn.Result)
	fc.checkSetParamsInit(x.Span)
	fc.leaveFunction(x.Span)
	fc.proveEnsures(&v, x.Span)
}

func fnErr(fn *Func) *types.Enum {
	if fn.Err != nil {
		return fn.Err
	}
	return &types.Enum{Name: "E"}
}

func (fc *fnCtx) failStmt(x *ast.FailStmt) {
	if fc.test != nil {
		if x.Value != nil {
			fc.errorf(diag.CheckFail, x.Span, "fail in a test takes no value; it fails the test")
		}
		return
	}
	if x.Value == nil {
		fc.errorf(diag.CheckFail, x.Span, "fail needs an error value outside tests")
		return
	}
	if fc.fn.Err == nil {
		fc.errorf(diag.CheckFail, x.Span, "%s cannot fail; declare its error type with -> T or E", fc.fn.Name)
		fc.expr(x.Value, nil)
		return
	}
	fc.value(x.Value, fc.fn.Err)
	fc.unjoined(0, &x.Span)
}
