// What a private function reads and writes, when it does not say (spec 7.3).

package check

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// unsaid is a function with a body and neither `reads` nor `writes`, that no .api.blz
// declares: what it touches is what it names and what the functions it calls touch.
type unsaid struct {
	fn    *Func
	calls []*Func
}

// inferEffects finds the effects of the functions that do not say them, before any body
// is checked, and reports whether it found more than the last time. It reads the text
// alone, so the check of each body still holds the function to what is found here (access).
func (c *checker) inferEffects() bool {
	if c.unsaid == nil {
		c.unsaid = []*unsaid{}
		for _, m := range c.prog.Mods {
			for _, f := range m.written() {
				if !f.Public && !f.saysEffects() {
					f.readBy, f.writtenBy = map[Object]*Func{}, map[Object]*Func{}
					c.unsaid = append(c.unsaid, c.touches(f))
				}
			}
		}
	}
	grew := false
	for more := true; more; grew = grew || more {
		more = false
		for _, u := range c.unsaid {
			for _, g := range u.calls {
				more = u.fn.touch(g.Reads, u.fn.Reads, u.fn.readBy, g) || more
				more = u.fn.touch(g.Writes, u.fn.Writes, u.fn.writtenBy, g) || more
			}
		}
	}
	return grew
}

// touch adds to have, of fn, what its call of g does, and reports whether that is new.
func (fn *Func) touch(does, have map[Object]bool, by map[Object]*Func, g *Func) (more bool) {
	for o := range does {
		if !have[o] {
			have[o], by[o], more = true, g, true
		}
	}
	return more
}

func (fn *Func) saysEffects() bool {
	for _, cl := range fn.Clauses {
		if cl.Kind == ast.ClauseReads || cl.Kind == ast.ClauseWrites {
			return true
		}
	}
	return false
}

// touches gives fn the effects of its own text, and lists the functions it calls. A name
// that fn binds somewhere is taken for that variable everywhere in it.
func (c *checker) touches(fn *Func) *unsaid {
	u, x, own := &unsaid{fn: fn}, fn.ctx(), boundIn(fn.Decl)
	global := func(e ast.Expr) Object {
		if n := rootName(e); n == nil || own[n.Name] {
			return nil
		}
		return c.global(x, ast.Unparen(e))
	}
	called := func(call *ast.Call) *Func {
		g, _ := global(call.Fn).(*Func)
		return g
	}
	reads := func(o Object) {
		if isPlace(o) {
			fn.Reads[o] = true
		}
	}
	writes := func(o Object) {
		if isPlace(o) {
			fn.Reads[o], fn.Writes[o] = true, true
		}
	}
	for _, cl := range fn.Clauses {
		ast.Walk(cl.Expr, func(n any) {
			if n, ok := n.(*ast.Name); ok {
				reads(global(n))
			}
		})
	}
	changedPlaces(fn.Decl.Body, called, func(e ast.Expr) {
		if n := rootName(e); n != nil {
			writes(global(n))
		}
	})
	started := map[*ast.Call]bool{} // by go: what a task does is not done here
	ast.WalkInto(fn.Decl.Body, func(n any) bool {
		switch n := n.(type) {
		case *ast.FnLit:
			return false // a function of its own, which touches nothing
		case *ast.GoExpr:
			started[n.Call] = true
		case *ast.Call:
			if g := called(n); g != nil && !started[n] {
				u.calls = append(u.calls, g)
				for i, p := range g.Params {
					// C calls these before the call returns (withCallbacks).
					if cb, ok := p.Type.(*types.Callback); ok && cb.When == "call" && i < len(n.Args) {
						if f, ok := global(n.Args[i].Value).(*Func); ok {
							u.calls = append(u.calls, f)
						}
					}
				}
			}
		case *ast.Name:
			if so, ok := global(n).(*StateObj); ok {
				reads(so)
			}
		case *ast.RecordLit:
			for _, f := range n.Fields {
				if f.Value == nil && !own[f.Name.Name] {
					reads(c.lookup(x, f.Name.Name))
				}
			}
		case *ast.ForStmt:
			if to, ok := global(n.Iter).(*TableObj); ok {
				reads(to)
				if n.Edit {
					writes(to)
				}
			}
		case *ast.Member:
			if to, ok := global(n.X).(*TableObj); ok && n.Name.Name != "cap" {
				reads(to)
				if tableOps[n.Name.Name].write {
					writes(to)
				}
			}
		}
		return true
	})
	return u
}

