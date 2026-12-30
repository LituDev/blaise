package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

func (fc *fnCtx) call(e *ast.Call, want types.Type) val {
	if len(e.Args) > 0 && e.Args[0].Label != nil {
		m, ok := e.Fn.(*ast.Member)
		if !ok || len(e.Args) != 1 || m.Name.Name != "recv" && m.Name.Name != "join" {
			l := e.Args[0].Label
			fc.errorf(diag.CheckArgs, l.Span, "the first argument of a call is positional; only recv and join take a lone within: label").Expected = exprString(e.Args[0].Value)
		}
	}
	switch f := e.Fn.(type) {
	case *ast.Name:
		if fc.scope.find(f.Name) != nil {
			fc.errorf(diag.CheckType, f.Span, "%s is a value, not a function", f.Name)
			return fc.skipArgs(e)
		}
		switch o := fc.c.lookup(fc.x, f.Name).(type) {
		case *Func:
			fc.c.info.Refs[f] = o
			return fc.userCall(e, o, want)
		case *Builtin:
			return fc.builtinCall(e, o.Name, want)
		case *TypeObj:
			fc.errorf(diag.CheckType, f.Span, "%s is a type; build a record with %s { ... }", f.Name, f.Name)
			return fc.skipArgs(e)
		case *Const:
			fc.errorf(diag.CheckType, f.Span, "%s is a constant, not a function", f.Name)
			return fc.skipArgs(e)
		}
		if vo := fc.findVariant(f.Name, want); vo != nil {
			if vo = fc.settle(vo, want, e.Args, e.Span); vo == nil {
				return bad()
			}
			fc.c.info.Refs[f] = vo
			return fc.variantCall(e, vo)
		}
		fc.errorf(diag.CheckUnknown, f.Span, "unknown function %s", f.Name)
		return fc.skipArgs(e)
	case *ast.Member:
		if o := fc.qualified(f); o != nil {
			switch o := o.(type) {
			case *Func:
				fc.c.info.Refs[f] = o
				return fc.userCall(e, o, want)
			case *VariantObj:
				if o = fc.settle(o, want, e.Args, e.Span); o == nil {
					return bad()
				}
				fc.c.info.Refs[f] = o
				return fc.variantCall(e, o)
			case *Builtin:
				switch o.Name {
				case "Env.of":
					return fc.envOf(e)
				case "Clock.fixed":
					return fc.clockFixed(e)
				case "<error>":
					return fc.skipArgs(e)
				}
			}
			fc.errorf(diag.CheckType, f.Span, "%s cannot be called", exprString(f))
			return fc.skipArgs(e)
		}
		return fc.methodCall(e, f, want)
	}
	fc.errorf(diag.CheckType, e.Fn.ExprSpan(), "this cannot be called")
	return fc.skipArgs(e)
}

// skipArgs checks the arguments of a call that could not be resolved, so
// their own errors are still reported.
func (fc *fnCtx) skipArgs(e *ast.Call) val {
	for _, a := range e.Args {
		fc.expr(a.Value, nil)
	}
	return bad()
}

// matchArgs checks argument labels against parameter labels and returns
// the arguments in parameter order. With optional set, later arguments may
// be unlabeled (the standard library).
func (fc *fnCtx) matchArgs(e *ast.Call, what string, labels []string, optional bool) ([]ast.Expr, bool) {
	if len(e.Args) != len(labels) {
		fc.errorf(diag.CheckArgs, e.Span, "%s takes %d arguments, found %d", what, len(labels), len(e.Args)).Expected = what + "(" + strings.Join(labels, ", ") + ")"
		return nil, false
	}
	var out []ast.Expr
	ok := true
	for i, a := range e.Args {
		out = append(out, a.Value)
		if i == 0 {
			if a.Label != nil {
				ok = false // refused in call
			}
			continue
		}
		switch {
		case a.Label != nil:
			if labels[i] != "" && a.Label.Name != labels[i] {
				fc.errorf(diag.CheckArgs, a.Label.Span, "argument %d of %s is labelled %s:", i+1, what, labels[i]).Expected = labels[i] + ":"
				ok = false
			}
		case optional:
		default:
			if n, isName := a.Value.(*ast.Name); !isName || n.Name != labels[i] {
				fc.errorf(diag.CheckArgs, a.Value.ExprSpan(), "argument %d of %s needs the label %s:", i+1, what, labels[i]).Expected = labels[i] + ": " + exprString(a.Value)
				ok = false
			}
		}
	}
	return out, ok
}

