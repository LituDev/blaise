package check

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// clauseEnv gives the meaning of the names in a requires or ensures clause.
type clauseEnv struct {
	fn     *Func
	now    map[string]val // parameter values
	old    map[string]val // parameter values on entry
	result *val
	report bool
	// before has the versions of the tables where old is; without it old is now.
	before map[*Var]string
	// cpp, when set, also translates the clause to C++ (runtimeEnsures).
	cpp *cppCtx
}

// ownEnv is the environment of the function being checked; report makes
// clauses that cannot be translated a diagnostic.
func (fc *fnCtx) ownEnv(result *val, report bool) clauseEnv {
	env := clauseEnv{fn: fc.fn, now: map[string]val{}, old: map[string]val{}, result: result, report: report, before: fc.entry}
	for _, p := range fc.fn.Params {
		env.now[p.Name] = fc.varVal(p.Var)
		o := fc.symVal(fc.entry[p.Var], p.Type)
		env.old[p.Name] = o
	}
	return env
}

// validateEnsures reports, once per function, the ensures clauses that
// cannot be translated; proveEnsures then skips them silently.
func (fc *fnCtx) validateEnsures() {
	var result *val
	if fc.fn.Result != types.Type(types.Unit) {
		r := fc.freshPlace(fc.fn.Result)
		result = &r
	}
	for _, e := range fc.fn.Ensures {
		if _, ok := fc.clauseSMT(e, fc.ownEnv(result, true)); !ok {
			if fc.untranslatable == nil {
				fc.untranslatable = map[ast.Expr]bool{}
			}
			fc.untranslatable[e] = true
		}
	}
}

// proveEnsures proves every ensures clause at a return.
//
// The returned value is first bound to a fresh symbolic result, as a let
// binds it, so every part a clause can name exists: what the value does
// not say (the presence of an optional a built-in returned, say) is
// unknown, and a clause that relies on it is not proven. A clause that
// still cannot be translated is not proven either: skipping it would
// accept a false promise.
func (fc *fnCtx) proveEnsures(result *val, sp ast.Span) {
	if fc.fn == nil {
		return
	}
	if result != nil && len(fc.fn.Ensures) > 0 {
		r := *result
		r.t = fc.fn.Result
		r = fc.bound(r)
		result = &r
	}
	for _, e := range fc.fn.Ensures {
		if fc.untranslatable[e] {
			continue // already reported
		}
		t, ok := fc.clauseSMT(e, fc.ownEnv(result, false))
		if !ok {
			t = "false"
		}
		fc.prove(t, diag.ProveEnsures, sp, "postcondition not proven at this return", exprString(e))
	}
}

// proveRequires proves the preconditions of env.fn at a call of it. An argument
// may lack a term for what a clause names, the elements of a literal, say. Such a
// clause is then asked of the arguments as let would bind them, where what is
// not known of a value is unknown, and not left out.
func (fc *fnCtx) proveRequires(env clauseEnv, sp ast.Span) {
	for _, r := range env.fn.Requires {
		t, ok := fc.clauseSMT(r, env)
		if !ok {
			bound := env
			bound.now = map[string]val{}
			for _, p := range env.fn.Params {
				v := env.now[p.Name]
				if v.t == invalid {
					return // reported
				}
				bound.now[p.Name] = fc.bound(v)
			}
			bound.old = bound.now
			if t, ok = fc.clauseSMT(r, bound); !ok {
				t = "false"
			}
		}
		fc.prove(t, diag.ProveRequires, sp, fmt.Sprintf("precondition of %s not proven", env.fn.Name), exprString(r))
	}
}

// bound is v as a variable would hold it: a value with a name, every part of which
// has a term, equal to v as far as v is known.
func (fc *fnCtx) bound(v val) val {
	b := fc.freshPlace(v.t)
	for _, f := range fc.equate(b.path, v.t, v) {
		fc.assume(f)
	}
	return b
}

