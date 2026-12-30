// Tasks, channels and select (spec 13.1 to 13.6): threads the program
// starts itself, which share no memory, wait with a deadline and are
// always joined.

package check

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

var (
	// ChanError is why a channel did not send or give a value.
	ChanErrorEnum = failures("ChanError", "Timeout", "Closed")
	// TaskError is why a task did not start or end, or a channel was not
	// made.
	TaskErrorEnum = failures("TaskError", "Timeout", "Full")
)

const (
	// ChanCapMax is the most values one channel holds.
	ChanCapMax = 4096
	// TaskMaxDefault and ChanMaxDefault are task_max and chan_max when
	// project.toml does not say (section 2).
	TaskMaxDefault = 16
	ChanMaxDefault = 16
	// LightMaxDefault is light_max when project.toml does not say, and
	// LightMaxMost the most it can say.
	LightMaxDefault = 1024
	LightMaxMost    = 1_000_000
	// selectMax is the most channels one select names.
	selectMax = 16
)

// deadline checks the time of a `within:`: milliseconds, an hour at most.
func (fc *fnCtx) deadline(ms ast.Expr) {
	t := types.RangeOf(big.NewInt(0), big.NewInt(waitMax))
	fc.convert(ms, fc.value(ms, t), t)
}

// noArgs reports the arguments of a call that takes none.
func (fc *fnCtx) noArgs(e *ast.Call, name string) bool {
	if len(e.Args) == 0 {
		return true
	}
	fc.errorf(diag.CheckArgs, e.Span, "%s takes no arguments", name)
	fc.skipArgs(e)
	return false
}

// TaskStart is one `go heavy f(...)`, `go light f(...)` or `heavy f(...) within: ms`
// in the program.
type TaskStart struct {
	Kind   ast.GoKind
	Fn     *Func
	Caller *Func // nil in a test
	Test   *Test
	File   *project.SourceFile
	Span   ast.Span
	InLoop bool
	Group  *TaskGroup // the group it is in, or nil
	Waits  bool       // heavy f(...) within: ms
	Net    *ast.Span  // where a heavy one is given Net, or nil
}

// TaskGroup is the variable that holds the group of a `go ... in g`.
type TaskGroup struct {
	At  ast.Span // of its name, in the file of the go
	Max int64
	// Once says that there is one such group in a run of the program or of a
	// test: it is declared in main or in the test's body, outside any loop.
	Once bool
}

// SelectInfo records what the emitter needs of a select.
type SelectInfo struct {
	ID      int           // numbers the selects of the program: each remembers its last arm
	Chans   []*types.Chan // each arm's channel type; nil for the timeout arm
	Binders []*Var        // each receive arm's variable
	// SendsTo marks the channels that a send arm names: their closed arm
	// is ready once closed, not once closed and empty.
	SendsTo map[string]bool
	// Sockets has the type of each ready arm's socket, a Listener or a Conn.
	Sockets []types.Type
}

// holdsTask reports whether t is or holds a Task.
func holdsTask(t types.Type) bool { return types.Holds(t, isTask) }

// isTask reports whether t is a Task or a group of them, which are joined alike.
func isTask(t types.Type) bool {
	_, ok := t.(*types.TaskType)
	return ok
}

func isGroup(t types.Type) bool {
	g, ok := t.(*types.TaskType)
	return ok && g.Max > 0
}

// resolveTasks resolves Tasks[max N].
func (c *checker) resolveTasks(x ctx, t *ast.NamedType) types.Type {
	if len(t.Args) != 1 || t.Args[0].Size == nil || !t.Args[0].Max {
		c.errorf(diag.CheckType, x.f, t.Span, "a group of tasks is written Tasks[max N]")
		return nil
	}
	n, of := c.sizeArg(x, t.Args[0].Size)
	if n < 1 || n > LightMaxMost {
		c.errorf(diag.CheckType, x.f, t.Span, "a group holds 1 to %d tasks, not %d", LightMaxMost, n)
		n = 1
	}
	return &types.TaskType{Max: n, MaxOf: of}
}

