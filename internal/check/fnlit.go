// Functions written where they are passed (spec 7.4): `sort_by(xs, before:
// fn(a, b) -> a.n < b.n)`. One is an ordinary function of its module that no
// name reaches. The variables around it that it names are parameters after
// its own, which each function it is passed through takes and hands on: so
// they are read as any argument is, may not overlap one that is changed, and
// nothing is kept once the call returns.

package check

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// madeHere is the function the literal a was last made into, or nil when a is
// a name.
func (fc *fnCtx) madeHere(a ast.Expr) *Func {
	if l, ok := ast.Unparen(a).(*ast.FnLit); ok {
		if fs := fc.c.lits[l]; len(fs) > 0 {
			return fs[len(fs)-1]
		}
	}
	return nil
}

// literal makes a function of l, given for a parameter of type ft of which
// found says what the type parameters are.
func (fc *fnCtx) literal(l *ast.FnLit, ft *types.Func, found map[*types.Record]types.Type) *Func {
	c := fc.c
	if len(l.Params) != len(ft.Params) {
		fc.errorf(diag.CheckGeneric, l.Span, "this function takes %d arguments, and the parameter is %s", len(l.Params), ft)
		return nil
	}
	f := &Func{
		Name: "fn", Mod: fc.x.m, File: fc.x.f, ClauseFile: fc.x.f, bound: fc.x.bound, lit: l, owner: fc.fn,
		Reads: map[Object]bool{}, Writes: map[Object]bool{}, Callees: map[*Func]bool{},
		Decl: &ast.FnDecl{Name: ast.Ident{Name: "fn", Span: l.Span}, Body: l.Body, Span: l.Span},
	}
	if fc.fn != nil {
		f.With, f.nesting = fc.fn.With, fc.fn.nesting
	}
	for i, id := range l.Params {
		if unknown(ft.Params[i], found) {
			fc.errorf(diag.CheckGeneric, id.Span, "nothing in this call says what type %s has", id.Name).Expected = "an argument with a declared type"
			return nil
		}
		t := fc.subst(ft.Params[i], found)
		f.open = f.open || isOpen(t)
		f.Params = append(f.Params, &Param{Name: id.Name, Label: id.Name, Type: t})
		f.Decl.Params = append(f.Decl.Params, ast.Param{Name: id})
	}
	if !fc.capture(f, l) {
		return nil
	}
	if f.Result = fc.resultOf(f, ft.Result, found); f.Result == nil {
		return nil
	}
	if ft.Err != nil {
		if f.Err = fc.errorOf(f, ft.Err, found); f.Err == nil {
			return nil
		}
	}
	f.open = f.open || isOpen(f.Result) || fc.fn != nil && (fc.fn.Gen != nil || fc.fn.open)
	if l.Value != nil {
		var st ast.Stmt = &ast.ReturnStmt{Value: l.Value, Span: l.Value.ExprSpan()}
		if f.Result == types.Type(types.Unit) {
			st = &ast.ExprStmt{X: l.Value, Span: l.Value.ExprSpan()}
		}
		f.Decl.Body = &ast.Block{Stmts: []ast.Stmt{st}, Span: l.Value.ExprSpan()}
	}
	itself := c.undecided(f, func(g *Func) { f.unsteady = f.unsteady || g.unsteady })
	f.unsteady = f.unsteady || itself // as markUnsteady finds of one with a name
	// A call is checked more than once, in a loop or a generic function.
	for _, was := range c.lits[l] {
		if sameSignature(was, f) {
			c.lits[l] = append(slices.DeleteFunc(c.lits[l], func(g *Func) bool { return g == was }), was)
			return was
		}
	}
	c.insts++
	f.Inst = c.insts
	if c.lits == nil {
		c.lits = map[*ast.FnLit][]*Func{}
	}
	c.lits[l] = append(c.lits[l], f)
	if f.open {
		c.openLits = append(c.openLits, f)
	} else {
		c.queue = append(c.queue, f)
	}
	return f
}

func sameSignature(a, b *Func) bool {
	return a.Err == b.Err && types.Identical(a.Result, b.Result) && slices.EqualFunc(a.Params, b.Params, func(p, q *Param) bool {
		return p.Name == q.Name && typeKey(p.Type) == typeKey(q.Type)
	})
}