// clauseSMT translates a clause to an SMT term. Clauses are limited to
// integer and Bool arithmetic over parameters, constants, result and old().
func (fc *fnCtx) clauseSMT(e ast.Expr, env clauseEnv) (string, bool) {
	r, ok := fc.clauseVal(e, env, false)
	if !ok {
		return "", false
	}
	if r.smt == "" {
		if env.report {
			fc.c.errorf(diag.CheckType, env.fn.File, e.ExprSpan(), "a clause must be a Bool expression")
		}
		return "", false
	}
	return r.smt, true
}

func (fc *fnCtx) clauseVal(e ast.Expr, env clauseEnv, inOld bool) (val, bool) {
	bad := func(msg string) (val, bool) {
		if env.report {
			fc.c.errorf(diag.CheckUnsupported, env.fn.File, e.ExprSpan(), "%s", msg)
		}
		return val{}, false
	}
	switch x := e.(type) {
	case *ast.Paren:
		return fc.clauseVal(x.X, env, inOld)
	case *ast.IntLit:
		n, _ := ParseInt(x.Text)
		return val{t: types.RangeOf(n, n), smt: smtInt(n), cpp: env.cpp.intLit(n)}, true
	case *ast.FloatLit:
		return val{t: types.F64, smt: fpLit(x, types.F64)}, true
	case *ast.BoolLit:
		return val{t: types.Bool, smt: fmt.Sprint(x.Value), cpp: env.cpp.boolLit(x.Value)}, true
	case *ast.NoneLit:
		return val{t: types.None, some: "false"}, true
	case *ast.ResultRef:
		if env.result == nil {
			return bad("result is only available in an ensures clause")
		}
		r := *env.result
		if inOld {
			r.cpp = nil
		}
		return r, true
	case *ast.OldExpr:
		v, ok := fc.clauseVal(x.X, env, true)
		if ok && !inOld {
			v.cpp = env.cpp.snapshot(v.cpp)
		}
		return v, ok
	case *ast.Name:
		m := env.now
		if inOld {
			m = env.old
		}
		if v, ok := m[x.Name]; ok {
			return v, true
		}
		if k, ok := fc.c.lookup(env.fn.ctx(), x.Name).(*Const); ok && k.Int != nil {
			return val{t: k.Type, smt: smtInt(k.Int), cpp: env.cpp.intLit(k.Int)}, true
		}
		if k, ok := fc.c.lookup(env.fn.ctx(), x.Name).(*Const); ok && isFloat(k.Type) {
			return val{t: k.Type, smt: fc.constVal(k).smt}, true
		}
		return bad(fmt.Sprintf("%s cannot be used in a clause", x.Name))
	case *ast.Member:
		return fc.clauseMember(x, env, inOld, bad)
	case *ast.Index:
		base, ok1 := fc.clauseVal(x.X, env, inOld)
		idx, ok2 := fc.clauseVal(x.Idx, env, inOld)
		if !ok1 || !ok2 {
			return val{}, false
		}
		ct, ok := base.t.(*types.Coll)
		if !ok || base.elems == "" || idx.smt == "" {
			return bad("only collections of integers, Bool and row IDs can be indexed in a clause")
		}
		return val{t: ct.Elem, smt: fmt.Sprintf("(select %s %s)", base.elems, idx.smt)}, true
	case *ast.Call:
		return fc.clauseCall(x, env, inOld, bad)
	case *ast.Handled:
		if x.Kind != ast.HandleElse || x.Binder != nil {
			return bad("only `optional else value` can be used in a clause")
		}
		o, ok1 := fc.clauseVal(x.X, env, inOld)
		d, ok2 := fc.clauseVal(x.Expr, env, inOld)
		if !ok1 || !ok2 {
			return val{}, false
		}
		if o.some == "" || o.smt == "" || d.smt == "" {
			return bad("`else` in a clause applies to an optional integer, Bool or row ID")
		}
		return val{t: d.t, smt: fmt.Sprintf("(ite %s %s %s)", o.some, o.smt, d.smt)}, true
	case *ast.Unary:
		return fc.clauseUnary(x, env, inOld, bad)
	case *ast.Binary:
		return fc.clauseBinary(x, env, inOld, bad)
	}
	return bad("this expression cannot be used in a clause yet")
}