// tasksCall checks tasks(): a new group of the expected type, with no task in it.
func (fc *fnCtx) tasksCall(e *ast.Call, want types.Type, info *CallInfo) val {
	if !isGroup(want) {
		fc.errorf(diag.CheckType, e.Span, "tasks() needs an expected type").Expected = "var g: Tasks[max N] = tasks()"
		fc.skipArgs(e)
		return bad()
	}
	if !fc.noArgs(e, "tasks") {
		return bad()
	}
	info.T = want
	fc.c.prog.Groups = true
	return val{t: want}
}

// group checks the group of `go ... in g`: a var of this function, or a group its
// caller lent it.
func (fc *fnCtx) group(e *ast.GoExpr) *TaskGroup {
	v := fc.value(e.In, nil)
	if v.t == invalid {
		return nil
	}
	if !isGroup(v.t) {
		fc.errorf(diag.CheckType, e.In.ExprSpan(), "%s is no group of tasks, but %s", exprString(e.In), v.t).Expected = "var g: Tasks[max N] = tasks()"
		return nil
	}
	n, ok := e.In.(*ast.Name)
	var root *Var
	if ok {
		root, _ = fc.c.info.Refs[n].(*Var)
	}
	if root == nil {
		fc.errorf(diag.CheckType, e.In.ExprSpan(), "a task is put in a group by the name of its variable")
		return nil
	}
	if !root.Mutable {
		fc.errorf(diag.CheckAssign, e.In.ExprSpan(), "%s is not a var: a task put in a group changes it", root.Name)
	}
	g := &TaskGroup{Max: v.t.(*types.TaskType).Max}
	for _, tv := range fc.tasks {
		if tv.v == root {
			g.At, g.Once = tv.sp, tv.once
		}
	}
	key, most := "light_max", fc.c.prog.LightMax()
	if e.Kind == ast.GoHeavy {
		key, most = "task_max", fc.c.prog.TaskMax()
	}
	if g.Max > most {
		fc.errorf(diag.CheckTask, e.In.ExprSpan(), "%s holds up to %d tasks, and the program runs at most %d %s ones", root.Name, g.Max, most, e.Kind).Expected = fmt.Sprintf("%s = %d in project.toml", key, g.Max)
	}
	return g
}

// checkConns refuses a group of tasks with a connection each that holds more of them
// than there are sockets: the clients that come last would only wait.
func (fc *fnCtx) checkConns(e *ast.GoExpr, fn *Func, g *TaskGroup) {
	most := orDefault(fc.c.prog.Proj.Manifest.NetMax, NetMaxDefault)
	if g == nil || g.Max < most {
		return
	}
	for _, p := range fn.Params {
		if p.Type == types.Type(ConnId) {
			fc.errorf(diag.CheckTask, e.In.ExprSpan(), "%s holds up to %d tasks with a connection each, and the program has at most %d sockets, its listeners too", exprString(e.In), g.Max, most).Expected = fmt.Sprintf("net_max = %d in project.toml", g.Max+1)
			return
		}
	}
}

func orDefault(n, def int64) int64 {
	if n > 0 {
		return n
	}
	return def
}

// TaskMax and LightMax are the most heavy and light tasks there are at once.
func (p *Program) TaskMax() int64 { return orDefault(p.Proj.Manifest.TaskMax, TaskMaxDefault) }

func (p *Program) LightMax() int64 { return orDefault(p.Proj.Manifest.LightMax, LightMaxDefault) }

// LightRoom is how many light tasks of fn there can be at once: what the groups
// it is started in hold, when every start is in one of which there is only one,
// and light_max otherwise. Main and each test run apart, so the most that one of
// them needs is enough for all.
func (p *Program) LightRoom(fn *Func) int64 {
	most, room := p.LightMax(), int64(1)
	seen := map[string]bool{}
	sums := map[*Test]int64{}
	for _, s := range p.Tasks {
		if s.Fn != fn || s.Kind != ast.GoLight {
			continue
		}
		if s.Group == nil || !s.Group.Once {
			return most
		}
		if key := fmt.Sprintf("%p:%v", s.File, s.Group.At.Start); !seen[key] {
			seen[key] = true
			sums[s.Test] += s.Group.Max
			room = max(room, sums[s.Test])
		}
	}
	return min(room, most)
}

