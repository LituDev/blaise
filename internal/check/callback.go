// Callbacks (spec 14): a foreign function may take a Blaise function, named
// at the call. The function captures nothing, so C may keep the pointer. Its
// contract says when C calls it, and what the function may touch follows from
// that: with nothing said, neither tables nor states. The generated code tests
// what is said at each call from C.

package check

import (
	"maps"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

type callbackUse struct {
	fn   *Func
	cb   *types.Callback
	test *Test
	file *project.SourceFile
	span ast.Span
}

// resolveCallback resolves the signature of `callback Name(...) -> R` and its
// clauses.
func (c *checker) resolveCallback(x ctx, d *ast.CallbackDecl, cb *types.Callback) {
	n := len(d.Params)
	cb.Params, cb.Inout = []types.Type{}, make([]bool, n)
	cb.Exprs, cb.Lens = make([]string, n), make([]string, n)
	cb.When = d.When
	for i, p := range d.Params {
		c.viewOK = p.Mode != ast.ModeSet
		pt := c.resolveType(x, p.Type)
		c.viewOK = false
		if ct, ok := pt.(*types.Coll); ok && ct.Lent && p.Mode == ast.ModeInout {
			v := *ct
			v.Edit = true
			pt = &v
		}
		cb.Params = append(cb.Params, pt)
		c.callbackParam(x, d, i, cb)
	}
	c.callbackParts(x, d, cb)
	cb.Result = types.Unit
	if d.Result != nil {
		cb.Result = c.resolveType(x, d.Result)
		if !scalarC(cb.Result) {
			c.errorf(diag.CheckForeign, x.f, d.Result.TypeSpan(), "a callback returns an integer, Bool, a float or nothing, not %s", cb.Result)
		}
	}
	if DecodeText(d.CType) == "" {
		c.errorf(diag.CheckForeign, x.f, d.CTypeSpan, "the C function pointer type is empty")
	}
}

// callbackParam checks parameter i of a callback: a number, or what C keeps in
// its memory while it calls, a view of numbers, a string or a struct.
func (c *checker) callbackParam(x ctx, d *ast.CallbackDecl, i int, cb *types.Callback) {
	p, pt := d.Params[i], cb.Params[i]
	view, isColl := pt.(*types.Coll)
	isView := isColl && view.Lent && !view.Edit
	cb.Inout[i] = p.Mode == ast.ModeInout && isColl && types.Lent(pt)
	_, isText := pt.(*types.Text)
	switch {
	case p.Mode != ast.ModeLet && !cb.Inout[i]:
		c.errorf(diag.CheckForeign, x.f, p.Name.Span, "a callback parameter is passed with the default convention, or is an inout View")
	case (isView || cb.Inout[i]) && !anyBits(view.Elem):
		c.errorf(diag.CheckForeign, x.f, p.Type.TypeSpan(), "C could put values in %s that are no %s; a callback takes a View of what may have any bits, as U8 and F32", pt, view.Elem)
	case !scalarC(pt) && !isView && !cb.Inout[i] && !isText && cRecord(pt) == nil && pt != types.Type(invalid):
		c.errorf(diag.CheckForeign, x.f, p.Type.TypeSpan(), "a callback takes integers, Bool, floats, a View of numbers, text and C struct records, not %s", pt)
	}
}

// callbackParts checks the clauses that say what each parameter is made of:
// for none, or for all of them.
func (c *checker) callbackParts(x ctx, d *ast.CallbackDecl, cb *types.Callback) {
	for _, part := range d.Parts {
		at := -1
		for i, p := range d.Params {
			if p.Name.Name == part.Param.Name {
				at = i
			}
		}
		if at < 0 {
			c.errorf(diag.CheckForeign, x.f, part.Param.Span, "%s has no parameter %s", d.Name.Name, part.Param.Name)
			continue
		}
		lent := types.Lent(cb.Params[at])
		to, form := &cb.Exprs[at], part.Param.Name
		if part.Part == "len" {
			to = &cb.Lens[at]
		}
		switch text := DecodeText(part.Text); {
		case lent != (part.Part != ""):
			if lent {
				form += ".ptr and " + form + ".len"
			}
			c.errorf(diag.CheckForeign, x.f, part.Span, "%s has type %s; write %s", part.Param.Name, cb.Params[at], form)
		case *to != "":
			c.errorf(diag.CheckForeign, x.f, part.Span, "this is said twice")
		case strings.TrimSpace(text) == "":
			c.errorf(diag.CheckForeign, x.f, part.TextSpan, "the C++ is empty")
		default:
			*to = text
		}
	}
	for i, p := range d.Params {
		lent := types.Lent(cb.Params[i])
		if (len(d.Parts) > 0 || lent) && (cb.Exprs[i] == "" || lent && cb.Lens[i] == "") {
			form := p.Name.Name + ` = "$1"`
			if lent {
				form = p.Name.Name + `.ptr = "$1" and ` + p.Name.Name + `.len = "$2"`
			}
			c.errorf(diag.CheckForeign, x.f, p.Name.Span, "nothing says what %s is made of", p.Name.Name).Expected = form
		}
	}
}

// callbackFunc is the function that a names, or nil.
func (c *checker) callbackFunc(x ctx, a ast.Expr) *Func {
	fn, _ := c.global(x, a).(*Func)
	return fn
}

// global is what a names outside the function it is in, or nil. Variables are not known
// here, so one of the same name is passed over.
func (c *checker) global(x ctx, a ast.Expr) (o Object) {
	switch n := a.(type) {
	case *ast.Name:
		return c.lookup(x, n.Name)
	case *ast.Member:
		if m, ok := n.X.(*ast.Name); ok && x.m.Imports[x.f][m.Name] != nil {
			o, _ = c.lookupIn(x, m.Name, n.Name.Name)
		}
	}
	return o
}

// duringLibrary finds, before any body is checked, the functions given to C to
// be called during any call into their library, and counts what they do to
// every function of it that may call them. So what is known of a state is
// forgotten there, and a view of a table does not outlast it.
func (c *checker) duringLibrary() {
	look := func(x ctx, body any) {
		ast.Walk(body, func(n any) {
			call, ok := n.(*ast.Call)
			if !ok {
				return
			}
			f := c.callbackFunc(x, call.Fn)
			if f == nil || f.Foreign == nil || len(call.Args) != len(f.Params) {
				return
			}
			for i, p := range f.Params {
				cb, isCb := p.Type.(*types.Callback)
				if !isCb || cb.When != "library" {
					continue
				}
				if fn := c.callbackFunc(x, call.Args[i].Value); fn != nil && fn.Foreign == nil {
					c.keepCallback(x, call.Args[i].Value, f.Mod, fn)
				}
			}
		})
	}
	for _, m := range c.prog.Mods {
		for _, f := range m.written() {
			look(f.ctx(), f.Decl.Body)
		}
		for _, t := range m.Tests {
			look(ctx{m: m, f: t.File}, t.Decl.Body)
		}
	}
}

func (c *checker) keepCallback(x ctx, a ast.Expr, lib *Mod, fn *Func) {
	if fn.File.IsTest && len(fn.Reads) > 0 {
		c.errorf(diag.CheckForeign, x.f, a.ExprSpan(), "%s is a test's own and touches a state or a table; every call into %s may call it, the program's too, so it belongs in the program", fn.Name, lib.Name)
		return
	}
	for _, g := range lib.Funcs {
		if g.Decl.Foreign.NoCallbacks {
			continue
		}
		g.Callees[fn] = true
		for o := range fn.Reads {
			g.Reads[o] = true
			if g.Foreign.via == nil {
				g.Foreign.via = map[Object]*Func{}
			}
			if v := g.Foreign.via[o]; v == nil || fn.Name < v.Name {
				g.Foreign.via[o] = fn
			}
		}
		for o := range fn.Writes {
			g.Writes[o] = true
		}
	}
}

// withCallbacks is fn with what the functions do that args give it to call: C
// calls those before the call returns.
func (fc *fnCtx) withCallbacks(fn *Func, args []ast.Expr) *Func {
	if fn.Foreign == nil {
		return fn
	}
	eff := fn
	for i, p := range fn.Params {
		cb, ok := p.Type.(*types.Callback)
		if !ok || cb.When != "call" || i >= len(args) {
			continue
		}
		f := fc.c.callbackFunc(fc.x, args[i])
		if f == nil || len(f.Reads) == 0 {
			continue
		}
		if eff == fn {
			both := *fn
			both.Reads, both.Writes = maps.Clone(fn.Reads), maps.Clone(fn.Writes)
			eff = &both
		}
		maps.Copy(eff.Reads, f.Reads)
		maps.Copy(eff.Writes, f.Writes)
	}
	return eff
}

// calledWith is withCallbacks for a call that is not checked yet.
func (fc *fnCtx) calledWith(fn *Func, call *ast.Call) *Func {
	if fn.Foreign == nil || len(call.Args) != len(fn.Params) {
		return fn
	}
	args := make([]ast.Expr, len(call.Args))
	for i, a := range call.Args {
		args[i] = a.Value
	}
	return fc.withCallbacks(fn, args)
}

// funcNamed is the function that a names, or nil.
func (fc *fnCtx) funcNamed(a ast.Expr) (fn *Func) {
	switch n := a.(type) {
	case *ast.Name:
		if fc.scope.find(n.Name) == nil {
			fn, _ = fc.c.lookup(fc.x, n.Name).(*Func)
		}
	case *ast.Member:
		fn, _ = fc.qualified(n).(*Func)
	}
	return fn
}

// callbackArg checks a function named as the argument of a callback
// parameter.
func (fc *fnCtx) callbackArg(a ast.Expr, cb *types.Callback) val {
	fn := fc.funcNamed(a)
	if fn == nil {
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "a callback is a function named by itself, such as `on_item`")
		fc.expr(a, nil)
		return bad()
	}
	fc.c.info.Refs[a] = fn
	fc.c.info.Callbacks[a] = fn
	fc.c.info.Types[a] = cb
	if fc.fn != nil {
		fc.fn.Callees[fn] = true // C may call it during this call: count its stack
	}
	if fc.test != nil {
		fc.test.Callees[fn] = true
	}
	ok := len(fn.Params) == len(cb.Params) && types.Identical(fn.Result, cb.Result)
	for i := 0; ok && i < len(fn.Params); i++ {
		want := ast.ModeLet
		if cb.Inout[i] {
			want = ast.ModeInout
		}
		ok = fn.Params[i].Mode == want && types.Identical(fn.Params[i].Type, cb.Params[i])
	}
	switch {
	case fn.Gen != nil || fn.open:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s is generic; a callback is one function", fn.Name)
	case !ok:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s does not have the signature of callback %s", fn.Name, cb)
	case fn.Foreign != nil:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s is a foreign function; a callback is a Blaise function", fn.Name)
	case fn.Err != nil:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s can fail; an error cannot cross C, so a callback has no `or E`", fn.Name)
	case (len(fn.Reads) > 0 || len(fn.Writes) > 0) && cb.When == "":
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s uses tables or state, and %s does not say when C calls it: with `during call`, `during library` or `on thread` in the contract it may", fn.Name, cb)
	case len(fn.Requires) > 0:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s has preconditions, which C cannot be held to; check the arguments in its body", fn.Name)
	case fn.Depth > 0:
		fc.errorf(diag.CheckForeign, a.ExprSpan(), "%s is recursive; a callback must have a bounded stack", fn.Name)
	default:
		if cb.When == "thread" && !slices.Contains(fc.c.prog.ThreadCalls, fn) {
			fc.c.prog.ThreadCalls = append(fc.c.prog.ThreadCalls, fn)
		}
		fc.c.callbacks = append(fc.c.callbacks, callbackUse{fn: fn, cb: cb, file: fc.x.f, span: a.ExprSpan(), test: fc.test})
	}
	return val{t: cb}
}

