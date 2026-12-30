// What a task may touch (spec 13.3): the tables, states and foreign
// libraries a task's function reaches are reached by no code outside it,
// so nothing is shared between threads and nothing needs a lock.

package check

import (
	"fmt"
	"sort"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// funcLabel names f as the code in mod writes it.
func funcLabel(f *Func, mod *Mod) string {
	if f.Mod != mod {
		return lastSeg(f.Mod.Name) + "." + f.Name
	}
	return f.Name
}

// objLabel names a table or state as the code in mod writes it.
func objLabel(o Object, mod *Mod) string {
	kind := "state "
	if _, ok := o.(*TableObj); ok {
		kind = "table "
	}
	name := effectName(o)
	if m := objMod(o); m != nil && m != mod {
		name = lastSeg(m.Name) + "." + name
	}
	return kind + name
}

func verb(f *Func, o Object) string {
	if f.Writes[o] {
		return "writes"
	}
	return "reads"
}

// sortedObjs lists the objects of m by kind, name and module, for a fixed order of
// diagnostics and of what the solver is asked.
func sortedObjs(m map[Object]bool) []Object {
	return sortedBy(m, func(o Object, _ *Mod) string { return objLabel(o, nil) + " " + objMod(o).Name }, nil)
}

// taskArgs checks what is moved into a task, and says where a heavy one is given Net.
func (fc *fnCtx) taskArgs(e *ast.GoExpr, fn *Func, args []ast.Expr) (vals []val, net *ast.Span) {
	vals = make([]val, len(args))
	for i, p := range fn.Params {
		a := args[i]
		if p.Mode == ast.ModeInout || p.Mode == ast.ModeSet {
			fc.errorf(diag.CheckTask, a.ExprSpan(), "%s takes %s as %s; a task shares nothing with its caller, so its parameters are let or sink", fn.Name, p.Name, modeName(p.Mode))
			vals[i] = bad()
			continue
		}
		if types.Lent(p.Type) {
			fc.errorf(diag.CheckTask, a.ExprSpan(), "%s takes %s as a View, which a task may outlive; its parameters hold what they need", fn.Name, p.Name)
			vals[i] = bad()
			continue
		}
		if cp, isCap := p.Type.(*types.Capability); isCap {
			switch cp {
			case NetCap:
				if e.Kind != ast.GoLight {
					sp := a.ExprSpan()
					net = &sp // checkHeavyNet
				}
			case SystemCap, FsCap:
				d := fc.errorf(diag.CheckTask, a.ExprSpan(), "a task takes Out, Clock, Env, Args and FsRead, which it shares with its caller; not %s", cp.Name)
				if cp == FsCap {
					d.Expected = "fs: FsRead, to open files and read them"
				}
			}
		}
		if _, isCb := p.Type.(*types.Callback); isCb {
			fc.errorf(diag.CheckTask, a.ExprSpan(), "%s takes a callback; a task's function is called from Blaise", fn.Name)
			vals[i] = bad()
			continue
		}
		vals[i] = fc.value(a, p.Type)
		fc.moveFrom(a)
	}
	return vals, net
}

// checkTasks applies 13.2 and 13.3 to every `go` of the program.
func (c *checker) checkTasks() {
	if len(c.prog.Tasks) == 0 {
		return
	}
	funcs := c.taskFuncs(c.liveFuncs())
	starts := map[*Func][]*TaskStart{}
	var order []*Func
	for _, s := range c.prog.Tasks {
		if starts[s.Fn] == nil {
			order = append(order, s.Fn)
		}
		starts[s.Fn] = append(starts[s.Fn], s)
	}
	for _, t := range order {
		c.checkTask(c.newTaskInfo(t, starts[t]), funcs)
	}
	c.checkHeavyNet()
	c.checkLight()
}

// liveFuncs is the code that can run beside a task: in a program, what
// main and the tasks reach (a function only tests call runs in no program, and a test that starts the task is checked
// apart, by checkTaskTest); in a library it is nil, since any function may
// be called.
func (c *checker) liveFuncs() map[*Func]bool {
	if c.prog.Main == nil {
		return nil
	}
	return reach(append(c.taskRoots(), c.prog.Main)...)
}

// taskFuncs lists every function with a body that can run, in a fixed
// order: those in live, or every one when live is nil.
func (c *checker) taskFuncs(live map[*Func]bool) []*Func {
	var funcs []*Func
	for _, m := range c.prog.Mods {
		if m.Foreign != nil {
			continue
		}
		for _, f := range m.Funcs {
			if f.Decl != nil && f.Decl.Body != nil && (live == nil || live[f]) {
				funcs = append(funcs, f)
			}
		}
	}
	return funcs
}

// taskInfo is what the checks of one task's function need: the function,
// the gos that start it, the code it reaches, and the tables, states and
// libraries it touches.
type taskInfo struct {
	t        *Func
	mod      *Mod
	starts   []*TaskStart
	first    *TaskStart
	tree     map[*Func]bool
	touch    map[Object]bool
	libs     map[string]bool
	libNames []string // the keys of libs, sorted
}

// newTaskInfo gathers the taskInfo of t, started by the gos of starts.
func (c *checker) newTaskInfo(t *Func, starts []*TaskStart) *taskInfo {
	ti := &taskInfo{t: t, mod: t.Mod, starts: starts, first: starts[0], tree: reach(t), touch: map[Object]bool{}}
	for o := range t.Reads { // and what it writes, which it reads
		if so, ok := o.(*StateObj); !ok || !so.IsChan() {
			ti.touch[o] = true
		}
	}
	ti.libs = c.foreignReach(t)
	for l := range ti.libs {
		ti.libNames = append(ti.libNames, l)
	}
	sort.Strings(ti.libNames)
	return ti
}

// checkTask applies every check of 13.2 and 13.3 to one task's function.
func (c *checker) checkTask(ti *taskInfo, funcs []*Func) {
	c.checkTaskStartsOnce(ti)
	c.checkTaskObjsOwn(ti, funcs)
	c.checkTaskLibsOwn(ti, funcs)
	for _, s := range ti.starts {
		if s.Test != nil {
			c.checkTaskTest(ti, s)
		}
	}
}

// checkTaskStartsOnce checks that a task which touches a table, state or
// library is started once, by main or a test, outside any loop: two tasks
// of one function would share what it touches.
func (c *checker) checkTaskStartsOnce(ti *taskInfo) {
	if len(ti.touch) == 0 && len(ti.libs) == 0 {
		return
	}
	t := ti.t
	var what string
	if len(ti.touch) > 0 {
		o := sortedObjs(ti.touch)[0]
		what = verb(t, o) + " " + objLabel(o, ti.mod)
	} else {
		what = "calls library " + ti.libNames[0]
	}
	// The program, and each test, runs on its own: a test's task is joined
	// before the test ends, and never runs beside the program's or another
	// test's.
	byRun := map[*Test]*TaskStart{}
	for _, s := range ti.starts {
		one, ok := byRun[s.Test]
		if !ok {
			byRun[s.Test] = s
			continue
		}
		where := "in the program"
		if s.Test != nil {
			where = "in a test"
		}
		at := fmt.Sprintf("line %d", one.Span.Start.Line)
		if one.File != s.File {
			at = fmt.Sprintf("%s:%d", one.File.Path, one.Span.Start.Line)
		}
		c.errorf(diag.CheckTaskState, s.File, s.Span, "%s %s, so one go %s starts it: two of its tasks would share it (another go starts it at %s)", t.Name, what, where, at)
	}
	for _, s := range ti.starts {
		switch {
		case s.InLoop:
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s %s, and this go is inside a loop: two of its tasks would share it", t.Name, what)
		case s.Caller != nil && (c.prog.Main == nil || s.Caller != c.prog.Main):
			// main and a test body run once; any other function may run
			// twice, from two calls, a loop, a recursion or a task started
			// twice, and start two tasks of t.
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s %s, so main or a test starts it, which run once; %s may run more than once and start two of its tasks", t.Name, what, s.Caller.Name).Expected = startWord(s) + " " + t.Name + "(...) in main"
		}
	}
}

func startWord(s *TaskStart) string {
	if s.Waits {
		return "heavy"
	}
	return "go " + s.Kind.String()
}

// checkTaskObjsOwn checks that no code outside the task reaches its tables
// and states.
func (c *checker) checkTaskObjsOwn(ti *taskInfo, funcs []*Func) {
	for _, o := range sortedObjs(ti.touch) {
		var users []*Func
		for _, f := range funcs {
			if !ti.tree[f] && (f.Reads[o] || f.Writes[o]) {
				users = append(users, f)
			}
		}
		if len(users) == 0 {
			continue
		}
		user := directUser(users, o, ti.tree)
		c.errorf(diag.CheckTaskState, ti.first.File, ti.first.Span, "%s %s %s, which %s also %s; a task's tables and states are its own", ti.t.Name, verb(ti.t, o), objLabel(o, ti.mod), funcLabel(user, ti.mod), verb(user, o))
	}
}

// directUser picks, of users (the functions outside tree that touch o), the
// first that touches o itself rather than through a callee outside tree, so
// a diagnostic names it and not one of its callers, which declare o too; it
// falls back to the first of users.
func directUser(users []*Func, o Object, tree map[*Func]bool) *Func {
	for _, f := range users {
		direct := true
		for g := range f.Callees {
			if !tree[g] && (g.Reads[o] || g.Writes[o]) {
				direct = false
				break
			}
		}
		if direct {
			return f
		}
	}
	return users[0]
}

// checkTaskLibsOwn checks that no code outside the task reaches its libraries.
// A function has no clause that says which it calls, so what it calls is
// followed: the task may call the same function, or have made what is
// released outside it.
func (c *checker) checkTaskLibsOwn(ti *taskInfo, funcs []*Func) {
	for _, l := range ti.libNames {
		user, how := c.libUser(ti, funcs, l)
		if user == nil {
			continue
		}
		c.errorf(diag.CheckTaskState, ti.first.File, ti.first.Span, "%s calls library %s, which %s also calls%s; a library keeps state of its own, so a task's libraries are its own", ti.t.Name, l, funcLabel(user, ti.mod), how)
	}
}

// libUser is a function outside the task that reaches the library l, and how:
// the first that calls l itself, or else the first that reaches it.
func (c *checker) libUser(ti *taskInfo, funcs []*Func, l string) (user *Func, how string) {
	for _, f := range funcs {
		if ti.tree[f] {
			continue
		}
		for _, g := range sortedFuncs(f.Callees) {
			if g.Foreign != nil && g.Mod.Name == l {
				return f, " through " + g.Name
			}
		}
		if user == nil && c.foreignReach(f)[l] {
			user = f
		}
	}
	if user == nil {
		return nil, ""
	}
	for _, g := range sortedFuncs(user.Callees) {
		if c.foreignReach(g)[l] {
			return user, " through " + funcLabel(g, ti.mod)
		}
	}
	return user, releases
}

// releases is how code calls a library that it names no function of.
const releases = " when it releases a value of it"

// checkTaskTest checks that the test of s, which starts the task, is
// outside it too: its own body, and every function it calls, touch none of
// the task's tables, states and libraries.
func (c *checker) checkTaskTest(ti *taskInfo, s *TaskStart) {
	t, mod := ti.t, ti.mod
	for _, o := range sortedObjs(ti.touch) {
		if s.Test.Touches[o] {
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s %s %s, which this test also touches", t.Name, verb(t, o), objLabel(o, mod))
		}
	}
	held := map[string]bool{}
	c.heldLibs(c.prog.deedsIn(s.Test.Decl.Body), held)
	for _, l := range ti.libNames {
		if held[l] {
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s calls library %s, which this test also calls%s", t.Name, l, releases)
		}
	}
	for _, g := range sortedBy(s.Test.Callees, funcLabel, mod) {
		if g.Foreign != nil && ti.libs[g.Mod.Name] {
			// A foreign function the task calls is still the library's: the
			// test calling it shares the library.
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s calls library %s, which this test also calls through %s", t.Name, g.Mod.Name, g.Name)
			continue
		}
		c.checkTaskTestCallee(ti, s, g)
	}
}

// checkTaskTestCallee checks that g, which the test of s calls, reaches none
// of the task's tables, states and libraries. What a function of the task
// touches is said of the test itself, which calls it.
func (c *checker) checkTaskTestCallee(ti *taskInfo, s *TaskStart, g *Func) {
	t, mod := ti.t, ti.mod
	for _, o := range sortedObjs(ti.touch) {
		if !ti.tree[g] && (g.Reads[o] || g.Writes[o]) {
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s %s %s, which this test also reaches through %s", t.Name, verb(t, o), objLabel(o, mod), funcLabel(g, mod))
		}
	}
	libs := c.foreignReach(g)
	for _, l := range ti.libNames {
		if libs[l] {
			c.errorf(diag.CheckTaskState, s.File, s.Span, "%s calls library %s, which this test also calls through %s", t.Name, l, funcLabel(g, mod))
		}
	}
}

// taskRoots lists the functions started by go, once each, in program order.
func (c *checker) taskRoots() []*Func {
	seen := map[*Func]bool{}
	var out []*Func
	for _, s := range c.prog.Tasks {
		if !seen[s.Fn] {
			seen[s.Fn] = true
			out = append(out, s.Fn)
		}
	}
	return out
}