// resolveChan resolves Chan[T, max N].
func (c *checker) resolveChan(x ctx, t *ast.NamedType) types.Type {
	const form = "Chan[T, max N]"
	if len(t.Args) != 2 || t.Args[0].Type == nil || t.Args[1].Size == nil || !t.Args[1].Max {
		c.errorf(diag.CheckType, x.f, t.Span, "Chan is written %s", form)
		return nil
	}
	elem := c.resolveType(x, t.Args[0].Type)
	n, of := c.sizeArg(x, t.Args[1].Size)
	if n < 1 || n > ChanCapMax {
		c.errorf(diag.CheckType, x.f, t.Span, "a channel holds 1 to %d values, not %d", ChanCapMax, n)
		n = 1
	}
	switch {
	case holdsTask(elem):
		c.errorf(diag.CheckType, x.f, t.Args[0].Type.TypeSpan(), "a %s is joined by the code that started it; it cannot be sent", elem)
		return nil
	case isCapability(elem):
		c.errorf(diag.CheckCapability, x.f, t.Args[0].Type.TypeSpan(), "a capability is passed to a task when it starts, not sent")
		return nil
	}
	return &types.Chan{Elem: elem, Cap: n, CapOf: of}
}

func isCapability(t types.Type) bool {
	_, ok := t.(*types.Capability)
	return ok && t != types.Type(invalid)
}

// chanCall checks chan(): a new channel of the expected type.
func (fc *fnCtx) chanCall(e *ast.Call, want types.Type, info *CallInfo) val {
	ct, ok := want.(*types.Chan)
	if !ok {
		fc.errorf(diag.CheckType, e.Span, "chan() needs an expected type").Expected = "let c: Chan[T, max N] = chan() else ..."
		return bad()
	}
	if !fc.noArgs(e, "chan") {
		return bad()
	}
	info.T = ct
	return val{t: &types.Result{Val: ct, Err: TaskErrorEnum}}
}

// within checks the `within: ms` argument of a wait.
func (fc *fnCtx) within(a ast.Arg, what string) ast.Expr {
	if a.Label == nil || a.Label.Name != "within" {
		fc.errorf(diag.CheckArgs, a.Value.ExprSpan(), "every wait has a deadline, labelled within:").Expected = what + "(within: " + exprString(a.Value) + ")"
	}
	fc.deadline(a.Value)
	return a.Value
}

// chanMethod checks send, recv, take, closed and close on a channel.
func (fc *fnCtx) chanMethod(e *ast.Call, name string, ct *types.Chan, info *CallInfo) val {
	info.T = ct
	info.Builtin = "chan." + name
	form := map[string]string{"send": "send(value, within: ms)", "recv": "recv(within: ms)", "take": "take()", "closed": "closed()", "close": "close()"}[name]
	if form == "" {
		fc.errorf(diag.CheckUnknown, e.Fn.ExprSpan(), "a channel has no member %s; it has send, recv, take, closed and close", name)
		return fc.skipArgs(e)
	}
	if n := map[string]int{"send": 2, "recv": 1}[name]; len(e.Args) != n {
		fc.errorf(diag.CheckArgs, e.Span, "%s takes %d arguments, found %d", name, n, len(e.Args)).Expected = form
		return fc.skipArgs(e)
	}
	switch name {
	case "send":
		a := e.Args[0]
		if a.Label != nil {
			fc.errorf(diag.CheckArgs, a.Label.Span, "the value sent is not labelled")
		}
		fc.value(a.Value, ct.Elem)
		fc.moveFrom(a.Value)
		info.Args = []ast.Expr{a.Value, fc.within(e.Args[1], "send")}
		return val{t: &types.Result{Val: types.Unit, Err: ChanErrorEnum}}
	case "recv":
		info.Args = []ast.Expr{fc.within(e.Args[0], "recv")}
		r := fc.freshVal(ct.Elem)
		r.declared = true
		r.t = &types.Result{Val: ct.Elem, Err: ChanErrorEnum}
		return r
	case "take":
		r := fc.freshVal(ct.Elem)
		r.t = &types.Optional{Elem: ct.Elem}
		r.some = fc.freshBool()
		return r
	case "closed":
		return val{t: types.Bool, smt: fc.freshBool()}
	}
	return val{t: types.Unit}
}