func (fc *fnCtx) clauseUnary(x *ast.Unary, env clauseEnv, inOld bool, bad func(string) (val, bool)) (val, bool) {
	v, ok := fc.clauseVal(x.X, env, inOld)
	if !ok {
		return v, false
	}
	if isFloat(v.t) {
		if x.Op.String() == "-" && v.smt != "" {
			return val{t: v.t, smt: "(fp.neg " + v.smt + ")"}, true
		}
		return bad("of a float a clause takes comparisons, -, abs, min and max")
	}
	if v.smt == "" {
		return bad("clauses are limited to integer and Bool arithmetic")
	}
	switch x.Op.String() {
	case "!":
		return val{t: types.Bool, smt: "(not " + v.smt + ")", cpp: v.cpp.unary("!")}, true
	case "-":
		return val{t: types.Named("I64"), smt: "(- " + v.smt + ")", cpp: v.cpp.unary("-")}, true
	}
	return bad(x.Op.String() + " cannot be used in a clause yet")
}

func (fc *fnCtx) clauseBinary(x *ast.Binary, env clauseEnv, inOld bool, bad func(string) (val, bool)) (val, bool) {
	a, ok1 := fc.clauseVal(x.X, env, inOld)
	b, ok2 := fc.clauseVal(x.Y, env, inOld)
	if !ok1 || !ok2 {
		return val{}, false // already reported
	}
	op := x.Op.String()
	if isFloat(a.t) || isFloat(b.t) {
		vs := []val{a, b}
		if !sameFloats(vs, x.X, x.Y) {
			return bad("a float is compared with a float of its own type")
		}
		if s := fpCompare(op, vs[0].smt, vs[1].smt); s != "" {
			return val{t: types.Bool, smt: s}, true
		}
		return bad("of a float a clause takes comparisons, -, abs, min and max")
	}
	if op == "==" || op == "!=" {
		if s := noneTest(a, b); s != "" {
			if op == "!=" {
				s = "(not " + s + ")"
			}
			return val{t: types.Bool, smt: s}, true
		}
	}
	if a.smt == "" || b.smt == "" {
		return bad("clauses are limited to integer and Bool arithmetic")
	}
	if isOptional(a.t) || isOptional(b.t) {
		return bad("an optional can only be compared with none here; write (x else default)")
	}
	r := val{t: types.Bool, smt: opTerm(op, a.smt, b.smt), cpp: binaryCpp(op, a.cpp, b.cpp)}
	switch op {
	case "+", "-", "*":
		r.t = types.Named("I64")
	case "/", "%":
		// By a constant above 0, which cannot divide by zero and is linear.
		if n, ok := ParseInt(b.smt); !ok || n.Sign() <= 0 {
			return bad(op + " in a clause takes a constant above 0 on its right")
		}
		r.t = types.Named("I64")
	}
	if r.smt == "" {
		return bad(op + " cannot be used in a clause yet")
	}
	return r, true
}

func (fc *fnCtx) clauseMember(x *ast.Member, env clauseEnv, inOld bool, bad func(string) (val, bool)) (val, bool) {
	if n, ok := x.X.(*ast.Name); ok && env.now[n.Name].t == nil {
		if to, ok := fc.c.lookup(env.fn.ctx(), n.Name).(*TableObj); ok {
			if !env.fn.Reads[to] {
				return bad(fmt.Sprintf("%s is named in a clause, so it must be in the reads or writes clause", n.Name))
			}
			if x.Name.Name != "len" || env.cpp != nil {
				return bad("only the len of a table can be used in a clause")
			}
			size := fc.tables[to.T].size
			if inOld && env.before != nil {
				return fc.symVal(env.before[size], size.Type), true
			}
			return fc.varVal(size), true
		}
	}
	base, ok := fc.clauseVal(x.X, env, inOld)
	if !ok {
		return val{}, false
	}
	if o, ok := base.t.(*types.Optional); ok {
		// What the optional holds. Nothing is known of it when it is none, so
		// a clause that does not say `x == none ||` first is not proven.
		base.t, base.some, base.cpp = o.Elem, "", nil
	}
	if x.Name.Name == "len" && base.len != "" {
		return val{t: types.NewInt(0, capOf(base.t)), smt: base.len, cpp: base.cpp.length()}, true
	}
	if r, ok := base.t.(*types.Record); ok && (base.path != "" || base.fields != nil || base.in != nil) {
		if ft, ok := r.Field(x.Name.Name); ok {
			v := fc.field(base, x.Name.Name, ft)
			v.cpp = nil // not tested at run time
			return v, true
		}
	}
	return bad("this member cannot be used in a clause")
}