// overlaps reports whether a may share storage with one of others, places
// in the same root: it does not when the field paths to them part.
func overlaps(a ast.Expr, others []ast.Expr) bool {
	mine, _ := fieldsTo(a)
	for _, o := range others {
		theirs, _ := fieldsTo(o)
		n := min(len(mine), len(theirs))
		if slices.Equal(mine[:n], theirs[:n]) {
			return true
		}
	}
	return false
}

// fieldsTo lists the names that lead from a root to e, up to the first
// index or slice; whole is false when there is one.
func fieldsTo(e ast.Expr) (names []string, whole bool) {
	switch x := e.(type) {
	case *ast.Paren:
		return fieldsTo(x.X)
	case *ast.Name:
		return nil, true
	case *ast.Member:
		names, whole = fieldsTo(x.X)
		if whole {
			names = append(names, x.Name.Name)
		}
		return names, whole
	case *ast.Index:
		names, _ = fieldsTo(x.X)
	case *ast.Slice:
		names, _ = fieldsTo(x.X)
	}
	return names, false
}

// placeArg is an inout or set argument: argument i, in root.
type placeArg struct {
	root   *Var
	suffix string
	i      int
	path   string // of the whole collection an inout View is of
	view   bool
}

func (fc *fnCtx) userCall(e *ast.Call, fn *Func, want types.Type) val {
	args, ok := fc.userArgs(e, fn)
	if !ok {
		return fc.skipArgs(e)
	}
	if fn.Gen != nil {
		if fn, args = fc.instantiate(e, fn, args, want); fn == nil {
			return bad()
		}
	}
	if fc.fn == fn && fn.Depth == 0 {
		fc.errorf(diag.CheckRecursion, e.Span, "%s calls itself; declare recurses max N else Variant", fn.Name)
	}
	info := &CallInfo{Func: fn, Args: args}
	fc.c.info.Calls[e] = info
	vals := make([]val, len(args))
	changed := map[*Var][]ast.Expr{} // the inout and set arguments in each root
	var places []placeArg
	before := heldPlaces{}
	for i, p := range fn.Params {
		a := args[i]
		switch p.Mode {
		case ast.ModeInout, ast.ModeSet:
			pa := placeArg{i: i}
			if want, ok := p.Type.(*types.Coll); ok && want.Edit {
				pa.view = true
				pa.root, vals[i], pa.suffix, pa.path = fc.edited(a, func(t types.Type) bool {
					ct, ok := t.(*types.Coll)
					ok = ok && ct.Kind != types.KindQueue && types.Alike(ct.Elem, want.Elem)
					if !ok && t != invalid {
						fc.errorf(diag.CheckType, a.ExprSpan(), "an inout View[%s] changes a list or an array of %s where it is, found %s", want.Elem, want.Elem, t)
					}
					return ok
				})
				fc.ran(a)
			} else {
				pa.root, vals[i], pa.suffix = fc.place(a, p.Mode == ast.ModeSet)
				before.hold(fc, i, a, pa.root)
				if t := vals[i].t; pa.root != nil && !types.Alike(t, p.Type) {
					fc.errorf(diag.CheckType, a.ExprSpan(), "an %s argument must have type %s exactly, found %s", modeName(p.Mode), p.Type, t).Expected = p.Type.String()
				}
			}
			if pa.root == nil {
				vals[i] = bad()
				continue
			}
			if overlaps(a, changed[pa.root]) {
				fc.errorf(diag.CheckArgs, a.ExprSpan(), "%s is passed twice; arguments may not overlap when one is %s", pa.root.Name, modeName(p.Mode))
			}
			changed[pa.root] = append(changed[pa.root], a)
			places = append(places, pa)
		default:
			if cb, ok := p.Type.(*types.Callback); ok {
				vals[i] = fc.callbackArg(a, cb)
				continue
			}
			vals[i] = fc.value(a, p.Type)
			if p.Mode == ast.ModeSink {
				fc.moveFrom(a)
			}
		}
	}
	before.readAgain(fc, fn, args, vals)
	eff := fc.withCallbacks(fn, args)
	fc.checkHeld(eff, args, vals, changed, places)
	given := map[string]val{}
	for i, p := range fn.Params {
		given[p.Name] = vals[i]
	}
	env := clauseEnv{fn: fn, now: given, old: given}
	fc.proveRequires(env, e.Span)
	atCall := maps.Clone(fc.st.ver)
	fc.callEffects(fn, eff, e.Span)
	post := clauseEnv{fn: fn, now: maps.Clone(given), old: given, before: atCall}
	fc.changedBy(fn, places, vals, post.now)
	rv := val{t: types.Unit}
	if fn.Result != types.Type(types.Unit) {
		rv = fc.freshPlace(fn.Result)
		if fn.pure() {
			rv.smt = fc.pureApp(fn, vals)
		}
	}
	post.result = &rv
	var facts []string
	for _, en := range fn.Ensures {
		if t, ok := fc.clauseSMT(en, post); ok {
			facts = append(facts, t)
		}
	}
	if fn.Err == nil {
		for _, f := range facts {
			fc.assume(f)
		}
		return rv
	}
	rv.t = &types.Result{Val: fn.Result, Err: fn.Err}
	rv.okFacts = facts
	return rv
}

