// C code in a light task (spec 13.2): it holds one of the scheduler's threads
// until it returns, so a light task calls only what its contract says never
// blocks.

package check

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/diag"
)

// checkMayBlock refuses each light task that reaches C code which may block, or
// gives C a function that waits: C cannot be put aside in the middle. waits is
// the set of the functions that wait.
func (c *checker) checkMayBlock(waits map[*Func]bool) {
	if c.prog.Proj.MayBlock {
		return
	}
	type key struct {
		fn   *Func
		test *Test
	}
	seen := map[key]bool{}
	for _, s := range c.prog.lightStarts() {
		if seen[key{s.Fn, s.Test}] {
			continue
		}
		seen[key{s.Fn, s.Test}] = true
		path := pathTo(s.Fn, func(f *Func) bool { return c.mayBlock(f, waits) != "" })
		if path == nil {
			continue
		}
		why := c.mayBlock(path[len(path)-1], waits)
		var names []string
		for _, f := range path {
			names = append(names, funcLabel(f, s.Fn.Mod))
		}
		c.errorf(diag.CheckMayBlock, s.File, s.Span, "%s is started by go light and may block: %s, %s", funcLabel(s.Fn, s.Fn.Mod), strings.Join(names, " -> "), why).Expected = "go heavy " + funcLabel(s.Fn, s.Fn.Mod) + "(...), or heavy f(...) within: ms for the part that may block"
	}
}

// mayBlock says what in f itself, and not in what it calls, may block.
func (c *checker) mayBlock(f *Func, waits map[*Func]bool) string {
	if f.Foreign != nil {
		if f.Decl.Foreign.NeverBlocks || f.SocketWait() || f.Sleeps() {
			return ""
		}
		return "whose contract does not say `never blocks`"
	}
	for _, w := range c.prog.deedsOf(f).C {
		switch o, g := w.owned, w.given; {
		case o != nil && !o.NeverBlocks:
			return fmt.Sprintf("which holds a value of %s.%s, whose release is not said to never block", lastSeg(o.Module), o.Name)
		case g != nil && waits[g]:
			return fmt.Sprintf("where C calls %s, which waits: only a thread can wait inside C code", funcLabel(g, f.Mod))
		}
	}
	return ""
}