// checkCallbacks holds each function given to C to what its contract says of it.
//
// One that C calls during a call may call foreign code, as any function may:
// that it is not called again from there is a matter of the graph of calls,
// where the library's functions lead to it (checkRecursion). One called at any
// time, or on a thread of C's, may not: no contract says what a library does
// when it is called from there.
func (c *checker) checkCallbacks() {
	reported := map[*Func]bool{}
	for _, u := range c.callbacks {
		if reported[u.fn] || u.cb.When == "call" || u.cb.When == "library" {
			continue
		}
		reported[u.fn] = true
		if len(c.foreignReach(u.fn)) > 0 {
			what := "releases a value of a foreign library"
			for _, g := range sortedFuncs(reach(u.fn)) {
				if g.Foreign != nil && !g.Mod.Std {
					what = "calls foreign function " + g.Mod.Name + "." + g.Name
					break
				}
			}
			c.errorf(diag.CheckForeign, u.file, u.span, "%s %s; a callback cannot call foreign code, unless C calls it `during call` or `during library`", u.fn.Name, what)
		}
		if u.cb.When == "thread" {
			c.checkThreadCallback(u)
		}
	}
}

// checkThreadCallback holds a function that C calls on a thread of its own to
// what a task is held to: the tables and states it touches are reached by no
// other code. C calls it once at a time, which the generated code tests, so it
// may be given to C more than once.
func (c *checker) checkThreadCallback(u callbackUse) {
	t := &taskInfo{t: u.fn, mod: u.fn.Mod, tree: reach(u.fn), touch: map[Object]bool{}}
	t.first = &TaskStart{Fn: u.fn, File: u.file, Span: u.span, Test: u.test}
	for o := range u.fn.Reads {
		if so, ok := o.(*StateObj); !ok || !so.IsChan() {
			t.touch[o] = true
		}
	}
	c.checkTaskObjsOwn(t, c.taskFuncs(c.liveFuncs()))
	for _, o := range c.callbacks {
		if o.test != nil {
			at := *t.first
			at.Test = o.test
			if o.fn == u.fn {
				c.checkTaskTest(t, &at)
			}
		}
	}
}

// Threaded reports whether other threads than its own run code of p, or
// channels are kept for them.
func (p *Program) Threaded() bool {
	return len(p.Tasks) > 0 || p.Groups || len(p.ThreadCalls) > 0 || p.HasChanState()
}

// HasChanState reports whether p has a state that is a channel.
func (p *Program) HasChanState() bool {
	for _, m := range p.Mods {
		for _, so := range m.States {
			if so.IsChan() {
				return true
			}
		}
	}
	return false
}