// clauseCall translates min, max, abs, live and calls to pure functions.
func (fc *fnCtx) clauseCall(x *ast.Call, env clauseEnv, inOld bool, bad func(string) (val, bool)) (val, bool) {
	n, ok := x.Fn.(*ast.Name)
	if !ok {
		return bad("only min, max, abs, live and pure functions can be called in a clause")
	}
	var args []val
	for _, a := range x.Args {
		v, ok := fc.clauseVal(a.Value, env, inOld)
		if !ok {
			return val{}, false
		}
		args = append(args, v)
	}
	need := func(k int) bool {
		if len(args) != k {
			return false
		}
		for _, a := range args {
			if a.smt == "" {
				return false
			}
		}
		return true
	}
	o := fc.c.lookup(env.fn.ctx(), n.Name)
	if f, ok := o.(*Func); ok {
		if !f.pure() || len(args) != len(f.Params) || !need(len(args)) {
			return bad(f.Name + " cannot be called in a clause: only pure functions of integers and Bool can")
		}
		return val{t: f.Result, smt: fc.pureApp(f, args)}, true
	}
	if anyFloat(args...) {
		var es []ast.Expr
		for _, a := range x.Args {
			es = append(es, a.Value)
		}
		if !sameFloats(args, es...) {
			return bad(n.Name + " takes floats of one type")
		}
		switch n.Name {
		case "min", "max", "abs":
			if s := fpCall(n.Name, args); s != "" {
				return val{t: args[0].t, smt: s}, true
			}
		}
		return bad("of a float a clause takes comparisons, -, abs, min and max")
	}
	switch n.Name {
	case "min", "max":
		if !need(2) {
			return bad(n.Name + "(a, b) takes two integers")
		}
		op := "<="
		if n.Name == "max" {
			op = ">="
		}
		return val{t: types.Named("I64"), smt: fmt.Sprintf("(ite (%s %s %s) %s %s)", op, args[0].smt, args[1].smt, args[0].smt, args[1].smt),
			cpp: callCpp(n.Name, args[0].cpp, args[1].cpp)}, true
	case "abs":
		if !need(1) {
			return bad("abs(x) takes one integer")
		}
		return val{t: types.Named("I64"), smt: fmt.Sprintf("(abs %s)", args[0].smt), cpp: callCpp("abs", args[0].cpp)}, true
	case "live":
		if inOld {
			return bad("live cannot be used inside old()")
		}
		if len(args) != 1 || args[0].smt == "" {
			return bad("live(id) takes one row ID")
		}
		id, ok := args[0].t.(*types.RowId)
		if !ok {
			return bad("live(id) takes a row ID")
		}
		return val{t: types.Bool, smt: fc.liveFactOrFalse(id.Table, args[0].smt)}, true
	}
	return bad("only min, max, abs, live and pure functions can be called in a clause")
}

// sameFloats gives the literals among vs, the values of es, the float type of the
// others, and reports whether all then have one.
func sameFloats(vs []val, es ...ast.Expr) bool {
	var t types.Type
	for i, e := range es {
		if !isFloatLit(e) && isFloat(vs[i].t) {
			t = vs[i].t
		}
	}
	if t == nil {
		t = types.F64
	}
	for i, e := range es {
		if isFloatLit(e) {
			vs[i] = val{t: t, smt: fpLit(e, t)}
		}
		if vs[i].t != t || vs[i].smt == "" {
			return false
		}
	}
	return true
}

