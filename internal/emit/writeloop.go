// Loops with no wait in them, moved out of the functions of light tasks.

package emit

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/check"
)

// loop writes a loop. One with no wait in it that touches the frame becomes a
// function of its own, which is given the places it works on: C++ would
// otherwise have to assume that each byte the loop writes may change the length
// of the list it writes to, and that loop was 16 times slower (docs/slow.md).
func (o *writer) loop(n *node) {
	waits := !o.plain && n.body.waits()
	if !o.plain && !waits {
		if args := o.outside(n); o.touches(args) {
			o.moveOut(n, args)
			return
		}
	}
	head := o.code(n.text)
	if n.sym != nil {
		from := fmt.Sprintf("%s %s = %s", n.sym.typ, o.spell(n.sym), o.code(n.init))
		if waits {
			o.decl(&node{sym: n.sym, init: n.init})
			from = ""
		}
		head = "for (" + from + head
	}
	o.w("%s", head)
	o.inner(n.body, o.paths())
	o.w("}")
}

// outside lists what n names and does not declare, in the order of the program.
func (o *writer) outside(n *node) []*sym {
	used, own := symSet{}, symSet{}
	var walk func(n *node)
	walk = func(n *node) {
		used.add(o.li.refs(n.code()...))
		if n.sym != nil {
			own[n.sym] = true
		}
		for _, b := range n.blocks() {
			for _, in := range b.nodes {
				walk(in)
			}
		}
	}
	walk(n)
	var out []*sym
	for _, s := range o.li.order {
		if used[s] && !own[s] && !s.static && (s.declared || s.param) {
			out = append(out, s)
		}
	}
	return out
}

func (o *writer) touches(syms []*sym) bool {
	for _, s := range syms {
		if s.crosses || s.param {
			return true
		}
	}
	return false
}

func (o *writer) moveOut(n *node, args []*sym) {
	// What a reference or a view looks at may be given too: no promise is
	// made to the compiler about either.
	shared := symSet{}
	for _, s := range args {
		if s.addr {
			shared.add(o.li.withDeps(symSet{s: true}))
		}
	}
	var params, given []string
	for _, s := range args {
		t := s.typ
		switch {
		case s.isConst && isScalar(s.typ) && s.ref == refNone:
		case s.isConst:
			t = "const " + t + "&"
		default:
			t += "&"
		}
		if strings.HasSuffix(t, "&") && !shared[s] && unaliasedAll(o.fn) {
			t += " __restrict__"
		}
		params = append(params, t+" "+s.name)
		given = append(given, o.spell(s))
	}
	returns, value := n.body.returns()
	call := fmt.Sprintf("%s_Loop%d", o.name, len(o.loops)+1)
	kind := "void"
	if returns {
		kind = "bool"
	}
	if value {
		params = append(params, fmt.Sprintf("bz::Slot<%s>& out_", o.result))
		given = append(given, "out_")
	}
	in := &writer{li: o.li, fn: o.fn, name: o.name, result: o.result, lines: lines{ind: 1}, plain: true, out: true, scope: []*level{{b: n.body}}}
	in.loop(n)
	if returns {
		in.w("return false;")
	}
	o.loops = append(o.loops, fmt.Sprintf("[[maybe_unused]] __attribute__((noinline)) static %s %s(%s) {\n%s}\n", kind, lastName(call), strings.Join(params, ", "), in.b.String()))
	called := fmt.Sprintf("%s(%s)", call, strings.Join(given, ", "))
	switch {
	case value:
		o.w("{")
		o.ind++
		o.w("bz::Slot<%s> out_;", o.result)
		o.w("if (%s) {", called)
		o.ind++
		o.w("%s r_ = std::move(out_.ref());", o.result)
		o.w("std::destroy_at(&out_.ref());")
		o.drops(0, false)
		o.w("return bz::light::done(h_, h_->r_, std::move(r_));")
		o.ind--
		o.w("}")
		o.ind--
		o.w("}")
	case returns:
		o.w("if (%s) {", called)
		o.ind++
		o.drops(0, false)
		o.w("return bz::light::done(h_);")
		o.ind--
		o.w("}")
	default:
		o.w("%s;", called)
	}
}

func lastName(s string) string { return s[strings.LastIndex(s, ":")+1:] }

// unaliasedAll is unaliased, for every type.
func unaliasedAll(f *check.Func) bool { return len(f.Reads) == 0 && len(f.Writes) == 0 }

// returns reports whether b leaves the function, and whether with a value.
func (b *block) returns() (leaves, value bool) {
	for _, n := range b.nodes {
		if n.kind == nLeave && n.leave == leaveReturn {
			leaves, value = true, value || n.value != ""
		}
		for _, in := range n.blocks() {
			l, v := in.returns()
			leaves, value = leaves || l, value || v
		}
	}
	return leaves, value
}
