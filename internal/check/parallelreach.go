// What the blocks of a parallel for may do, themselves and in the functions they
// call (spec 9.1).

package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// parLoop is a parallel for whose blocks are checked, kept until every function
// is: what a call reaches is known only then.
type parLoop struct {
	c     *checker
	file  *project.SourceFile
	mod   *Mod
	x     *ast.ParallelStmt
	lists []thing // what is split
	body  *parUses
	then  *parUses
}

// thing is a variable, a state or a table, or a part of one: the names that lead
// to it.
type thing struct {
	v    *Var
	o    Object
	path []string
	text string
	sp   ast.Span
	via  *Func // the function called there that touches it, or nil
}

// meets reports whether a and b may be the same memory.
func (a thing) meets(b thing) bool {
	if a.v != b.v || a.o != b.o {
		return false
	}
	n := min(len(a.path), len(b.path))
	return slices.Equal(a.path[:n], b.path[:n])
}

type parCall struct {
	fn *Func
	sp ast.Span
}

// parUses is what one block does.
type parUses struct {
	reads, writes []thing // of what was there before the loop
	calls         []parCall
	block         *ast.Block
	made          []made // what it does itself that no other rule sees
}

type made struct {
	kind madeKind
	what string
	sp   ast.Span
}

type madeKind int

const (
	madeWait  madeKind = iota // a wait
	madeChan                  // a channel used without waiting
	madeTask                  // go
	madeGrow                  // a growable list made or grown
	madeWorld                 // a capability
)

// calmLibs are the contracts of std that compute and nothing else: they keep no
// state, wait for nothing and answer the same whenever they are asked.
var calmLibs = []string{"std.math.bits", "std.simd", "std.fmt", "cfloat", "cmath", "cmath32"}

// madeIn lists what the code n does itself, of what madeKind says.
func (c *checker) madeIn(n any) []made {
	var out []made
	add := func(k madeKind, sp ast.Span, what string) { out = append(out, made{k, what, sp}) }
	ast.Walk(n, func(n any) {
		switch n := n.(type) {
		case *ast.SelectStmt:
			add(madeWait, n.Span, "select")
		case *ast.GoExpr:
			if n.Within != nil {
				add(madeWait, n.Span, "heavy")
				break
			}
			add(madeTask, n.Span, "go")
		case *ast.ArrayLit:
			if t := c.info.Types[n]; types.Growable(t) && !types.Lent(t) {
				add(madeGrow, n.Span, "a growable list")
			}
		case *ast.Call:
			ci := c.info.Calls[n]
			if ci == nil {
				return
			}
			_, op, _ := strings.Cut(ci.Builtin, ".")
			if ci.Func.SocketWait() {
				op = "tls." + ci.Func.Name
			}
			switch {
			case ci.mayWait():
				add(madeWait, n.Span, op)
			case ci.Builtin == "chan":
				add(madeChan, n.Span, "chan")
			case strings.HasPrefix(ci.Builtin, "chan."):
				add(madeChan, n.Span, op)
			case ci.does(grows) && types.Growable(c.info.Types[ci.Recv]):
				add(madeGrow, n.Span, exprString(ci.Recv)+"."+op)
			}
		}
	})
	return out
}

// noteParallel gathers what the blocks of x do, while the names in them are
// known.
func (fc *fnCtx) noteParallel(x *ast.ParallelStmt, p *splitPlan, info *ParallelInfo, first, second *parLog) {
	l := &parLoop{c: fc.c, file: fc.x.f, mod: fc.x.m, x: x}
	for _, s := range p.lists {
		if t, ok := fc.thingAt(s.e, p.first, false); ok {
			l.lists = append(l.lists, t)
		}
	}
	l.body = fc.usesOf(x.Body, first, p.first)
	if x.Order != nil {
		l.then = fc.usesOf(x.Order, second, p.first)
	}
	fc.c.parallels = append(fc.c.parallels, l)
	info.Outside = fc.c.info.outside(x, p.first)
}