// joinCall checks t.join(within: ms), which consumes the task.
func (fc *fnCtx) joinCall(e *ast.Call, f *ast.Member, name string, info *CallInfo) val {
	if name != "join" {
		fc.errorf(diag.CheckUnknown, f.Name.Span, "a %s has no member %s; it has join", fc.c.info.Types[f.X], name)
		return fc.skipArgs(e)
	}
	info.Builtin = "task.join"
	if len(e.Args) != 1 {
		fc.errorf(diag.CheckArgs, e.Span, "join takes 1 argument, found %d", len(e.Args)).Expected = "join(within: ms)"
		return fc.skipArgs(e)
	}
	info.Args = []ast.Expr{fc.within(e.Args[0], "join")}
	fc.moveFrom(f.X)
	return val{t: &types.Result{Val: types.Unit, Err: TaskErrorEnum}}
}

// goExpr checks `go heavy f(args)` and `go light f(args)`: f returns nothing
// and cannot fail, and its arguments move into the task. In `heavy f(args) within:
// ms` it may return something.
func (fc *fnCtx) goExpr(e *ast.GoExpr) val {
	call := e.Call
	fn := fc.funcNamed(call.Fn)
	if fn != nil {
		fc.c.info.Refs[call.Fn] = fn
	}
	res := val{t: &types.Result{Val: types.Task, Err: TaskErrorEnum}}
	var group *TaskGroup
	if e.In != nil {
		group = fc.group(e)
		res.t = &types.Result{Val: types.Unit, Err: TaskErrorEnum} // the group is joined
	}
	word := "go"
	if e.Within != nil {
		word = "heavy"
		if fn != nil {
			res = fc.freshPlace(fn.Result)
			res.t = &types.Result{Val: fn.Result, Err: TaskErrorEnum}
		}
	}
	// The deadline is worked out after the arguments, or alone where they are refused.
	timed := e.Within == nil
	deadline := func() {
		if !timed {
			timed = true
			fc.deadline(e.Within)
		}
	}
	defer deadline()
	if fn == nil {
		fc.errorf(diag.CheckType, call.Fn.ExprSpan(), "%s starts a function of the program, by name", word)
		fc.skipArgs(call)
		return res
	}
	switch {
	case fn.Gen != nil || fn.open || fc.fn != nil && (fc.fn.Gen != nil || fc.fn.Of != nil):
		fc.errorf(diag.CheckTask, call.Fn.ExprSpan(), "%s neither starts a generic function nor stands in one", word)
		return res
	case fn.Foreign != nil:
		fc.errorf(diag.CheckType, call.Fn.ExprSpan(), "%s is foreign; a task runs a Blaise function, which may call it", fn.Name)
	case e.Within != nil:
		fc.heavyResult(fn, call.Fn.ExprSpan())
	case fn.Result != types.Type(types.Unit) || fn.Err != nil:
		gives := fn.Result.String()
		if fn.Err != nil {
			gives = (&types.Result{Val: fn.Result, Err: fnErr(fn)}).String()
		}
		fc.errorf(diag.CheckType, call.Fn.ExprSpan(), "a task's function returns nothing and cannot fail; %s returns %s, and a task's results leave it through channels", fn.Name, gives)
	case fc.fn == fn:
		fc.errorf(diag.CheckTask, call.Fn.ExprSpan(), "%s starts itself; a task's function is started by other code", fn.Name)
	}
	var labels []string
	for _, p := range fn.Params {
		labels = append(labels, p.Label)
	}
	args, ok := fc.matchArgs(call, fn.Name, labels, false)
	if !ok {
		return res
	}
	info := &CallInfo{Func: fn, Args: args}
	fc.c.info.Calls[call] = info
	fc.checkConns(e, fn, group)
	vals, net := fc.taskArgs(e, fn, args)
	deadline()
	if group != nil {
		fc.value(e.In, nil) // the task is put in it now: an argument may have given it away
	}
	env := clauseEnv{fn: fn, now: map[string]val{}, old: map[string]val{}}
	for i, p := range fn.Params {
		env.now[p.Name] = vals[i]
		env.old[p.Name] = vals[i]
	}
	fc.proveRequires(env, call.Span)
	if e.Within != nil && fn.Err == nil {
		got := res
		got.t = fn.Result
		env.result = &got
		for _, en := range fn.Ensures {
			if t, ok := fc.clauseSMT(en, env); ok {
				res.okFacts = append(res.okFacts, t)
			}
		}
	}
	// A loop's body is checked more than once; its go starts one task.
	for _, s := range fc.c.prog.Tasks {
		if s.File == fc.x.f && s.Span == e.Span {
			return res
		}
	}
	fc.c.prog.Tasks = append(fc.c.prog.Tasks, &TaskStart{Kind: e.Kind, Fn: fn, Caller: fc.fn, Test: fc.test, File: fc.x.f, Span: e.Span, InLoop: len(fc.loops) > 0, Group: group, Waits: e.Within != nil, Net: net})
	return res
}