// capture gives f a parameter for each variable around l that l names.
func (fc *fnCtx) capture(f *Func, l *ast.FnLit) bool {
	ok := true
	seen := map[string]bool{}
	for _, id := range l.Params {
		seen[id.Name] = true
	}
	take := func(name string, span ast.Span) {
		if seen[name] {
			return
		}
		v := fc.scope.find(name)
		if v == nil {
			return
		}
		seen[name] = true
		t := v.Type
		why := ""
		switch u := t.(type) {
		case *types.View:
			why = "a row"
		case *types.Capability:
			why = "a capability"
		case *types.TaskType, *types.Owned:
			why = "something with one owner"
		case *types.Coll:
			if u.Edit {
				read := *u
				read.Edit = false
				t = &read
			}
		}
		if why != "" {
			fc.errorf(diag.CheckGeneric, span, "%s is %s, which a function that is passed cannot use; copy what it needs into a variable", name, why)
			ok = false
			return
		}
		f.open = f.open || isOpen(t)
		f.caps = append(f.caps, name)
		f.Params = append(f.Params, &Param{Name: name, Label: name, Type: t})
	}
	ast.Walk(l, func(x any) {
		switch x := x.(type) {
		case *ast.Name:
			take(x.Name, x.Span)
			if g, isFn := fc.x.bound[x.Name].(*Func); isFn {
				for _, c := range g.caps {
					take(hidden(g, c), x.Span)
				}
			}
		case *ast.RecordLit:
			for _, fi := range x.Fields {
				if fi.Value == nil {
					take(fi.Name.Name, fi.Name.Span)
				}
			}
		}
	})
	return ok
}

// resultOf is what f gives, when it is passed for a function that gives want:
// want itself, or the type of its value when nothing says yet what that is.
func (fc *fnCtx) resultOf(f *Func, want types.Type, found map[*types.Record]types.Type) types.Type {
	if !unknown(want, found) {
		return fc.subst(want, found)
	}
	l := f.lit
	if l.Value == nil {
		fc.errorf(diag.CheckGeneric, l.Span, "nothing in this call says what this function gives").Expected = "a value after ->, or a result with a declared type"
		return nil
	}
	in, done := fc.insideLit(f)
	defer done()
	v := l.Value
	if h, ok := v.(*ast.Handled); ok && h.Kind == ast.HandlePropagate {
		v = h.X // which error the function has is found after what it gives
	}
	var t types.Type
	if v == l.Value {
		t = in.typeOf(v, ast.ModeLet)
	} else if r := in.triedResult(v); r != nil {
		t = r.Val
	}
	if t == nil {
		mark := len(fc.c.diags.Items)
		in.expr(l.Value, nil)
		if len(fc.c.diags.Items) == mark {
			fc.errorf(diag.CheckGeneric, l.Value.ExprSpan(), "nothing in this call says what type this value has").Expected = "a result with a declared type"
		}
	}
	return t
}

// insideLit is the body of f, to try what is in it; done forgets the names it declared.
func (fc *fnCtx) insideLit(f *Func) (in *fnCtx, done func()) {
	in = fc.c.newFnCtx(f.ctx())
	in.fn, in.result = f, types.Unit
	defs := len(fc.c.defs)
	in.params(f)
	return in, func() { fc.c.defs = fc.c.defs[:defs] }
}

// triedResult is the result type of the call e, or nil. It checks e as a
// trial, as typeOf does.
func (fc *fnCtx) triedResult(e ast.Expr) *types.Result {
	var v val
	fc.try(func() { v = fc.expr(e, nil) })
	r, _ := v.t.(*types.Result)
	return r
}

// errorOf is what f fails with, when it is passed for a function that fails
// with want: want itself, or the error its value `x?` passes on.
func (fc *fnCtx) errorOf(f *Func, want types.Type, found map[*types.Record]types.Type) *types.Enum {
	if !unknown(want, found) {
		e, _ := fc.subst(want, found).(*types.Enum)
		return e
	}
	if h, ok := f.lit.Value.(*ast.Handled); ok && h.Kind == ast.HandlePropagate {
		in, done := fc.insideLit(f)
		r := in.triedResult(h.X)
		done()
		if r != nil {
			return r.Err
		}
	}
	fc.errorf(diag.CheckGeneric, f.lit.Span, "nothing in this call says what this function fails with").Expected = "a value that ends in ?, or a function with a name"
	return nil
}