// changedBy starts the new versions of what a call of fn changed, its arguments at
// places, and puts what each is after it in now.
func (fc *fnCtx) changedBy(fn *Func, places []placeArg, vals []val, now map[string]val) {
	oldLens := map[int]string{}
	for _, pa := range places {
		oldLens[pa.i] = vals[pa.i].len
	}
	for _, pa := range places {
		if pa.suffix == "" {
			delete(fc.st.uninit, pa.root)
		}
		p, v := fn.Params[pa.i], vals[pa.i]
		if !pa.view {
			v = fc.changed(pa.root, pa.suffix, v.in, p.Type)
		} else if raw := fc.write(pa.root, pa.suffix, v.in.contents(), val{}); pa.path != "-" {
			v = fc.symVal(raw+pa.path, v.t)
		} else {
			v = fc.freshVal(p.Type)
			fc.assume(fmt.Sprintf("(= %s %s)", v.len, oldLens[pa.i]))
		}
		now[p.Name] = v
	}
	for _, pa := range places {
		fc.keptLen(fn, pa.i, oldLens[pa.i], now)
	}
}

// checkHeld refuses an argument that something the call changes is a part of.
func (fc *fnCtx) checkHeld(fn *Func, args []ast.Expr, vals []val, changed map[*Var][]ast.Expr, places []placeArg) {
	for i, p := range fn.Params {
		if p.Mode == ast.ModeLet && vals[i].root != nil && overlaps(args[i], changed[vals[i].root]) {
			fc.errorf(diag.CheckArgs, args[i].ExprSpan(), "%s overlaps an inout or set argument", vals[i].root.Name)
		}
		root := vals[i].root
		for _, pa := range places {
			if pa.i == i {
				root = pa.root
			}
		}
		fc.argHeld(fn, p, args[i], root)
	}
}

// argHeld refuses an argument that is part of a state or a table fn itself
// changes: it is passed where it is, so fn would see it change, or change it
// twice over. What fits in a register is passed by value.
func (fc *fnCtx) argHeld(fn *Func, p *Param, a ast.Expr, root *Var) {
	if p.Mode == ast.ModeSink || p.Mode == ast.ModeLet && types.Copyable(p.Type) {
		return
	}
	var held Object
	for so, sv := range fc.stateVars {
		if root == sv {
			held = so
		}
	}
	for e := a; held == nil && e != nil; e = ast.Within(e) {
		if vt, ok := fc.c.info.Types[e].(*types.View); ok {
			if _, named := e.(*ast.Name); named {
				break // checkViews knows how long a view with a name is used
			}
			for o := range fn.Reads {
				if to, ok := o.(*TableObj); ok && to.T == vt.Table {
					held = to
				}
			}
			break
		}
	}
	if held == nil || !fn.Writes[held] && (p.Mode == ast.ModeLet || !fn.Reads[held]) {
		return
	}
	does := "reads"
	if fn.Writes[held] {
		does = "writes"
	}
	d := fc.errorf(diag.CheckArgs, a.ExprSpan(), "%s is part of %s, which %s %s", exprString(a), effectName(held), fn.Name, does)
	if p.Mode == ast.ModeLet {
		d.Expected = "copy(" + exprString(a) + ")"
	}
}