// ---------------------------------------------------------------- joining

// taskVar is a variable holding a Task, with the block it belongs to.
type taskVar struct {
	v     *Var
	depth int // len(fnCtx.blocks) inside its block; parameters count as the body's
	sp    ast.Span
	once  bool // see TaskGroup
}

// holdTask notes that v holds a task that must be joined (C027).
func (fc *fnCtx) holdTask(v *Var, sp ast.Span) {
	d := len(fc.blocks)
	if d < 1 {
		d = 1
	}
	once := len(fc.loops) == 0 && !v.Param && (fc.fn == nil || fc.fn == fc.c.prog.Main)
	fc.tasks = append(fc.tasks, taskVar{v: v, depth: d, sp: sp, once: once})
	fc.st.pending[v] = true
}

// unjoined reports the tasks of the blocks at depth >= from that may still
// be running where the path leaves them.
func (fc *fnCtx) unjoined(from int, sp *ast.Span) {
	for _, tv := range fc.tasks {
		if tv.depth < from || !fc.st.pending[tv.v] {
			continue
		}
		at := tv.sp
		if sp != nil {
			at = *sp
		}
		key := fmt.Sprintf("%d:%d:%d", tv.v.ID, at.Start.Line, at.Start.Col)
		if fc.joinSeen == nil {
			fc.joinSeen = map[string]bool{}
		}
		if fc.joinSeen[key] {
			continue
		}
		// A trial run of a loop body (invariant.go) drops its diagnostics,
		// so it must not mark this one reported.
		if fc.trial == 0 {
			fc.joinSeen[key] = true
		}
		where := "here"
		if sp == nil {
			where = "at the end of its block"
		}
		what := "%s may still be running %s: a task is joined on every path out of the block it was started in"
		if isGroup(tv.v.Type) {
			what = "the tasks of %s may still be running %s: a group is joined on every path out of the block it was made in"
		}
		fc.errorf(diag.CheckTask, at, what, tv.v.Name, where).Expected = tv.v.Name + ".join(within: ms) else ..."
	}
}

// ---------------------------------------------------------------- select

// isSocket reports whether t is a Listener or a Conn.
func isSocket(t types.Type) bool {
	return t == types.Type(ConnId) || t == types.Type(ListenerId)
}

