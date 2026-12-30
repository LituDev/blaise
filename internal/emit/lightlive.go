// Functions that wait, for light tasks: what lives across a wait.

package emit

import (
	"fmt"

	"github.com/LituDev/blaise/internal/check"
)

// analysis decides for each sym of a tree where it goes.
type analysis struct {
	li    *tree
	name  string // of the function, for a message
	waits []*wait
	open  []*block // the blocks around the node being looked at
}

// Mistakes are the ones Mistaken can make: a loop's variable left out of the
// frame; no release on the way out; two releases; two values in one place; and
// what a callee, a view, or a reference to an element holds the address of left
// where it does not stay.
var Mistakes = []string{"unkept", "unreleased", "twice", "overlap", "address", "view", "element"}

// Mistaken is Program with a mistake made on purpose in the version for light
// tasks, for the tests that show that each is caught.
func Mistaken(prog *check.Program, mistake string) string { return program(prog, mistake) }

func (li *tree) analyse(name string) *analysis {
	a := &analysis{li: li, name: name}
	a.scopes(li.root, nil)
	a.checkDeclared()
	a.looks()
	for _, s := range li.order {
		s.live = s.big && s.crosses // too large for a stack, needed or not
	}
	a.block(li.root, symSet{}, nil, nil)
	for _, w := range a.waits {
		for _, s := range w.scope {
			if w.live[s] {
				s.live = true
			}
		}
	}
	if li.mistake == "unkept" {
		for _, s := range li.order {
			s.live = s.live && !s.counter
		}
	}
	return a
}

// makes lists what n itself declares: a variable, or what a wait gives.
func (n *node) makes() (out []*sym) {
	if n.sym != nil {
		out = append(out, n.sym)
	}
	if n.wait != nil && n.wait.res != nil {
		out = append(out, n.wait.res)
	}
	return out
}

// blocks lists the blocks inside n.
func (n *node) blocks() []*block {
	var out []*block
	for _, a := range n.arms {
		out = append(out, a.body)
	}
	if n.body != nil {
		out = append(out, n.body)
	}
	return out
}

// code lists the C++ fragments of n itself.
func (n *node) code() []string {
	out := []string{n.text, n.init, n.cond, n.value}
	for _, a := range n.arms {
		out = append(out, a.cond)
	}
	if w := n.wait; w != nil {
		out = append(append(out, w.ms, w.on, w.send, w.give, w.args), w.held...)
	}
	return out
}

// waitsIn reports whether a wait is anywhere in b.
func (b *block) waits() bool {
	for _, n := range b.nodes {
		if n.kind == nWait {
			return true
		}
		for _, in := range n.blocks() {
			if in.waits() {
				return true
			}
		}
	}
	return false
}

// scopes numbers the waits, and tells each what is in scope there. Parameters
// are not: they are members of the frame whether needed or not (parameters).
func (a *analysis) scopes(b *block, outer []*sym) {
	in := append([]*sym{}, outer...)
	for _, n := range b.nodes {
		for _, s := range n.makes() {
			s.declared = true
		}
		if n.kind == nWait {
			a.waits = append(a.waits, n.wait)
			n.wait.id = len(a.waits)
			n.wait.live = symSet{}
			n.wait.scope = append([]*sym{}, in...)
			for _, s := range in {
				s.crosses = true
			}
			if n.wait.res != nil {
				in = append(in, n.wait.res)
			}
		}
		// The variable of a loop with a wait in it is declared before the loop.
		if n.kind == nDecl || n.kind == nLoop && n.sym != nil && n.body.waits() {
			in = append(in, n.sym)
		}
		for _, inner := range n.blocks() {
			a.scopes(inner, in)
		}
	}
}

// checkDeclared stops at a variable that the tree does not know the
// declaration of, unless one statement declares and uses it: where it lives
// could not be told.
func (a *analysis) checkDeclared() {
	at := map[*sym]*node{}
	var walk func(b *block)
	walk = func(b *block) {
		for _, n := range b.nodes {
			for s := range a.li.refs(n.code()...) {
				if s.declared || s.static || s.param {
					continue
				}
				if at[s] != nil && at[s] != n {
					panic(fmt.Sprintf("emit: %s: no declaration of %s", a.name, s.name))
				}
				at[s] = n
			}
			for _, in := range n.blocks() {
				walk(in)
			}
		}
	}
	walk(a.li.root)
}

