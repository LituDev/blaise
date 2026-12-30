// `heavy f(args) within: ms` (spec 13.2): a call that a thread runs while its caller
// waits, and what a deadline does to what is known of a function.

package check

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// HasHeavyCalls reports whether p has a `heavy f(...) within: ms`.
func (p *Program) HasHeavyCalls() bool {
	for _, s := range p.Tasks {
		if s.Waits {
			return true
		}
	}
	return false
}

// checkHeavyNet refuses a heavy task that opens or uses sockets of Net. One that only
// hands Net on, to look up a name (std.net.dns), may have it.
func (c *checker) checkHeavyNet() {
	for _, s := range c.prog.Tasks {
		if s.Net == nil {
			continue
		}
		for _, f := range sortedFuncs(reach(s.Fn)) {
			if op := c.prog.deedsOf(f).net; op != "" {
				c.errorf(diag.CheckTask, s.File, *s.Net, "a heavy task uses no sockets, and %s calls %s: a light one does, or hand what you read to a channel", funcLabel(f, s.Fn.Mod), op).Expected = "go light " + funcLabel(s.Fn, s.Fn.Mod) + "(...)"
				break
			}
		}
	}
}

// markUnsteady finds, before any body is checked, the functions that may answer
// differently for the same arguments though they have no effects: those that are
// undecided, themselves or in one they call.
func (c *checker) markUnsteady() {
	callers := map[*Func][]*Func{}
	var direct []*Func
	for _, m := range c.prog.Mods {
		for _, f := range m.written() {
			if c.undecided(f, func(g *Func) { callers[g] = append(callers[g], f) }) {
				direct = append(direct, f)
			}
		}
	}
	for f := range spread(direct, callers) {
		f.unsteady = true
	}
}

// undecided reports whether f itself does what its arguments alone do not decide (spec
// 7.2), and gives runs each function that it runs:
//   - a task, a channel or a select: a deadline, or whether there is room for one more;
//   - a growable list: how much memory the rest of the program holds;
//   - a float: C++ may work out the same sum when it compiles and when it runs, with
//     another NaN, or with one rounding less;
//   - a call of C, which may keep a state.
//
// Nothing has a type yet, so a list or a float is known by what names its type. There is
// none that nothing names: it is a parameter, a result, a literal, a constant or a
// conversion, here or in a function that this one calls.
func (c *checker) undecided(f *Func, runs func(*Func)) (itself bool) {
	x, seen := f.ctx(), map[types.Type]bool{}
	hold := func(t types.Type) {
		eachIn(t, seen, func(u types.Type) {
			itself = itself || isFloat(u) || types.Growable(u) && !types.Lent(u)
		})
	}
	holdNamed := func(o Object) {
		switch o := o.(type) {
		case *TypeObj:
			hold(o.T)
		case *Const:
			hold(o.Type)
		}
	}
	hold(f.Result)
	for _, p := range f.Params {
		hold(p.Type)
	}
	ast.Walk(f.Decl.Body, func(n any) {
		switch n := n.(type) {
		case *ast.GoExpr, *ast.SelectStmt, *ast.FloatLit:
			itself = true
		case *ast.NamedType:
			sized := slices.ContainsFunc(n.Args, func(a ast.TypeArg) bool { return a.Size != nil })
			switch {
			case n.Module != nil:
				o, _ := c.lookupIn(x, n.Module.Name, n.Name.Name)
				holdNamed(o)
			case (n.Name.Name == "List" || n.Name.Name == "Bytes") && !sized:
				itself = true
			default:
				holdNamed(c.lookup(x, n.Name.Name))
			}
		case *ast.Name:
			holdNamed(c.global(x, n))
			itself = itself || n.Name == "chan" || n.Name == "to_f32" || n.Name == "to_f64"
		case *ast.Member:
			holdNamed(c.global(x, n))
		case *ast.Call:
			for _, g := range c.runBy(x, n) {
				runs(g)
				itself = itself || g.Foreign != nil
			}
		}
	})
	return itself
}

// runBy lists the functions that a call runs, as far as it names them: its own and
// those it is given.
func (c *checker) runBy(x ctx, call *ast.Call) []*Func {
	var out []*Func
	add := func(e ast.Expr) {
		if g := c.callbackFunc(x, ast.Unparen(e)); g != nil {
			out = append(out, g)
		}
	}
	add(call.Fn)
	for _, a := range call.Args {
		add(a.Value)
	}
	return out
}

// heavyResult checks what f of `heavy f(...) within: ms` gives, which comes from
// another thread.
func (fc *fnCtx) heavyResult(fn *Func, at ast.Span) {
	switch {
	case fn.Err != nil:
		fc.errorf(diag.CheckType, at, "heavy gives the result of %s or a TaskError, so %s cannot fail itself; it returns %s", fn.Name, fn.Name, &types.Result{Val: fn.Result, Err: fnErr(fn)}).Expected = "a function that returns an optional, or an enum that says what went wrong"
	case types.Lent(fn.Result):
		fc.errorf(diag.CheckType, at, "%s returns %s, which is part of something else; what comes from a thread is whole", fn.Name, fn.Result)
	case holdsTask(fn.Result):
		fc.errorf(diag.CheckTask, at, "%s returns %s, which is lost when the deadline passes; a task is joined by the code that started it", fn.Name, fn.Result)
	}
}
