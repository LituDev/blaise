// The functions that a light task may wait in. The emitter makes a second
// version of each, which can be put aside at a wait (internal/emit/light.go).

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
)

// HasLight reports whether the program starts a light task.
func (p *Program) HasLight() bool { return len(p.lightStarts()) > 0 }

// lightStarts are the starts of light tasks.
func (p *Program) lightStarts() []*TaskStart {
	var out []*TaskStart
	for _, s := range p.Tasks {
		if s.Kind == ast.GoLight {
			out = append(out, s)
		}
	}
	return out
}

// mayWait reports whether a task may be put aside at the call.
func (ci *CallInfo) mayWait() bool {
	return ci.does(waits) || ci.Func.SocketWait() || ci.Func.Sleeps()
}

// Sleeps reports whether f is what std.time.sleep calls: a light task is put aside
// at it.
func (f *Func) Sleeps() bool {
	return f != nil && f.Foreign != nil && f.Mod.IsStd("ctime") && f.Name == "sleep"
}

// SocketWait reports whether f is the function of a contract that waits for a socket,
// with a deadline: tls.connect of std. The runtime has it in parts, so that a light task
// can be put aside at it.
func (f *Func) SocketWait() bool {
	return f != nil && f.Foreign != nil && f.Mod.IsStd("std.crypto.tls") && f.Name == "connect"
}

// lightWaits is the set of the functions that wait, themselves or in one they
// call, of those that light tasks reach.
func (p *Program) lightWaits() map[*Func]bool {
	var starts, waiting []*Func
	for _, s := range p.lightStarts() {
		starts = append(starts, s.Fn)
	}
	callers := map[*Func][]*Func{}
	for f := range reach(starts...) {
		if f.Foreign == nil && p.deedsOf(f).waits {
			waiting = append(waiting, f)
		}
		for g := range f.Callees {
			callers[g] = append(callers[g], f)
		}
	}
	return spread(waiting, callers)
}

// LightFuncs lists the functions that get a frame, each after those it calls,
// whose frames are in its own: the ones light tasks start, and the ones that
// wait, which are the set.
func (p *Program) LightFuncs() (order []*Func, waits map[*Func]bool) {
	waits = p.lightWaits()
	seen := map[*Func]bool{}
	var visit func(f *Func)
	visit = func(f *Func) {
		if seen[f] {
			return
		}
		seen[f] = true
		for _, m := range p.Mods { // in the order of the program
			for _, g := range m.Funcs {
				if f.Callees[g] && waits[g] {
					visit(g)
				}
			}
		}
		order = append(order, f)
	}
	starts := map[*Func]bool{}
	for _, s := range p.lightStarts() {
		starts[s.Fn] = true
	}
	for _, m := range p.Mods {
		for _, f := range m.Funcs {
			if waits[f] || starts[f] {
				visit(f)
			}
		}
	}
	return order, waits
}

// checkLight refuses a light task that waits in a function which calls
// itself: the task's memory is of one size, known before it starts, and holds
// one of each function that waits. (Functions that call each other are refused
// everywhere, C023.)
func (c *checker) checkLight() {
	set := c.prog.lightWaits()
	for _, s := range c.prog.lightStarts() {
		for _, f := range sortedFuncs(reach(s.Fn)) {
			if !set[f] || !f.Callees[f] {
				continue
			}
			mod := s.Fn.Mod
			c.errorf(diag.CheckTask, s.File, s.Span, "%s waits and calls itself; a light task has memory for one call of each function that waits", funcLabel(f, mod)).Expected = "go heavy " + funcLabel(s.Fn, mod) + "(...), or no wait in " + funcLabel(f, mod)
			break
		}
	}
	c.checkMayBlock(set)
}