// block computes what is live before b, from what is after it, after the loop
// around it, and at the loop's next turn.
func (a *analysis) block(b *block, out, brk, next symSet) symSet {
	a.open = append(a.open, b)
	live := out.clone()
	live.add(owned(b)) // released at its end
	for i := len(b.nodes) - 1; i >= 0; i-- {
		live = a.node(b.nodes[i], live, brk, next)
	}
	a.open = a.open[:len(a.open)-1]
	return live
}

// owned is what b itself declares that must be released, some of it perhaps
// after the statement that asks: a wait keeps only what is in its own scope.
// Which releases are written on a way out is not decided here (drops).
func owned(b *block) symSet {
	out := symSet{}
	for _, n := range b.nodes {
		for _, s := range n.makes() {
			if s.owns {
				out[s] = true
			}
		}
	}
	return out
}

func (a *analysis) node(n *node, out, brk, next symSet) symSet {
	refs := a.li.refs
	switch n.kind {
	case nText:
		if n.write != nil {
			delete(out, n.write)
			out.add(refs(n.value)) // not n.text, which names what is written
			break
		}
		out.add(refs(n.text))
	case nDecl:
		delete(out, n.sym)
		out.add(refs(n.init))
	case nBlock:
		return a.block(n.body, out, brk, next)
	case nIf:
		in := symSet{}
		if n.arms[len(n.arms)-1].cond != "" {
			in.add(out)
		}
		for _, arm := range n.arms {
			in.add(a.block(arm.body, out, brk, next))
			in.add(refs(arm.cond))
		}
		return in
	case nLoop:
		head := refs(n.text)
		again := out.clone()
		again.add(head)
		for size := -1; size != len(again); {
			size = len(again)
			again.add(a.block(n.body, again, out, again))
		}
		if n.sym != nil {
			delete(again, n.sym)
			again.add(refs(n.init))
		}
		return again
	case nLeave:
		in := refs(n.value, n.cond)
		switch n.leave {
		case leaveBreak:
			in.add(brk)
		case leaveContinue:
			in.add(next)
		}
		for i := len(a.open) - 1; i >= 0; i-- {
			in.add(owned(a.open[i]))
			if n.leave != leaveReturn && a.open[i].loop {
				break
			}
		}
		if n.cond != "" {
			in.add(out)
		}
		return in
	case nWait:
		w := n.wait
		if w.res != nil {
			delete(out, w.res)
		}
		out.add(refs(w.on, w.send, w.give))
		if a.li.mistake != "address" {
			out.add(refs(w.held...))
		}
		w.live.add(a.li.withDeps(out))
		out.add(refs(w.ms, w.args))
	}
	return out
}

// looks finds what each sym that holds an address may look at, past what it was
// declared with (decl, and waitCall for what a call gives).
//
// These hold an address, and each looks at one thing for all its life:
//
//   - A View is a parameter and nothing else (4.3.2): not a variable, a field or
//     a result, and never assigned (C008), inout or not. What it looks at is the
//     caller's, which holds it (wait.held).
//   - An inout or set parameter, and a large one: the same.
//   - A reference this emitter makes, to walk a list, for the subject of a match
//     or for a row: C++ binds it once. A binding of a pattern is a copy, or a
//     reference to a part of the subject, declared as one.
//   - A View made for an argument (lentKept): a temporary, given to one call.
//
// What is left are temporaries of a type with the view of a row in it, such as
// the one an if gives rows.get(id) in either arm. A row is in static storage. So
// nothing known needs more than the declaration; but a language grows, and a
// mistake here is silent. So a statement of any kind that names a holder that can
// be changed, or reaches one, is taken to make it look at all else it names.
func (a *analysis) looks() {
	changed := true
	var walk func(b *block)
	walk = func(b *block) {
		for _, n := range b.nodes {
			named := a.li.refs(n.code()...)
			for s := range a.li.reach(named, "") {
				if !s.addr || s.isConst || s.param {
					continue
				}
				for d := range named {
					if d != s && !s.deps[d] {
						s.deps[d], changed = true, true
					}
				}
			}
			for _, in := range n.blocks() {
				walk(in)
			}
		}
	}
	for changed {
		changed = false
		walk(a.li.root)
	}
}

// withDeps is live, and what its references and views look at.
func (li *tree) withDeps(live symSet) symSet { return li.reach(live, li.mistake) }

func (li *tree) reach(live symSet, mistake string) symSet {
	out := live.clone()
	if mistake == "view" {
		return out
	}
	var follow func(s *sym)
	follow = func(s *sym) {
		if mistake == "element" && s.ref == refPlace {
			return
		}
		for d := range s.deps {
			if !out[d] {
				out[d] = true
				follow(d)
			}
		}
	}
	for s := range live {
		follow(s)
	}
	return out
}