// boundIn lists the names that d and what is in it bind.
func boundIn(d *ast.FnDecl) map[string]bool {
	names := map[string]bool{}
	bind := func(ids ...*ast.Ident) {
		for _, id := range ids {
			if id != nil {
				names[id.Name] = true
			}
		}
	}
	for i := range d.Params {
		bind(&d.Params[i].Name)
	}
	ast.WalkInto(d.Body, func(n any) bool {
		switch n := n.(type) {
		case *ast.FnLit:
			return false
		case *ast.LetStmt:
			bind(&n.Name)
		case *ast.VarStmt:
			bind(&n.Name)
		case *ast.ForStmt:
			bind(n.Key, &n.Var)
		case *ast.ParallelStmt:
			bind(&n.Var, n.Binder)
		case *ast.SelectStmt:
			for _, a := range n.Arms {
				bind(a.Binder)
			}
		case *ast.Handled:
			bind(n.Binder)
		case *ast.BindPat:
			bind(&n.Name)
		}
		return true
	})
	return names
}

// changedPlaces calls root with each place that the code n changes by its name: what it
// assigns, passes to change or calls a method on. called is the function a call names.
func changedPlaces(n any, called func(*ast.Call) *Func, root func(ast.Expr)) {
	ast.Walk(n, func(x any) {
		switch x := x.(type) {
		case *ast.AssignStmt:
			root(x.Target)
		case *ast.ParallelStmt:
			for _, a := range x.Args {
				if partChanged(x, a, called) {
					root(a.Value)
				}
			}
		case *ast.Call:
			if fn := called(x); fn != nil {
				ps := fn.allParams()
				for i, a := range x.Args {
					if i >= len(ps) || ps[i].Mode == ast.ModeInout || ps[i].Mode == ast.ModeSet {
						root(a.Value)
					}
				}
				return
			}
			switch f := x.Fn.(type) {
			case *ast.Member:
				if _, ok := listMethods[f.Name.Name]; ok {
					root(f.X)
				} else if f.Name.Name == "read" {
					for _, a := range x.Args {
						root(a.Value) // net.read(c, into: buf)
					}
				}
			case *ast.Name:
				if strings.HasPrefix(f.Name, "write_") && len(x.Args) > 0 {
					root(x.Args[0].Value) // write_be and write_le write their buffer
				}
			}
		}
	})
}

// partChanged reports whether the body of x changes what a part calls a.
func partChanged(x *ast.ParallelStmt, a ast.SplitArg, called func(*ast.Call) *Func) (found bool) {
	changedPlaces(x.Body, called, func(e ast.Expr) {
		n := rootName(e)
		found = found || n != nil && n.Name == x.Var.Name+"."+a.Name
	})
	return found
}

// through names the calls by which fn comes to touch o, after fn itself, as the code in
// mod writes them, when functions that do not say what they touch are among them.
func (fn *Func) through(o Object, write bool, mod *Mod) string {
	names := []string{funcLabel(fn, mod)}
	for g := fn; g != nil; {
		if write {
			g = g.writtenBy[o]
		} else {
			g = g.readBy[o]
		}
		if g != nil {
			names = append(names, funcLabel(g, mod))
		}
	}
	if len(names) == 1 {
		return ""
	}
	return ", through " + strings.Join(names, " -> ") + ","
}