// selectStmt checks a select (13.5) and reports whether every arm leaves.
func (fc *fnCtx) selectStmt(x *ast.SelectStmt) bool {
	fc.deadline(x.Within)
	si := &SelectInfo{ID: len(fc.c.info.Selects), SendsTo: map[string]bool{}}
	fc.c.info.Selects[x] = si
	// use is what the arms do with one channel or socket.
	type use struct {
		name       string
		io, closed int
		at         ast.Span
	}
	var uses []*use
	useOf := func(ch ast.Expr) *use {
		name := exprString(ch)
		i := slices.IndexFunc(uses, func(u *use) bool { return u.name == name })
		if i < 0 {
			i, uses = len(uses), append(uses, &use{name: name, at: ch.ExprSpan()})
		}
		return uses[i]
	}
	timeouts := 0
	si.Chans = make([]*types.Chan, len(x.Arms))
	si.Binders = make([]*Var, len(x.Arms))
	si.Sockets = make([]types.Type, len(x.Arms))
	for i, a := range x.Arms {
		if a.Kind == ast.SelectTimeout {
			timeouts++
			if timeouts > 1 {
				fc.errorf(diag.CheckTask, a.Span, "a select has one timeout arm")
			}
			continue
		}
		switch a.Chan.(type) {
		case *ast.Name, *ast.Member:
		default:
			fc.errorf(diag.CheckType, a.Chan.ExprSpan(), "an arm names a channel: a variable or a field")
		}
		v := fc.value(a.Chan, nil)
		ct, isChan := v.t.(*types.Chan)
		switch {
		case a.Kind == ast.SelectReady && !isSocket(v.t):
			fc.unfit(a.Chan, v, "a ready arm waits for a Listener or a Conn")
			continue
		case a.Kind != ast.SelectReady && isSocket(v.t):
			fc.errorf(diag.CheckType, a.Chan.ExprSpan(), "an arm waits for a socket with ready, and then reads or accepts itself").Expected = exprString(a.Chan) + " ready -> ..."
			continue
		case a.Kind != ast.SelectReady && !isChan:
			fc.unfit(a.Chan, v, "a select arm waits on a channel")
			continue
		}
		si.Chans[i] = ct
		u := useOf(a.Chan)
		switch a.Kind {
		case ast.SelectReady:
			if u.closed++; u.closed > 1 { // its end makes it ready, so it needs no other arm
				fc.errorf(diag.CheckTask, a.Span, "%s has one ready arm", u.name)
			}
			si.Sockets[i] = v.t
		case ast.SelectClosed:
			if u.closed++; u.closed > 1 {
				fc.errorf(diag.CheckTask, a.Span, "%s has one closed arm", u.name)
			}
		case ast.SelectSend, ast.SelectRecv:
			if u.io++; u.io > 1 {
				fc.errorf(diag.CheckTask, a.Span, "%s already has an arm that sends or receives; a select uses a channel one way", u.name)
			}
			if a.Kind == ast.SelectSend {
				si.SendsTo[u.name] = true
			}
		}
	}
	if timeouts == 0 {
		fc.errorf(diag.CheckClosedArm, x.Span, "a select has a timeout arm: it says what waiting `within` long and finding nothing means").Expected = "timeout -> ..."
	}
	if len(uses) == 0 {
		fc.errorf(diag.CheckTask, x.Span, "a select waits on 1 to %d channels or sockets; this one names none", selectMax)
	} else if len(uses) > selectMax {
		fc.errorf(diag.CheckTask, x.Span, "a select waits on 1 to %d channels or sockets; this one names %d", selectMax, len(uses))
	}
	for _, u := range uses {
		if u.closed == 0 {
			fc.errorf(diag.CheckClosedArm, u.at, "%s has no closed arm: a closed channel is always ready, so the select says what it means", u.name).Expected = u.name + " closed -> ..."
		}
	}
	base := fc.st.clone()
	mark := len(fc.facts)
	var outs []armOut
	for i, a := range x.Arms {
		fc.pushScope()
		switch a.Kind {
		case ast.SelectRecv:
			t := types.Type(invalid)
			if si.Chans[i] != nil {
				t = si.Chans[i].Elem
			}
			if a.Binder != nil {
				bv := fc.newVar(a.Binder.Name, t, false)
				bv.Owned = true
				fc.c.def(fc.x.f, a.Binder, bv)
				si.Binders[i] = bv
			}
		case ast.SelectSend:
			if si.Chans[i] != nil {
				v := fc.value(a.Value, si.Chans[i].Elem)
				if v.root == nil || v.path == "" {
					if v.t != invalid {
						fc.errorf(diag.CheckType, a.Value.Span, "a send arm sends a variable")
					}
				}
				fc.moveFrom(a.Value)
			}
		}
		_, l := fc.arm(a.Body, nil, true)
		fc.popScope()
		outs = append(outs, armOut{fc.endBranch(mark, base, fc.freshBool(), l), val{t: types.Unit}})
	}
	_, leaves := fc.finishArms(outs, nil, true, x.Span)
	return leaves
}