// rootName is the name that the place e starts with: xs in (xs.a)[i].b, or nil.
func rootName(e ast.Expr) *ast.Name {
	n, _ := ast.Root(e).(*ast.Name)
	return n
}

func modeName(m ast.ParamMode) string {
	return [...]string{"let", "inout", "sink", "set"}[m]
}

func (fc *fnCtx) variantCall(e *ast.Call, vo *VariantObj) val {
	v := vo.Enum.Variants[vo.Index]
	if len(v.Payload) == 0 {
		fc.errorf(diag.CheckArgs, e.Span, "%s takes no values; write %s", v.Name, v.Name)
		return fc.skipArgs(e)
	}
	if len(e.Args) != len(v.Payload) {
		fc.errorf(diag.CheckArgs, e.Span, "%s takes %d values, found %d", v.Name, len(v.Payload), len(e.Args))
		return fc.skipArgs(e)
	}
	info := &CallInfo{Variant: vo}
	for i, a := range e.Args {
		if a.Label != nil {
			fc.errorf(diag.CheckArgs, a.Label.Span, "variant values are not labelled")
		}
		fc.value(a.Value, v.Payload[i])
		info.Args = append(info.Args, a.Value)
	}
	fc.c.info.Calls[e] = info
	return val{t: vo.Enum}
}

// keptLen notes, after a call, that an inout collection or text argument
// has the length it had, when the callee changes no length of that
// parameter (keepsLen): its elements may have changed, its length has not,
// so the caller does not have to restate it in an ensures.
func (fc *fnCtx) keptLen(fn *Func, i int, oldLen string, now map[string]val) {
	nv, ok := now[fn.Params[i].Name]
	if !ok || oldLen == "" || nv.len == "" || !fc.c.keepsLen(fn, i) {
		return
	}
	fc.assume(fmt.Sprintf("(= %s %s)", nv.len, oldLen))
}

// keepsLen reports whether fn leaves the length of its inout parameter i as
// it was: its body never pushes, pops or appends to it, assigns it whole,
// or passes it on, other than to the built-in functions that read and write
// integers in it. It is read from the source, so it is conservative: a local
// of the same name counts as the parameter.
func (c *checker) keepsLen(fn *Func, i int) bool {
	if fn.Foreign != nil && writable(fn, fn.Params[i]) {
		return true
	}
	if l, ok := fn.Params[i].Type.(*types.Coll); ok && l.Edit {
		return true // a part of a list, whose length nothing changes
	}
	if ks, ok := c.keeps[fn]; ok {
		return ks[i]
	}
	ks := make([]bool, len(fn.Params))
	if c.keeps == nil {
		c.keeps = map[*Func][]bool{}
	}
	c.keeps[fn] = ks
	if fn.Decl == nil || fn.Decl.Body == nil || fn.Foreign != nil {
		return false
	}
	for j, p := range fn.Params {
		if p.Mode != ast.ModeInout {
			continue
		}
		switch p.Type.(type) {
		case *types.Coll, *types.Text:
		default:
			continue
		}
		ks[j] = c.leavesLen(fn.ctx(), fn.Decl.Body, p.Name)
	}
	return ks[i]
}

func (c *checker) leavesLen(x ctx, body *ast.Block, name string) bool {
	isP := func(e ast.Expr) bool {
		n, ok := ast.Unparen(e).(*ast.Name)
		return ok && n.Name == name
	}
	kept := true
	ast.Walk(body, func(n any) {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if isP(n.Target) {
				kept = false
			}
		case *ast.Call:
			if m, ok := n.Fn.(*ast.Member); ok && isP(m.X) {
				if _, ok := listMethods[m.Name.Name]; ok {
					kept = false
				}
			}
			if f, ok := n.Fn.(*ast.Name); ok {
				// Not by its name alone: a program may have a write_all.
				if b, ok := c.lookup(x, f.Name).(*Builtin); ok && inBuffer[b.Name] {
					return
				}
			}
			for _, a := range n.Args {
				if isP(a.Value) {
					kept = false
				}
			}
		}
	})
	return kept
}

// inBuffer are the functions of the language that read or write an integer in a
// buffer, whose length they leave.
var inBuffer = map[string]bool{"read_be": true, "read_le": true, "write_be": true, "write_le": true}