// outside lists the variables that x uses from before the one numbered first.
func (in *Info) outside(x *ast.ParallelStmt, first int) []*Var {
	var out []*Var
	take := func(e ast.Expr) {
		if v, ok := in.Refs[e].(*Var); ok && v.ID < first && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	ast.WalkInto(x, func(n any) bool {
		if _, ok := n.(*ast.FnLit); ok {
			// Its names are those of another function. What it uses of this one it
			// is given as arguments, which only the call around it has.
			return false
		}
		if e, ok := n.(ast.Expr); ok {
			take(e)
		}
		if c, ok := n.(*ast.Call); ok && in.Calls[c] != nil {
			for _, a := range in.Calls[c].Args {
				take(a)
			}
		}
		return true
	})
	return out
}

// thingAt is the place e, if it was there before the variable numbered first.
// written says that e is in a function written in the loop.
func (fc *fnCtx) thingAt(e ast.Expr, first int, written bool) (thing, bool) {
	n := rootName(e)
	if n == nil {
		return thing{}, false
	}
	t := thing{text: exprString(e), sp: e.ExprSpan()}
	t.path, _ = fieldsTo(e)
	ref := fc.c.info.Refs[n]
	if written {
		// Its names are those of another function; what it names around it is
		// what this scope knows.
		v := fc.scope.find(n.Name)
		if v == nil {
			return t, false
		}
		ref = v
	}
	switch o := ref.(type) {
	case *Var:
		t.v = o
	case *StateObj:
		t.o = o
		return t, true
	default:
		return t, false
	}
	if t.v.ID >= first {
		return t, false
	}
	if row, ok := t.v.Type.(*types.View); ok {
		// A row is where the table is.
		return thing{o: fc.tableOf(row.Table), text: t.text, sp: t.sp}, true
	}
	return t, true
}

func (fc *fnCtx) tableOf(t *types.Table) Object {
	for _, m := range fc.c.prog.Mods {
		for _, o := range m.Scope {
			if to, ok := o.(*TableObj); ok && to.T == t {
				return to
			}
		}
	}
	return nil
}

func (fc *fnCtx) usesOf(b *ast.Block, log *parLog, first int) *parUses {
	u := &parUses{block: b, made: fc.c.madeIn(b)}
	calls := map[ast.Span]*Func{}
	inner := map[ast.Expr]bool{}   // a part of a place already seen
	written := map[ast.Expr]bool{} // in a function written here
	ast.Walk(b, func(n any) {
		if c, ok := n.(*ast.Call); ok {
			if ci := fc.c.info.Calls[c]; ci != nil && ci.Func != nil {
				calls[c.Span] = ci.Func
				u.calls = append(u.calls, parCall{ci.Func, c.Span})
			}
		}
		if l, ok := n.(*ast.FnLit); ok {
			ast.Walk(l, func(n any) {
				if e, ok := n.(ast.Expr); ok {
					written[e] = true
				}
			})
		}
		e, ok := n.(ast.Expr)
		if !ok || inner[e] {
			return
		}
		switch e.(type) {
		case *ast.Name, *ast.Member, *ast.Index, *ast.Slice:
		default:
			return
		}
		for w := ast.Within(e); w != nil; w = ast.Within(w) {
			inner[w] = true
		}
		t, ok := fc.thingAt(e, first, written[e])
		if !ok {
			return
		}
		if t.v != nil {
			if _, isCap := t.v.Type.(*types.Capability); isCap {
				u.made = append(u.made, made{madeWorld, t.v.Name, t.sp})
				return
			}
		}
		u.reads = append(u.reads, t)
	})
	for _, e := range log.places {
		if t, ok := fc.thingAt(e, first, false); ok {
			u.writes = append(u.writes, t)
		}
	}
	for _, use := range log.objs {
		if so, ok := use.o.(*StateObj); ok && so.IsChan() {
			continue
		}
		t := thing{o: use.o, text: objLabel(use.o, fc.x.m), sp: use.sp, via: calls[use.sp]}
		if _, isState := use.o.(*StateObj); isState && t.via == nil {
			continue // named in the block itself, and seen there with its path
		}
		if use.write {
			u.writes = append(u.writes, t)
		} else {
			u.reads = append(u.reads, t)
		}
	}
	return u
}

// ---------------------------------------------------------------- the rules

func (c *checker) checkParallels() {
	for _, l := range c.parallels {
		l.checkBody()
		if l.then != nil {
			l.checkSecond()
		}
	}
}

func (l *parLoop) errorf(sp ast.Span, expected, format string, args ...any) {
	l.c.errorf(diag.CheckParallel, l.file, sp, format, args...).Expected = expected
}

// path names the calls from fn to the first function that has holds of, or fn
// alone when none has.
func (l *parLoop) path(fn *Func, has func(*Func) bool) string {
	path := pathTo(fn, has)
	if path == nil {
		path = []*Func{fn}
	}
	var names []string
	for _, f := range path {
		names = append(names, funcLabel(f, l.mod))
	}
	return strings.Join(names, " -> ")
}

// direct reports whether f touches o itself, and not only through a function it
// calls.
func direct(o Object, write bool) func(*Func) bool {
	touches := func(f *Func) bool { return f.Writes[o] || !write && f.Reads[o] }
	return func(f *Func) bool {
		if !touches(f) {
			return false
		}
		for g := range f.Callees {
			if g != f && touches(g) {
				return false
			}
		}
		return true
	}
}

// by says through which calls t is touched, if not in the block itself.
func (l *parLoop) by(t thing, write bool) string {
	if t.via == nil {
		return ""
	}
	return ", through " + l.path(t.via, direct(t.o, write))
}

func (l *parLoop) name(t thing) string {
	if t.o != nil {
		return objLabel(t.o, l.mod)
	}
	return t.v.Name
}

func (l *parLoop) checkBody() {
	for _, w := range l.body.writes {
		expected := "a value given to the second block, which may change it: } in order |v| { ... }"
		if l.then != nil {
			expected = "the change in the second block"
		}
		if w.via != nil {
			l.errorf(w.sp, expected, "the body of a parallel for writes %s, through %s: other parts run at the same time", l.name(w), l.path(w.via, direct(w.o, true)))
			continue
		}
		l.errorf(w.sp, expected, "the body of a parallel for changes %s: other parts run at the same time", w.text)
	}
	l.wholeList(l.body, "the body of a parallel for", "its own part, or split over a range, which leaves the lists whole to read")
	l.checkMade(l.body, "the body of a parallel for", func(k madeKind) bool { return true })
	for _, call := range l.body.calls {
		if p, lib := l.library(call.fn); lib != "" {
			l.errorf(call.sp, "a function in Blaise, or the call before or after the loop", "the body of a parallel for calls library %s, through %s: several threads would be in it, or wait there", lib, p)
		}
	}
}

// wholeList refuses u to name a list that is split.
func (l *parLoop) wholeList(u *parUses, who, expected string) {
	for _, t := range append(slices.Clone(u.reads), u.writes...) {
		for _, s := range l.lists {
			if !t.meets(s) {
				continue
			}
			if t.via != nil {
				write := t.via.Writes[t.o]
				l.errorf(t.sp, expected, "%s uses %s, through %s, and %s of it is split: other parts may be changing it", who, l.name(t), l.path(t.via, direct(t.o, write)), s.text)
			} else {
				l.errorf(t.sp, expected, "%s uses %s, and %s is split: other parts may be changing it", who, t.text, s.text)
			}
			break
		}
	}
}

// library finds a call into a library that the parts may not make, and how fn
// reaches it.
func (l *parLoop) library(fn *Func) (path, lib string) {
	refused := func(f *Func) bool { return f.Foreign != nil && !slices.ContainsFunc(calmLibs, f.Mod.IsStd) }
	for _, f := range sortedFuncs(reach(fn)) {
		if refused(f) {
			lib = f.Mod.Name
			return l.path(fn, func(g *Func) bool { return g == f }), lib
		}
	}
	return "", ""
}

// checkMade refuses what u does, itself or in a function it calls, of the kinds
// that no says.
func (l *parLoop) checkMade(u *parUses, who string, no func(madeKind) bool) {
	say := func(sp ast.Span, m made, path string) {
		how, expected := "", ""
		switch m.kind {
		case madeWait:
			how, expected = m.what+" waits, and a thread that others need would wait with it", "the wait before or after the loop"
		case madeChan:
			how, expected = m.what+" finds what the time has it find, which is another thing at each run", "the channel used before or after the loop"
		case madeTask:
			how, expected = "go starts a task, which a part cannot join", "the task started before the loop"
		case madeGrow:
			how, expected = m.what+" takes memory that heap_max counts for every part at once, and may find none only when several run", "a list with a max"
		case madeWorld:
			how, expected = m.what+" is the world outside, which sees in what order the parts run", "what is read from it before the loop, or what is written given to the second block"
		}
		if path != "" {
			how = "calls " + path + ": " + how
		} else {
			how = "may not do this: " + how
		}
		l.errorf(sp, expected, "%s %s", who, how)
	}
	for _, m := range u.made {
		if no(m.kind) {
			say(m.sp, m, "")
		}
	}
	for _, call := range u.calls {
		said := map[madeKind]bool{}
		for _, f := range sortedFuncs(reach(call.fn)) {
			if f.Foreign != nil || f.Decl == nil || f.Decl.Body == nil {
				continue
			}
			for _, m := range l.c.madeIn(f.Decl.Body) {
				if no(m.kind) && !said[m.kind] {
					said[m.kind] = true
					say(call.sp, m, l.path(call.fn, func(g *Func) bool { return g == f }))
				}
			}
		}
	}
}

func (l *parLoop) checkSecond() {
	const who = "the second block"
	l.wholeList(l.then, who, "the value that the part gives")
	said := map[string]bool{}
	for _, w := range l.then.writes {
		for _, r := range l.body.reads {
			if !w.meets(r) || said[fmt.Sprint(w.sp, l.name(w))] {
				continue
			}
			said[fmt.Sprint(w.sp, l.name(w))] = true
			what := l.name(w)
			if w.via == nil && r.via == nil {
				what = w.text
			}
			l.errorf(w.sp, "another state or variable for one of the two, or the change after the loop",
				"the second block writes %s%s, and the first reads it%s (line %d): later parts still run, and would see the change or not",
				what, l.by(w, true), l.by(r, false), r.sp.Start.Line)
		}
	}
	l.checkMade(l.then, who, func(k madeKind) bool { return k == madeWait || k == madeTask })
}
