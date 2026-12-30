// How much memory light tasks need (spec 13.2), for a person who chooses the
// max of a group.

package emit

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// frameSize is what one block of a function keeps across waits. The blocks in it
// and the functions it calls share their memory, so only the largest counts.
type frameSize struct {
	own     int64
	largest kept
	inner   []*frameSize
	calls   []*check.Func
}

// kept is a variable in a frame.
type kept struct {
	bytes int64
	name  string // empty for a value that has none
	t     types.Type
	fn    *check.Func
}

// The runtime's part, as it is on a machine of 64 bits: light::Frame, and
// light::Head.
const (
	frameBytes = 40
	taskBytes  = 208
	nodeBytes  = 56 // task::Node, one for each arm of a select
)

// named is how varName writes a variable; a temporary ends in _.
var named = regexp.MustCompile(`^(.+)_\d+$`)

func (z *frameSize) add(k kept) {
	z.own += k.bytes
	if k.bytes > z.largest.bytes {
		z.largest = k
	}
}

// size is that of the frame of the function being written.
func (o *writer) size() *frameSize {
	z, f := o.measure(o.li.root), o.fn
	for _, p := range f.Params {
		k := kept{bytes: check.SizeOf(p.Type), name: p.Name, t: p.Type, fn: f}
		if how := passed(p); how == toChange || how == toRead {
			k.bytes = 8
		}
		z.add(k)
	}
	z.own += frameBytes
	if !isUnit(f.Result) || f.Err != nil {
		z.own = max(z.own, frameBytes+check.SizeOf(f.Result)+1)
	}
	return z
}

// measure is the size of the frame of what is in b.
func (o *writer) measure(b *block) *frameSize {
	z := &frameSize{}
	member := func(s *sym) {
		k := kept{bytes: 8, fn: o.fn}
		if s.ref != refPlace {
			k.bytes, k.t = s.bytes, s.t
			if m := named.FindStringSubmatch(s.name); m != nil {
				k.name = m[1]
			}
		}
		z.add(k)
	}
	for _, n := range b.nodes {
		for _, s := range n.makes() {
			if inFrame(s) {
				member(s)
			}
		}
		if n.wait != nil && n.wait.kind == "call" {
			z.calls = append(z.calls, n.wait.fn)
		}
		for _, c := range n.blocks() {
			z.inner = append(z.inner, o.measure(c))
		}
	}
	return z
}

// all is the size of z and of the largest beside it, and the largest variable
// on the way there.
func (z *frameSize) all(of map[*check.Func]*frameSize) (int64, kept) {
	var most int64
	largest := z.largest
	take := func(n int64, k kept) {
		if n > most {
			most = n
			if k.bytes > z.largest.bytes {
				largest = k
			} else {
				largest = z.largest
			}
		}
	}
	for _, in := range z.inner {
		take(in.all(of))
	}
	for _, fn := range z.calls {
		if c := of[fn]; c != nil {
			take(c.all(of))
		}
	}
	return z.own + most, largest
}

// LightSizes says how much memory the light tasks of prog take at most, which of
// their functions needs the most, and for what; nothing when it has none. The
// sizes are estimates made from Blaise's types, as those of tables are.
func LightSizes(prog *check.Program) string {
	if !prog.HasLight() {
		return ""
	}
	e := &emitter{prog: withoutIdle(prog), info: prog.Info}
	e.program()
	type one struct {
		fn          *check.Func
		each, count int64
		largest     kept
	}
	var all []one
	var total int64
	seen := map[*check.Func]bool{}
	for _, s := range prog.Tasks {
		if s.Kind != ast.GoLight || s.Test != nil || seen[s.Fn] || e.sizes[s.Fn] == nil {
			continue
		}
		seen[s.Fn] = true
		n, k := e.sizes[s.Fn].all(e.sizes)
		for _, p := range s.Fn.Params {
			n += check.SizeOf(p.Type) // the arguments, which the frame looks at
		}
		x := one{s.Fn, n + taskBytes, prog.LightRoom(s.Fn), k}
		total += x.each * x.count
		all = append(all, x)
	}
	if len(all) == 0 {
		return ""
	}
	top := slices.MaxFunc(all, func(a, b one) int { return cmp.Compare(a.each, b.each) })
	var b strings.Builder
	fmt.Fprintf(&b, "// light tasks: at most %d bytes; the largest is %s.%s, %d bytes each, %d at once", total, top.fn.Mod.Name, top.fn.Name, top.each, top.count)
	if k := top.largest; k.bytes >= 64 {
		what := k.name
		if what == "" {
			what = "a value"
		}
		if k.t != nil {
			what += ": " + k.t.String()
		}
		fmt.Fprintf(&b, ", of which %d for %s in %s", k.bytes, what, k.fn.Name)
	}
	return b.String() + "\n"
}
