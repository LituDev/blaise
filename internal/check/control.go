package check

import (
	"fmt"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// unify gives the type of a value that comes from one of two branches.
func unify(a, b types.Type) (types.Type, bool) {
	switch {
	case a == types.Type(types.Never) || a == invalid:
		return b, true
	case b == types.Type(types.Never) || b == invalid:
		return a, true
	}
	ai, ok1 := isInt(a)
	bi, ok2 := isInt(b)
	if ok1 && ok2 {
		if (ai.Mode == types.IntWrap) != (bi.Mode == types.IntWrap) {
			// What one of them may have done, the value may have.
			if ai.Mode != types.IntWrap {
				ai, bi = bi, ai
			}
			return ai, ai.Contains(bi)
		}
		// A named type that holds the other arm's range keeps its name, so
		// `match o { some(c) -> f(c)?, none -> 0 }` stays I64.
		if ai.Name != "" && ai.Contains(bi) {
			return ai, true
		}
		if bi.Name != "" && bi.Contains(ai) {
			return bi, true
		}
		return types.Hull(ai, bi), true
	}
	if a == types.Type(types.None) {
		if _, ok := b.(*types.Optional); ok {
			return b, true
		}
	}
	if b == types.Type(types.None) {
		if _, ok := a.(*types.Optional); ok {
			return a, true
		}
	}
	if at, ok := a.(*types.Text); ok {
		if bt, ok := b.(*types.Text); ok {
			if bt.Max > at.Max {
				return b, true
			}
			return a, true
		}
	}
	if types.Identical(a, b) {
		return a, true
	}
	return nil, false
}

// blockValue checks a block. When isStmt is false, its last statement, if
// an expression, gives the block's value.
func (fc *fnCtx) blockValue(b *ast.Block, want types.Type, isStmt bool) (val, bool) {
	fc.pushScope()
	defer fc.popScope()
	fc.pushBlock()
	leaves := false
	result := val{t: types.Unit}
	defer func() { fc.popBlock(!leaves) }()
	for i, s := range b.Stmts {
		if leaves {
			fc.errorf(diag.CheckReturn, s.StmtSpan(), "this statement is never reached")
			break
		}
		if i == len(b.Stmts)-1 && !isStmt {
			if es, ok := s.(*ast.ExprStmt); ok {
				result = fc.value(es.X, want)
				if holdsOwned(result.t) {
					fc.moveFrom(es.X) // the block's value leaves with what it owns
				}
				leaves = result.t == types.Type(types.Never)
				continue
			}
		}
		leaves = fc.stmt(s)
	}
	if leaves {
		return val{t: types.Never}, true
	}
	if !isStmt && want != nil && want != types.Type(types.Unit) && result.t == types.Type(types.Unit) {
		fc.errorf(diag.CheckType, ast.Span{Start: b.Span.End, End: b.Span.End}, "this block must end with a value of type %s", want).Expected = want.String()
		return bad(), false
	}
	return result, false
}

// checkBlockStmts checks a function or test body.
func (fc *fnCtx) checkBlockStmts(b *ast.Block) bool {
	_, leaves := fc.blockValue(b, nil, true)
	return leaves
}

// arm checks what an arm of a match or a select, or an else, does, and reports
// whether it leaves. As a statement an expression there is one like any other: it may
// not fail unseen, nor drop a value.
func (fc *fnCtx) arm(body ast.Expr, want types.Type, isStmt bool) (val, bool) {
	switch body := body.(type) {
	case *ast.BlockExpr:
		return fc.blockValue(body.Block, want, isStmt)
	case *ast.LeaveExpr:
		return val{t: types.Never}, fc.stmt(body.Stmt)
	}
	if isStmt {
		return val{t: types.Unit}, fc.exprStmt(&ast.ExprStmt{X: body})
	}
	v := fc.value(body, want)
	if holdsOwned(v.t) {
		fc.moveFrom(body)
	}
	return v, v.t == types.Type(types.Never)
}

// armOut is the outcome of one branch of a value-producing construct.
type armOut struct {
	b branch
	v val
}

// finishArms joins the branches of an if, match or else, giving the
// construct's value.
func (fc *fnCtx) finishArms(outs []armOut, want types.Type, isStmt bool, sp ast.Span) (val, bool) {
	var bs []branch
	if isStmt {
		for _, o := range outs {
			bs = append(bs, o.b)
		}
		return val{t: types.Unit}, fc.join(bs)
	}
	t := want
	if t == nil {
		t = types.Never
		for _, o := range outs {
			if o.b.leaves {
				continue
			}
			u, ok := unify(t, o.v.t)
			if !ok {
				fc.errorf(diag.CheckType, sp, "branches have different types: %s and %s", t, o.v.t)
				t = invalid
				break
			}
			t = u
		}
	}
	allLeave := true
	for _, o := range outs {
		if !o.b.leaves {
			allLeave = false
		}
	}
	if allLeave {
		for _, o := range outs {
			bs = append(bs, o.b)
		}
		fc.join(bs)
		return val{t: types.Never}, true
	}
	r := val{t: t}
	_, isRecord := t.(*types.Record)
	if isRecord {
		// A record keeps a symbol path, so that what each branch knows of
		// its fields (an ensures on result.f) survives the join.
		r = fc.freshPlace(t)
	} else if t != invalid && t != types.Type(types.Never) {
		r = fc.freshVal(t)
	}
	for _, o := range outs {
		b := o.b
		if !b.leaves {
			if isRecord {
				b.facts = append(b.facts, fc.equate(r.path, t, o.v)...)
			}
			if r.smt != "" && o.v.smt != "" {
				b.facts = append(b.facts, fmt.Sprintf("(= %s %s)", r.smt, o.v.smt))
			}
			if r.len != "" && o.v.len != "" {
				b.facts = append(b.facts, fmt.Sprintf("(= %s %s)", r.len, o.v.len))
			}
		}
		bs = append(bs, b)
	}
	fc.join(bs)
	return r, false
}

// ---------------------------------------------------------------- if

func (fc *fnCtx) ifExpr(e *ast.IfExpr, want types.Type, isStmt bool) (val, bool) {
	g, bind := fc.cond(e.Cond)
	base := fc.st.clone()
	mark := len(fc.facts)
	var outs []armOut

	fc.pushScope()
	bind()
	fc.assume(g)
	v, l := fc.blockValue(e.Then, want, isStmt)
	fc.popScope()
	outs = append(outs, armOut{fc.endBranch(mark, base, g, l), v})

	ng := "(not " + g + ")"
	fc.assume(ng)
	switch el := e.Else.(type) {
	case nil:
		if !isStmt {
			fc.errorf(diag.CheckType, e.Span, "an if used as a value needs an else")
		}
		v, l = val{t: types.Unit}, false
	case *ast.BlockExpr:
		v, l = fc.blockValue(el.Block, want, isStmt)
	case *ast.IfExpr:
		v, l = fc.ifExpr(el, want, isStmt)
		fc.c.info.Types[el] = v.t
	}
	outs = append(outs, armOut{fc.endBranch(mark, base, ng, l), v})
	return fc.finishArms(outs, want, isStmt, e.Span)
}

// cond checks the condition of an if or while. It returns the guard term,
// and a function that declares the pattern's bindings in the current scope.
func (fc *fnCtx) cond(c ast.Cond) (string, func()) {
	if c.Pat == nil {
		v := fc.value(c.X, types.Bool)
		if v.smt == "" {
			return fc.freshBool(), func() {}
		}
		return v.smt, func() {}
	}
	v := fc.value(c.X, nil)
	if v.t == invalid {
		return fc.freshBool(), func() {}
	}
	return fc.pattern(c.Pat, v.t, v)
}

// ---------------------------------------------------------------- handling

// propagates checks that ? can pass on the failure of e: a result, in a
// function (not a test) that fails with the same error type.
func (fc *fnCtx) propagates(e *ast.Handled, hi *HandleInfo) {
	switch {
	case hi.Optional:
		fc.errorf(diag.CheckHandle, e.Span, "? applies to results; handle an optional with else")
	case fc.test != nil:
		fc.errorf(diag.CheckHandle, e.Span, "? cannot be used in a test; use else fail")
	case fc.err == nil:
		fc.errorf(diag.CheckHandle, e.Span, "? needs a function that can fail with %s", hi.Err)
	case fc.err != hi.Err:
		fc.errorf(diag.CheckHandle, e.Span, "? needs the function's error type to be %s, found %s", hi.Err, fc.err).Expected = "else |e| fail ..."
	}
}

// neverFails decides hi.Never: whether a failure, whose facts are errFacts,
// contradicts what is known here. Code checked more than once has to prove it
// each time.
func (fc *fnCtx) neverFails(hi *HandleInfo, errFacts []string) {
	if fc.trial > 0 || len(errFacts) == 0 || hi.seen && !hi.Never {
		return
	}
	hi.seen = true
	hi.Never = fc.cannotBe(errFacts)
}

func (fc *fnCtx) handled(e *ast.Handled, want types.Type, isStmt bool) (val, bool) {
	xv := fc.expr(e.X, want)
	if xv.t == invalid {
		if e.Expr != nil {
			if b, ok := e.Expr.(*ast.BlockExpr); ok {
				fc.blockValue(b.Block, nil, true)
			}
		}
		return bad(), false
	}
	hi := &HandleInfo{}
	switch t := xv.t.(type) {
	case *types.Result:
		hi.Val, hi.Err = t.Val, t.Err
	case *types.Optional:
		hi.Val, hi.Optional = t.Elem, true
	default:
		fc.errorf(diag.CheckHandle, e.X.ExprSpan(), "%s cannot fail; there is nothing to handle", exprString(e.X))
		return bad(), false
	}
	if was := fc.c.info.Handled[e]; was != nil {
		hi.Never, hi.seen = was.Never, was.seen
	}
	fc.c.info.Handled[e] = hi
	if holdsOwned(hi.Val) {
		fc.moveFrom(e.X) // what has one owner leaves the variable that held it
	}
	fc.handledSite(e, hi, xv.okFacts, xv.errFacts)
	if hi.Optional && xv.some != "" {
		xv.okFacts = append(append([]string(nil), xv.okFacts...), xv.some)
		xv.errFacts = append(append([]string(nil), xv.errFacts...), "(not "+xv.some+")")
	}
	fc.neverFails(hi, xv.errFacts)
	succ := xv
	succ.t = hi.Val
	succ.okFacts, succ.errFacts, succ.some = nil, nil, ""

	if isStmt && hi.Val != types.Type(types.Unit) {
		fc.errorf(diag.CheckDropped, e.Span, "the value of %s is dropped; write let _ = ...", exprString(e.X)).Expected = "let _ = " + exprString(e.X)
	}

	if e.Kind == ast.HandlePropagate {
		fc.propagates(e, hi)
		fc.unjoined(0, &e.Span)
		for _, f := range xv.okFacts {
			fc.assume(f)
		}
		if isStmt {
			return val{t: types.Unit}, false
		}
		return succ, false
	}

	base := fc.st.clone()
	mark := len(fc.facts)
	g := fc.freshBool()
	for _, f := range xv.okFacts {
		fc.assume(f)
	}
	if want != nil && !isStmt {
		succ = fc.convert(nil, succ, want)
		if succ.t == invalid {
			fc.errorf(diag.ProveRange, e.X.ExprSpan(), "%s gives %s, which is not proven to fit %s", exprString(e.X), hi.Val, want).Expected = want.String()
		}
	}
	outs := []armOut{{fc.endBranch(mark, base, g, false), succ}}

	for _, f := range xv.errFacts {
		fc.assume(f)
	}
	fc.pushScope()
	if e.Binder != nil {
		if hi.Optional {
			fc.errorf(diag.CheckHandle, e.Binder.Span, "an optional has no error to bind")
		} else {
			bv := fc.newVar(e.Binder.Name, hi.Err, false)
			fc.c.def(fc.x.f, e.Binder, bv)
			hi.Binder = bv
		}
	}
	fbWant := want
	if fbWant == nil && !isStmt {
		if _, ok := isInt(hi.Val); !ok {
			fbWant = hi.Val
		}
	}
	fv, fl := fc.arm(e.Expr, fbWant, isStmt)
	if _, isView := hi.Val.(*types.View); isView && !fl && !isStmt {
		fc.errorf(diag.CheckHandle, e.Expr.ExprSpan(), "a row view cannot be replaced by another value; the else branch must leave (fail, return, break or continue)").Expected = "else fail ..."
	}
	fc.popScope()
	outs = append(outs, armOut{fc.endBranch(mark, base, "(not "+g+")", fl), fv})
	// After the branch, so that its calls are resolved (spec 8).
	fc.unseen(e, hi, xv.okFacts, xv.errFacts)
	if isStmt {
		return fc.finishArms(outs, nil, true, e.Span)
	}
	t := want
	if t == nil {
		u, ok := unify(hi.Val, fv.t)
		if !ok {
			fc.errorf(diag.CheckType, e.Expr.ExprSpan(), "the fallback is %s, but %s gives %s", fv.t, exprString(e.X), hi.Val)
			u = invalid
		}
		t = u
	}
	return fc.finishArms(outs, t, false, e.Span)
}
