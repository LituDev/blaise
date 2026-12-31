// Module-level state (spec 10.3).

package check

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// stateVar is the hidden variable standing for a state inside one
// function, so that assignments to its fields go through place.
func (fc *fnCtx) stateVar(so *StateObj) *Var {
	if v, ok := fc.stateVars[so]; ok {
		return v
	}
	fc.stateVars[so] = fc.hiddenVar("state."+so.Name, so.Type)
	return fc.stateVars[so]
}

// hiddenVar is a variable that stands for something of a module. Two modules may each
// have one of this name: the ID tells the symbols apart.
func (fc *fnCtx) hiddenVar(name string, t types.Type) *Var {
	fc.hidden++
	v := &Var{Name: name, Type: t, Mutable: true, ID: -fc.hidden}
	fc.st.ver[v] = fc.nextSym(v)
	return v
}

// initHidden gives every state and table its hidden variables before a body is
// checked, so that each branch of the body knows them.
func (fc *fnCtx) initHidden() {
	for _, m := range fc.c.prog.Mods {
		for _, so := range m.States {
			if so.Type != nil && so.Type != invalid {
				fc.stateVar(so)
			}
		}
		for _, to := range m.Tables {
			fc.tables[to.T] = tableVars{
				rows: fc.hiddenVar("the rows of "+to.T.Name, types.Unit),
				size: fc.hiddenVar("the size of "+to.T.Name, types.NewInt(0, to.T.Cap)),
			}
		}
	}
}

// forgetState makes what is known of a state unknown: a function that may
// write it was called.
func (fc *fnCtx) forgetState(so *StateObj) {
	if so.Type != nil && so.Type != invalid {
		fc.newVersion(fc.stateVar(so))
	}
}

// changedIn lists what a piece of code may change of what is around it: the
// variables, a row of a table among them, the states and the tables. A loop forgets them
// at its head. It is read from the text, before the code is checked; what it passed over,
// turnOf reports: no turn may end with another version of what the head kept.
func (fc *fnCtx) changedIn(n any) []*Var {
	var vars []*Var
	hidden := fc.writesIn(n, func(x *ast.Name) {
		v := fc.scope.find(x.Name)
		if v != nil && (v.Mutable || isRow(v.Type)) && !hasVar(vars, v) {
			vars = append(vars, v)
		}
	})
	return append(hidden, vars...)
}

func isRow(t types.Type) bool {
	_, ok := t.(*types.View)
	return ok
}

// writesIn lists the states and the tables a piece of code may change: those it assigns,
// passes or calls a method on by name, and those written by the functions it calls. It calls named
// with the name at the root of each place that the code changes, of a state or not.
func (fc *fnCtx) writesIn(n any, named func(*ast.Name)) []*Var {
	var out []*Var
	add := func(v *Var) {
		if !hasVar(out, v) {
			out = append(out, v)
		}
	}
	table := func(to *TableObj, op rowOp) {
		if op.stale {
			add(fc.tables[to.T].rows)
		}
		if op.rows {
			add(fc.tables[to.T].size)
		}
	}
	written := func(o Object) {
		switch o := o.(type) {
		case *StateObj:
			if o.Type != nil && o.Type != invalid {
				add(fc.stateVar(o))
			}
		case *TableObj:
			table(o, rowOp{rows: true, stale: true})
		}
	}
	root := func(e ast.Expr) {
		n := rootName(e)
		if n == nil {
			return
		}
		named(n)
		if fc.scope.find(n.Name) == nil {
			written(fc.c.lookup(fc.x, n.Name))
		}
	}
	changedPlaces(n, fc.called, root)
	ast.Walk(n, func(x any) {
		call, ok := x.(*ast.Call)
		if !ok {
			return
		}
		if fn := fc.called(call); fn != nil {
			for o := range fc.calledWith(fn, call).Writes {
				written(o)
			}
		} else if f, ok := call.Fn.(*ast.Member); ok {
			if to := fc.tableNamed(f.X); to != nil {
				table(to, tableOps[f.Name.Name])
			}
		}
	})
	slices.SortFunc(out, byVar)
	return out
}

// stateRef resolves a name to a state of this module, or nil.
func (fc *fnCtx) stateRef(n *ast.Name) *StateObj {
	if fc.scope.find(n.Name) != nil {
		return nil
	}
	so, ok := fc.c.lookup(fc.x, n.Name).(*StateObj)
	if ok {
		fc.c.info.Refs[n] = so
	}
	return so
}

// checkState checks the initial value of a state declaration.
func (c *checker) checkState(so *StateObj) {
	if so.Type == nil || so.Type == invalid {
		return
	}
	fc := c.newFnCtx(ctx{m: so.Mod, f: so.File})
	fc.result = types.Unit
	if so.IsChan() {
		call, ok := so.Decl.Value.(*ast.Call)
		if ok {
			n, isName := call.Fn.(*ast.Name)
			ok = isName && n.Name == "chan" && len(call.Args) == 0
		}
		if !ok {
			c.errorf(diag.CheckType, so.File, so.Decl.Value.ExprSpan(), "a state that is a channel starts as a new one").Expected = "chan()"
		}
		return
	}
	fc.initHidden()
	leaves := false
	ast.WalkInto(so.Decl.Value, func(n any) bool {
		switch n.(type) {
		case *ast.FnLit:
			return false // a function of its own
		case *ast.ReturnStmt, *ast.FailStmt:
			leaves = true
		}
		return true
	})
	if leaves {
		c.errorf(diag.CheckLoop, so.File, so.Decl.Value.ExprSpan(), "the first value of a state is in no function, so there is nothing to leave").Expected = "a value on each way, as of an else"
		return
	}
	fc.value(so.Decl.Value, so.Type)
}

// IsChan reports whether so is a channel: made before the program starts, never
// another one, and like every channel used by any thread. So it is not a state
// that belongs to one task (spec 13.3).
func (s *StateObj) IsChan() bool {
	_, ok := s.Type.(*types.Chan)
	return ok
}

// checkChanStates checks that there are as many channels as the states need, and
// that no function says it writes one: it stays the channel it is.
func (c *checker) checkChanStates() {
	n := int64(0)
	most := c.prog.Proj.Manifest.ChanMax
	if most <= 0 {
		most = ChanMaxDefault
	}
	for _, m := range c.prog.Mods {
		for _, so := range m.States {
			if so.IsChan() {
				if n++; n == most+1 {
					c.errorf(diag.CheckTask, so.File, so.Decl.Name.Span, "the program has more channels than chan_max = %d", most)
				}
			}
		}
		for _, f := range m.Funcs {
			for o := range f.Writes {
				if so, ok := o.(*StateObj); ok && so.IsChan() && f.Decl != nil && f.Foreign == nil {
					c.errorf(diag.CheckDecl, f.File, f.Decl.Name.Span, "%s stays the channel it is; to send and to receive, %s reads it", so.Name, f.Name).Expected = "reads " + so.Name
				}
			}
		}
	}
}