func capOf(t types.Type) int64 {
	switch u := t.(type) {
	case *types.Coll:
		return u.Cap
	case *types.Text:
		return u.Max
	}
	return 0
}

// exprString renders an expression for a diagnostic.
func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.IntLit:
		return x.Text
	case *ast.FloatLit:
		return x.Text
	case *ast.BoolLit:
		return fmt.Sprint(x.Value)
	case *ast.TextLit:
		return x.Text
	case *ast.Name:
		return x.Name
	case *ast.NoneLit:
		return "none"
	case *ast.SomeExpr:
		return "some(" + exprString(x.X) + ")"
	case *ast.Handled:
		if x.Kind == ast.HandleElse && x.Expr != nil {
			return exprString(x.X) + " else " + exprString(x.Expr)
		}
		return exprString(x.X) + " else …"
	case *ast.ResultRef:
		return "result"
	case *ast.Paren:
		return "(" + exprString(x.X) + ")"
	case *ast.OldExpr:
		return "old(" + exprString(x.X) + ")"
	case *ast.Member:
		return exprString(x.X) + "." + x.Name.Name
	case *ast.Unary:
		return x.Op.String() + exprString(x.X)
	case *ast.Binary:
		return exprString(x.X) + " " + x.Op.String() + " " + exprString(x.Y)
	case *ast.Index:
		return exprString(x.X) + "[" + exprString(x.Idx) + "]"
	case *ast.Call:
		s := exprString(x.Fn) + "("
		for i, a := range x.Args {
			if i > 0 {
				s += ", "
			}
			if a.Label != nil {
				s += a.Label.Name + ": "
			}
			s += exprString(a.Value)
		}
		return s + ")"
	case *ast.GoExpr:
		if x.Within != nil {
			return "heavy " + exprString(x.Call) + " within: " + exprString(x.Within)
		}
		s := "go " + x.Kind.String() + " " + exprString(x.Call)
		if x.In != nil {
			s += " in " + exprString(x.In)
		}
		return s
	}
	return "…"
}

func isOptional(t types.Type) bool {
	_, ok := t.(*types.Optional)
	return ok
}

// pure reports whether f can be named in a clause: it has no effects, no
// capability, cannot fail, and maps integers and Bool to an integer or
// Bool. Its calls are then the same uninterpreted function in clauses and
// in bodies, so the solver knows equal arguments give equal results.
func (f *Func) pure() bool {
	if f.Foreign != nil || f.unsteady || f.Gen != nil || len(f.Reads) > 0 || len(f.Writes) > 0 || f.Err != nil || scalarSort(f.Result) == "" {
		return false
	}
	for _, p := range f.Params {
		if p.Mode != ast.ModeLet || scalarSort(p.Type) == "" {
			return false
		}
	}
	return true
}

// pureApp is the SMT term of the pure function f applied to args.
func (fc *fnCtx) pureApp(f *Func, args []val) string {
	for _, a := range args {
		if a.smt == "" {
			// What is wrong with it has been said.
			return fc.freshVal(f.Result).smt
		}
	}
	name := q("fn:" + f.symbol())
	if !fc.declared[name] {
		fc.declared[name] = true
		var sorts []string
		for _, p := range f.Params {
			sorts = append(sorts, scalarSort(p.Type))
		}
		fc.decls = append(fc.decls, fmt.Sprintf("(declare-fun %s (%s) %s)", name, strings.Join(sorts, " "), scalarSort(f.Result)))
	}
	parts := []string{name}
	for _, a := range args {
		parts = append(parts, a.smt)
	}
	app := "(" + strings.Join(parts, " ") + ")"
	if len(args) == 0 {
		app = name
	}
	if it, ok := f.Result.(*types.Int); ok {
		fc.assume(fmt.Sprintf("(<= %s %s %s)", smtInt(it.Lo), app, smtInt(it.Hi)))
	}
	return app
}

// ExprString is the source form of a clause, for messages.
func ExprString(e ast.Expr) string { return exprString(e) }
