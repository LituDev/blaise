// What code does, and what it reaches: the two questions behind the rules of
// tasks (spec 13.2, 13.3), of C code in them (13.6) and of the functions given
// to C (14). deedsOf answers the first with one walk of a body, reach, pathTo
// and spread the second over the graph of calls. They are asked once every
// body is checked, when what a call is, is known.

package check

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// deeds is what code does itself, and not in what it calls.
type deeds struct {
	waits bool   // a light task may be put aside in it
	net   string // the first use it makes of a socket, or ""
	// C lists what it has to do with C besides calling it, in the order of
	// the source.
	C []withC
}

// withC is an owned foreign value held, which is released there: a call into
// its library that no call expression shows. Or it is a function given to C.
type withC struct {
	owned *types.Owned
	given *Func
}

// deedsOf is what f does itself; its parameters are values that it holds.
func (p *Program) deedsOf(f *Func) *deeds {
	if d := p.deeds[f]; d != nil {
		return d
	}
	if p.deeds == nil {
		p.deeds = map[*Func]*deeds{}
	}
	var held []types.Type
	for _, q := range f.Params {
		held = append(held, q.Type)
	}
	var body *ast.Block
	if f.Decl != nil {
		body = f.Decl.Body
	}
	d := p.deedsIn(body, held...)
	if f.SocketWait() {
		d.net = "tls.connect"
	}
	p.deeds[f] = d
	return d
}

// deedsIn is what body does, which holds values of the types held.
func (p *Program) deedsIn(body *ast.Block, held ...types.Type) *deeds {
	d := &deeds{}
	seen := map[types.Type]bool{}
	hold := func(t types.Type) {
		eachIn(t, seen, func(u types.Type) {
			if o, ok := u.(*types.Owned); ok {
				d.C = append(d.C, withC{owned: o})
			}
		})
	}
	for _, t := range held {
		hold(t)
	}
	if body == nil {
		return d
	}
	ast.Walk(body, func(n any) {
		if e, ok := n.(ast.Expr); ok {
			hold(p.Info.Types[e])
		}
		switch n := n.(type) {
		case *ast.SelectStmt:
			d.waits = true
		case *ast.GoExpr:
			d.waits = d.waits || n.Within != nil
		case *ast.Call:
			ci := p.Info.Calls[n]
			if ci == nil {
				return
			}
			d.waits = d.waits || ci.mayWait()
			if d.net == "" && strings.HasPrefix(ci.Builtin, "net.") {
				d.net = ci.Builtin
			}
			if ci.Func == nil || ci.Func.Foreign == nil {
				return
			}
			for _, a := range ci.Args {
				if g := p.Info.Callbacks[a]; g != nil {
					d.C = append(d.C, withC{given: g})
				}
			}
		}
	})
	return d
}

// reach is the functions of from and every one they call, directly or not.
func reach(from ...*Func) map[*Func]bool {
	out := map[*Func]bool{}
	var walk func(f *Func)
	walk = func(f *Func) {
		if out[f] {
			return
		}
		out[f] = true
		for g := range f.Callees {
			walk(g)
		}
	}
	for _, f := range from {
		walk(f)
	}
	return out
}

// pathTo is the shortest way by calls from fn to a function that has holds of,
// or nothing when it reaches none.
func pathTo(fn *Func, has func(*Func) bool) []*Func {
	from := map[*Func]*Func{fn: nil}
	for queue := []*Func{fn}; len(queue) > 0; queue = queue[1:] {
		f := queue[0]
		if has(f) {
			var path []*Func
			for ; f != nil; f = from[f] {
				path = append(path, f)
			}
			slices.Reverse(path)
			return path
		}
		for _, g := range sortedFuncs(f.Callees) {
			if _, ok := from[g]; !ok {
				from[g] = f
				queue = append(queue, g)
			}
		}
	}
	return nil
}

// spread is what is in from and all that next leads to from there: the functions that
// call one of them, directly or not, when next has the callers of each.
func spread[K comparable](from []K, next map[K][]K) map[K]bool {
	out := map[K]bool{}
	for stack := slices.Clone(from); len(stack) > 0; {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !out[f] {
			out[f] = true
			stack = append(stack, next[f]...)
		}
	}
	return out
}

// sortedFuncs lists the functions of m by name, for a fixed order of
// diagnostics.
func sortedFuncs(m map[*Func]bool) []*Func { return sortedBy(m, funcLabel, nil) }

// sortedBy lists m by the label each has in mod.
func sortedBy[T comparable](m map[T]bool, label func(T, *Mod) string, mod *Mod) []T {
	return slices.SortedFunc(maps.Keys(m), func(a, b T) int { return cmp.Compare(label(a, mod), label(b, mod)) })
}

// foreignReach lists the foreign libraries fn calls, directly or not. The
// contracts of the standard library are left out: what they bind keeps no
// state of its own, so any thread may call it.
func (c *checker) foreignReach(fn *Func) map[string]bool {
	if out, ok := c.libs[fn]; ok {
		return out
	}
	out := map[string]bool{}
	for f := range reach(fn) {
		if f.Foreign != nil && !f.Mod.Std {
			out[f.Mod.Name] = true
		}
		c.heldLibs(c.prog.deedsOf(f), out)
	}
	c.libs[fn] = out
	return out
}

// heldLibs adds to out the libraries of the owned foreign values that d holds.
func (c *checker) heldLibs(d *deeds, out map[string]bool) {
	for _, w := range d.C {
		if w.owned == nil {
			continue
		}
		if m := c.mods[w.owned.Module]; m == nil || !m.Std {
			out[w.owned.Module] = true
		}
	}
}

// eachIn gives visit t and every type that a value of t holds or leads to, as a channel
// does to what is sent through it, but for those in seen.
func eachIn(t types.Type, seen map[types.Type]bool, visit func(types.Type)) {
	if t == nil || seen[t] {
		return
	}
	seen[t] = true
	visit(t)
	if c, ok := t.(*types.Chan); ok {
		eachIn(c.Elem, seen, visit)
	}
	for _, p := range types.Parts(t) {
		eachIn(p, seen, visit)
	}
}
