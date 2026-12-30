// What a call of a generic function says: the types, capacities and functions
// its parameters stand for (generic.go).

package check

import (
	"fmt"
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// boundCall reports whether a call names a function parameter.
func (fc *fnCtx) boundCall(e *ast.Call) bool {
	n, ok := e.Fn.(*ast.Name)
	if !ok {
		return false
	}
	f, ok := fc.x.bound[n.Name].(*Func)
	if ok {
		f.named = true
	}
	return ok
}

// userArgs gives the arguments of a call of fn in the order of its
// parameters, or false when it cannot say which is which.
func (fc *fnCtx) userArgs(e *ast.Call, fn *Func) ([]ast.Expr, bool) {
	if fc.boundCall(e) {
		return fc.boundArgs(e, fn)
	}
	var labels []string
	for _, p := range fn.allParams() {
		labels = append(labels, p.Label)
	}
	args, _ := fc.matchArgs(e, fn.Name, labels, false)
	return args, args != nil || len(e.Args) == 0 && len(labels) == 0
}

// boundArgs gives the arguments of a call of a function parameter, whose
// type names no parameters: they are positional.
func (fc *fnCtx) boundArgs(e *ast.Call, fn *Func) ([]ast.Expr, bool) {
	name := e.Fn.(*ast.Name).Name
	if n := len(fn.Params) - len(fn.caps); len(e.Args) != n {
		fc.errorf(diag.CheckArgs, e.Span, "%s takes %d arguments, found %d", name, n, len(e.Args))
		return nil, false
	}
	var args []ast.Expr
	for i, a := range e.Args {
		if a.Label != nil && i > 0 {
			fc.errorf(diag.CheckArgs, a.Label.Span, "the arguments of %s are not labelled: its type names no parameters", name)
		}
		args = append(args, a.Value)
	}
	for _, c := range fn.caps {
		args = append(args, &ast.Name{Ident: ast.Ident{Name: hidden(fn, c), Span: e.Span}})
	}
	return args, true
}

// hidden is the name of the parameter through which an instance is given the
// variable name of f, a function it is passed: no name in a program starts
// with a capital and is a variable.
func hidden(f *Func, name string) string { return fmt.Sprintf("C%d_%s", f.Inst, name) }

// instantiate finds what the type and function parameters of fn are in a
// call with args, in the order of its parameters: from the arguments, then
// from the type want its result is given for, then from the functions passed.
// It returns the instance to call and the arguments it takes, or nil when it
// reported why there is none.
func (fc *fnCtx) instantiate(e *ast.Call, fn *Func, args []ast.Expr, want types.Type) (*Func, []ast.Expr) {
	g := fn.Gen
	found := map[*types.Record]types.Type{}
	var rest []ast.Expr
	for i, p := range g.Params {
		if _, ok := p.Type.(*types.Func); ok {
			continue
		}
		rest = append(rest, args[i])
		if unknown(p.Type, found) {
			learn(p.Type, fc.typeOf(args[i], p.Mode), found)
		}
	}
	if want != nil && unknown(fn.Result, found) {
		learn(fn.Result, want, found)
	}
	var funcs []*Func
	ok := true
	for i, p := range g.Params {
		ft, isFn := p.Type.(*types.Func)
		if !isFn {
			continue
		}
		f := fc.funcArg(args[i], ft, found)
		if f == nil {
			ok = false
			continue
		}
		for j := range ft.Params {
			learn(ft.Params[j], f.Params[j].Type, found)
		}
		learn(ft.Result, f.Result, found)
		if ft.Err != nil {
			learn(ft.Err, f.Err, found)
		}
		funcs = append(funcs, f)
		for _, c := range f.caps {
			name := c
			if f != fc.madeHere(args[i]) {
				name = hidden(f, c)
			}
			rest = append(rest, &ast.Name{Ident: ast.Ident{Name: name, Span: args[i].ExprSpan()}})
		}
	}
	if g.broken || !ok {
		fc.checkArgs(rest)
		return nil, nil
	}
	with := fc.typesFor(e, fn, rest, found)
	if with == nil {
		return nil, nil
	}
	k := 0
	for i, p := range g.Params {
		ft, isFn := p.Type.(*types.Func)
		if !isFn {
			continue
		}
		if want := fc.subst(ft, found).(*types.Func); !serves(funcs[k], want) {
			fc.errorf(diag.CheckGeneric, args[i].ExprSpan(), "%s takes a %s here; %s is %s", fn.Name, want, funcs[k].Name, funcType(funcs[k]))
			return nil, nil
		}
		k++
	}
	inst := fc.instance(e.Span, fn, with, funcs)
	if inst == nil {
		fc.checkArgs(rest)
	}
	return inst, rest
}

// typesFor lists what the type parameters of fn were found to be, or nil when
// it reported that one is not known or cannot be what it was found to be.
func (fc *fnCtx) typesFor(e *ast.Call, fn *Func, args []ast.Expr, found map[*types.Record]types.Type) []types.Type {
	with := []types.Type{}
	for _, r := range fn.Gen.Types {
		t := found[r]
		if t == nil {
			mark := len(fc.c.diags.Items)
			fc.checkArgs(args)
			if len(fc.c.diags.Items) == mark {
				fc.errorf(diag.CheckGeneric, e.Span, "nothing in this call says what %s of %s is: a literal has no type of its own", r.Name, fn.Name).Expected = "an argument or a result with a declared type"
			}
			return nil
		}
		if why := standsFor(r, t); why != "" {
			fc.errorf(diag.CheckGeneric, e.Span, "%s of %s cannot be %s: %s", r.Name, fn.Name, t, why)
			return nil
		}
		with = append(with, t)
	}
	return with
}

// checkArgs checks the arguments of a call that has no instance, for the
// errors they have themselves.
func (fc *fnCtx) checkArgs(args []ast.Expr) {
	defer func(was int64) { fc.frame = was }(fc.frame) // no call, so nothing is on the stack
	for _, a := range args {
		if _, lit := ast.Unparen(a).(*ast.ArrayLit); !lit {
			fc.expr(a, nil)
		}
	}
}

// typeOf gives the type of an argument before it is checked as one, or nil
// when it has none of its own: a literal, or arithmetic. It checks the
// argument as a trial (invariant.go), which leaves nothing behind.
func (fc *fnCtx) typeOf(a ast.Expr, mode ast.ParamMode) types.Type {
	if _, lit := ast.Unparen(a).(*ast.ArrayLit); lit {
		return nil
	}
	var v val
	fc.try(func() {
		if mode != ast.ModeInout && mode != ast.ModeSet {
			v = fc.inPlace(a, nil)
			return
		}
		if part, ok := ast.Unparen(a).(*ast.Slice); ok {
			a = part.X // of an inout View
		}
		_, v, _ = fc.place(a, mode == ast.ModeSet)
	})
	switch t := v.t.(type) {
	case nil, *types.Capability:
		return nil
	case *types.Int:
		if v.untyped || t.Mode == types.IntPlain && !v.declared {
			return nil
		}
	case types.Basic:
		if t == types.Unit || t == types.Never || t == types.None {
			return nil
		}
	}
	return v.t
}

// funcArg resolves an argument that names a function, as ft takes.
func (fc *fnCtx) funcArg(a ast.Expr, ft *types.Func, found map[*types.Record]types.Type) *Func {
	if l, ok := ast.Unparen(a).(*ast.FnLit); ok {
		return fc.literal(l, ft, found)
	}
	fn := fc.funcNamed(ast.Unparen(a))
	if fn == nil {
		fc.errorf(diag.CheckGeneric, a.ExprSpan(), "a function is expected here, named by itself").Expected = ft.String()
		return nil
	}
	fc.c.info.Refs[ast.Unparen(a)] = fn
	fn.named = true
	if fn.Gen != nil && !slices.ContainsFunc(fn.Gen.Params, func(p *Param) bool { return isFuncType(p.Type) }) && len(fn.Params) == len(ft.Params) {
		if fn = fc.genericArg(a, fn, ft, found); fn == nil {
			return nil
		}
	}
	why := ""
	switch {
	case fn.Gen != nil:
		why = "takes a function itself, and what is passed takes values"
	case fn.Foreign != nil:
		why = "is a foreign function; pass a Blaise function that calls it"
	case fn.Err != nil && ft.Err == nil:
		why = "can fail, which the type of the parameter does not say"
	case fn.Err == nil && ft.Err != nil:
		why = "cannot fail, and the parameter is " + ft.String()
	case len(fn.Reads) > 0 || len(fn.Writes) > 0:
		why = "uses tables or state, which the function it is passed to does not declare"
	case len(fn.Requires) > 0:
		why = "has preconditions, which the function it is passed to does not know of"
	case fn.Depth > 0:
		why = "is recursive, and its depth is an error the parameter does not say"
	case len(fn.Params)-len(fn.caps) != len(ft.Params):
		why = fmt.Sprintf("takes %d arguments, and the parameter is %s", len(fn.Params)-len(fn.caps), ft)
	case slices.ContainsFunc(fn.Params, func(p *Param) bool { return p.Mode != ast.ModeLet }):
		why = "changes or takes an argument; a function that is passed only reads them"
	}
	if why != "" {
		fc.errorf(diag.CheckGeneric, a.ExprSpan(), "%s %s", fn.Name, why)
		return nil
	}
	return fn
}

// genericArg is the instance of the generic function fn that ft takes.
func (fc *fnCtx) genericArg(a ast.Expr, fn *Func, ft *types.Func, found map[*types.Record]types.Type) *Func {
	own := map[*types.Record]types.Type{}
	for i, p := range fn.Params {
		if !unknown(ft.Params[i], found) {
			learn(p.Type, fc.subst(ft.Params[i], found), own)
		}
	}
	if !unknown(ft.Result, found) {
		learn(fn.Result, fc.subst(ft.Result, found), own)
	}
	var with []types.Type
	for _, r := range fn.Gen.Types {
		t := own[r]
		if t == nil {
			fc.errorf(diag.CheckGeneric, a.ExprSpan(), "nothing in this call says what %s of %s is", r.Name, fn.Name).Expected = "an argument with a declared type"
			return nil
		}
		if why := standsFor(r, t); why != "" {
			fc.errorf(diag.CheckGeneric, a.ExprSpan(), "%s of %s cannot be %s: %s", r.Name, fn.Name, t, why)
			return nil
		}
		with = append(with, t)
	}
	if fn.Gen.broken {
		return nil
	}
	return fc.instance(a.ExprSpan(), fn, with, nil)
}
