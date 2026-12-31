package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// Tables, row IDs, views, state and effects (spec 7.3, 10, 11).

type tableLoop struct {
	t    *TableObj
	edit bool
}

// viewInfo is a variable holding a row view. The view is live from start
// until its last use, extended to the end of any loop that contains a use
// but not the binding.
type viewInfo struct {
	v       *Var
	t       *types.Table
	mutable bool
	start   diag.Pos
	end     *diag.Pos // fixed end, for the view bound by a table loop
	uses    []viewUse
}

type viewUse struct {
	pos   diag.Pos
	loops []ast.Span
}

// access is one use of a table other than through a view.
type access struct {
	t     *types.Table
	write bool
	pos   diag.Pos
	sp    ast.Span
	what  string
}

func posLess(a, b diag.Pos) bool {
	return a.Line < b.Line || (a.Line == b.Line && a.Col < b.Col)
}

func posMax(a, b diag.Pos) diag.Pos {
	if posLess(a, b) {
		return b
	}
	return a
}

func spanHas(s ast.Span, p diag.Pos) bool { return !posLess(p, s.Start) && !posLess(s.End, p) }

// ---------------------------------------------------------------- liveness

// tableVars stand for what the solver knows of a table: which IDs are of a row that is
// there, and how many rows there are. A remove, or a call that writes the table, starts
// a new version of the first (spec 10.1), and an insert one of the second only.
type tableVars struct{ rows, size *Var }

// liveFn is the SMT predicate "this ID is live" for table t now.
func (fc *fnCtx) liveFn(t *types.Table) string {
	raw := fc.st.ver[fc.tables[t].rows] + "#live"
	if !fc.declared[raw] {
		fc.declared[raw] = true
		fc.decls = append(fc.decls, fmt.Sprintf("(declare-fun %s (Int) Bool)", q(raw)))
	}
	return q(raw)
}

func (fc *fnCtx) liveFact(t *types.Table, id string) string {
	if id == "" {
		return ""
	}
	return fmt.Sprintf("(%s %s)", fc.liveFn(t), id)
}

// kill ends the liveness of every ID of t proven so far.
func (fc *fnCtx) kill(t *types.Table) { fc.newVersion(fc.tables[t].rows) }

// tableNamed is the table that e names, or nil.
func (fc *fnCtx) tableNamed(e ast.Expr) *TableObj {
	n, ok := e.(*ast.Name)
	if !ok || fc.scope.find(n.Name) != nil {
		return nil
	}
	to, _ := fc.c.lookup(fc.x, n.Name).(*TableObj)
	return to
}

// called is the function that a call not checked yet names, or nil when it is
// something else, a method, say.
func (fc *fnCtx) called(call *ast.Call) *Func {
	var o Object
	switch f := call.Fn.(type) {
	case *ast.Name:
		if fc.scope.find(f.Name) == nil {
			o = fc.c.lookup(fc.x, f.Name)
		}
	case *ast.Member:
		if n, ok := f.X.(*ast.Name); ok && fc.scope.find(n.Name) == nil {
			o, _ = fc.c.lookupIn(fc.x, n.Name, f.Name.Name)
		}
	}
	fn, _ := o.(*Func)
	return fn
}

// ---------------------------------------------------------------- effects

func effectName(o Object) string {
	switch o := o.(type) {
	case *TableObj:
		return o.T.Name
	case *StateObj:
		return o.Name
	}
	return "?"
}

// access records a use of a table or state: it must be covered by the
// function's effect clauses, and must not conflict with a live view.
func (fc *fnCtx) access(o Object, write bool, sp ast.Span, what string) {
	for _, l := range fc.parLogs {
		l.objs = append(l.objs, objUse{o: o, write: write, sp: sp})
	}
	if fc.fn != nil {
		ok := fc.fn.Writes[o] || (!write && fc.fn.Reads[o])
		if !ok {
			kw := "reads"
			if write {
				kw = "writes"
			}
			name := effectName(o)
			if m := objMod(o); m != fc.x.m {
				// The clause to write names m: its use is not one to remove (C031).
				fc.c.markNamed(fc.fn.ClauseFile, lastSeg(m.Name))
				name = lastSeg(m.Name) + "." + name
			}
			fc.errorf(diag.CheckEffect, sp, "%s %s %s, which %s does not declare", what, kw, name, fc.fn.Name).Expected = kw + " " + name
		}
	}
	if fc.fn == nil && fc.test == nil {
		// The first value of a state: the others get theirs before it or after it.
		fc.errorf(diag.CheckEffect, sp, "%s uses %s, which may have no value yet: the first value of a state is made without the others and without tables", what, effectName(o)).Expected = "a function called at the start, which " + effectName(o) + " is ready for"
	}
	if fc.test != nil && fc.fn == nil {
		if fc.test.Touches == nil {
			fc.test.Touches = map[Object]bool{}
		}
		fc.test.Touches[o] = true
	}
	if to, ok := o.(*TableObj); ok {
		fc.accesses = append(fc.accesses, access{t: to.T, write: write, pos: sp.Start, sp: sp, what: what})
	}
}

func objMod(o Object) *Mod {
	switch o := o.(type) {
	case *TableObj:
		return o.Mod
	case *StateObj:
		return o.Mod
	}
	return nil
}

func lastSeg(mod string) string {
	for i := len(mod) - 1; i >= 0; i-- {
		if mod[i] == '.' {
			return mod[i+1:]
		}
	}
	return mod
}

// callEffects applies the effects of calling fn: its clauses must be
// covered by the caller's, and the IDs of tables it writes become stale.
// eff is fn with what the functions do that the call passes it (withCallbacks).
func (fc *fnCtx) callEffects(fn, eff *Func, sp ast.Span) {
	if fc.fn != nil {
		fc.fn.Callees[fn] = true
	}
	if fc.test != nil {
		fc.test.Callees[fn] = true
	}
	for _, o := range sortedObjs(eff.Reads) {
		what := "this call to " + fn.Name + fn.through(o, eff.Writes[o], fc.x.m)
		if fn.Foreign != nil && fn.Foreign.via[o] != nil {
			what += ", from which C may call " + funcLabel(fn.Foreign.via[o], fc.x.m) + ","
		}
		fc.access(o, eff.Writes[o], sp, what)
	}
	for _, o := range sortedObjs(eff.Writes) {
		switch o := o.(type) {
		case *TableObj:
			fc.kill(o.T)
			fc.newVersion(fc.tables[o.T].size)
		case *StateObj:
			fc.forgetState(o)
		}
	}
}

// ---------------------------------------------------------------- views

func (fc *fnCtx) addView(v *Var, start diag.Pos, end *diag.Pos) {
	vt := v.Type.(*types.View)
	fc.views = append(fc.views, &viewInfo{v: v, t: vt.Table, mutable: vt.Mutable, start: start, end: end})
}

func (fc *fnCtx) useView(v *Var, p diag.Pos) {
	for _, vi := range fc.views {
		if vi.v == v {
			var loops []ast.Span
			for _, l := range fc.loops {
				loops = append(loops, l.span)
			}
			vi.uses = append(vi.uses, viewUse{pos: p, loops: loops})
			return
		}
	}
}

func (vi *viewInfo) lastUse() diag.Pos {
	if vi.end != nil {
		return *vi.end
	}
	end := vi.start
	for _, u := range vi.uses {
		p := u.pos
		for _, l := range u.loops {
			if !spanHas(l, vi.start) {
				p = posMax(p, l.End)
				break // the outermost such loop contains the inner ones
			}
		}
		end = posMax(end, p)
	}
	return end
}

// checkViews reports table accesses made while a conflicting view is live
// (spec 10.1): any access during an edit view, a write during a get view.
func (fc *fnCtx) checkViews() {
	for _, a := range fc.accesses {
		for _, vi := range fc.views {
			if vi.t != a.t || !posLess(vi.start, a.pos) {
				continue
			}
			end := vi.lastUse()
			if posLess(end, a.pos) {
				continue
			}
			if !vi.mutable && !a.write {
				continue
			}
			kind := "view"
			if vi.mutable {
				kind = "edit view"
			}
			fc.errorf(diag.CheckView, a.sp, "%s uses table %s while the %s %s is live (until line %d)", a.what, a.t.Name, kind, vi.v.Name, end.Line).Expected = "end the use of " + vi.v.Name + " first"
			break
		}
	}
}

// ---------------------------------------------------------------- tables

// tableRef resolves a name to a table of this module, or nil.
func (fc *fnCtx) tableRef(e ast.Expr) *TableObj {
	n, ok := e.(*ast.Name)
	if !ok || fc.scope.find(n.Name) != nil {
		return nil
	}
	to, ok := fc.c.lookup(fc.x, n.Name).(*TableObj)
	if ok {
		fc.c.info.Refs[n] = to
	}
	return to
}

func (fc *fnCtx) tableMember(x *ast.Member, to *TableObj) val {
	switch x.Name.Name {
	case "len":
		fc.access(to, false, x.Span, to.T.Name+".len")
		return val{t: types.NewInt(0, to.T.Cap), smt: fc.sizeOf(to.T), declared: true}
	case "cap":
		return val{t: types.NewInt(to.T.Cap, to.T.Cap), smt: fmt.Sprint(to.T.Cap)}
	}
	fc.errorf(diag.CheckUnknown, x.Name.Span, "table %s has no member %s", to.T.Name, x.Name.Name)
	return bad()
}

// rowOp is what an operation of a table takes and does (spec 10.1, 10.2).
type rowOp struct {
	arg   string // the label of its argument
	write bool
	rows  bool // puts rows in or takes them out, so that the length changes
	stale bool // takes them out, so that no ID is known to be live after it
}

var tableOps = map[string]rowOp{
	"insert":       {arg: "row", write: true, rows: true},
	"get":          {arg: "id"},
	"edit":         {arg: "id", write: true},
	"at":           {arg: "id"},
	"edit_at":      {arg: "id", write: true},
	"remove":       {arg: "id", write: true, rows: true, stale: true},
	"drop":         {arg: "id", write: true, rows: true, stale: true},
	"find":         {arg: "predicate"},
	"remove_where": {arg: "predicate", write: true, rows: true, stale: true},
}

// tableOp checks a call of an operation of the table to.
func (fc *fnCtx) tableOp(e *ast.Call, f *ast.Member, to *TableObj) val {
	t := to.T
	name := f.Name.Name
	info := &CallInfo{Builtin: "table." + name, Recv: f.X}
	fc.c.info.Calls[e] = info
	op, ok := tableOps[name]
	if !ok {
		fc.errorf(diag.CheckUnknown, f.Name.Span, "table %s has no operation %s", t.Name, name)
		return fc.skipArgs(e)
	}
	args, ok := fc.matchArgs(e, name, []string{op.arg}, true)
	if !ok {
		return fc.skipArgs(e)
	}
	info.Args = args
	a, what := args[0], t.Name+"."+name
	fc.access(to, op.write, e.Span, what)
	if op.rows && slices.ContainsFunc(fc.tableLoops, func(l tableLoop) bool { return l.t == to }) {
		fc.errorf(diag.CheckView, e.Span, "rows cannot be inserted into or removed from %s inside a for over it", t.Name)
	}
	var id val
	switch op.arg {
	case "row":
		fc.value(a, t.Row)
		fc.moveFrom(a)
	case "id":
		id = fc.value(a, t.Id)
	default:
		fc.predicate(t, what, a, op.rows)
	}
	live, before, after := fc.liveFact(t, id.smt), "", ""
	if op.stale {
		fc.kill(t)
		if id.smt != "" {
			fc.assume("(not " + fc.liveFact(t, id.smt) + ")")
		}
	}
	if op.rows {
		before, after = fc.resize(t)
	}
	switch name {
	case "insert":
		r := fc.freshVal(t.Id)
		fc.assume(fc.liveFact(t, r.smt))
		r.t = &types.Result{Val: t.Id, Err: FullEnum}
		added := fc.freshBool()
		fc.guarded(added, []string{fmt.Sprintf("(= %s (+ %s 1))", after, before)},
			[]string{fmt.Sprintf("(= %s %s)", after, before), fmt.Sprintf("(= %s %d)", before, t.Cap)})
		r.okFacts, r.errFacts = []string{added}, []string{"(not " + added + ")"}
		return r
	case "at", "edit_at":
		if id.t != invalid {
			fc.prove(fc.liveFactOrFalse(t, id.smt), diag.ProveLive, a.ExprSpan(),
				fmt.Sprintf("%s is not proven live for %s", exprString(a), what),
				fmt.Sprintf("%s from insert, find, a table loop or a successful get/edit, with no remove or writing call since", exprString(a)))
		}
		return val{t: &types.View{Table: t, Mutable: op.write}}
	case "get", "edit":
		r := val{t: &types.Optional{Elem: &types.View{Table: t, Mutable: op.write}}}
		if live != "" {
			r.okFacts = []string{live}
		}
		return r
	case "remove":
		// It succeeds only on a live ID, and leaves the ID stale either way: a
		// second remove of it fails every time (V009), and with one proven live
		// the else branch is never taken.
		r := val{t: &types.Result{Val: types.Unit, Err: StaleEnum},
			okFacts:  []string{fmt.Sprintf("(= %s (- %s 1))", after, before)},
			errFacts: []string{fmt.Sprintf("(= %s %s)", after, before)}}
		if live != "" {
			r.okFacts, r.errFacts = append(r.okFacts, live), append(r.errFacts, "(not "+live+")")
		}
		return r
	case "drop":
		// remove for a row that may be gone already: it makes sure the row is
		// not there, so it has no failure.
		fc.assume(fmt.Sprintf("(<= (- %s 1) %s %s)", before, after, before))
		return val{t: types.Unit}
	case "find":
		r := fc.freshVal(t.Id)
		fc.assume(fc.liveFact(t, r.smt))
		r.t = &types.Optional{Elem: t.Id}
		r.some = fc.freshBool()
		fc.guarded(r.some, []string{fmt.Sprintf("(>= %s 1)", fc.sizeOf(t))}, nil)
		return r
	}
	r := fc.freshVal(types.NewInt(0, t.Cap)) // of remove_where: how many it removed
	r.declared = true
	fc.assume(fmt.Sprintf("(= %s (- %s %s))", after, before, r.smt))
	fc.assume(fmt.Sprintf("(<= %s %s)", r.smt, before))
	return r
}

// predicate checks e, a condition on the row of t whose columns it names, given to the
// operation what. It is asked for each row and checked once, which is enough as it may
// only read: each time it finds what it found the first. With no row it is not asked at
// all, so what it assumed is not known afterwards. One of an operation that removes the
// rows as it goes may read the row before it, but not the table.
func (fc *fnCtx) predicate(t *types.Table, what string, e ast.Expr, removes bool) {
	mark, was, used := len(fc.facts), fc.st.clone(), len(fc.accesses)
	fc.preds = append(fc.preds, t)
	fc.value(e, types.Bool)
	fc.preds = fc.preds[:len(fc.preds)-1]
	report := func(does string) {
		fc.errorf(diag.CheckOrder, e.ExprSpan(), "the condition of %s is asked for each row and may only read, and this one %s", what, does).Expected = "a let on the line before, or a for over " + t.Name
	}
	if does := fc.effectOf(e, was); does != "" {
		report(does)
	} else if removes && slices.ContainsFunc(fc.accesses[used:], func(a access) bool { return a.t == t }) {
		fc.errorf(diag.CheckOrder, e.ExprSpan(), "the condition of %s is asked while rows are removed, and this one reads %s", what, t.Name).Expected = "a let on the line before that holds what it reads"
	} else if fc.trial == 0 {
		// What a function does that is called there is known once every body is checked.
		x, called := fc.x, fc.calledIn(e)
		fc.c.unseenLater = append(fc.c.unseenLater, func() {
			for _, f := range sortedFuncs(reach(called...)) {
				if f.Sleeps() || f.SocketWait() || fc.c.prog.deedsOf(f).waits {
					report("waits in " + funcLabel(f, x.m))
					return
				}
			}
		})
	}
	fc.facts, fc.st = fc.facts[:mark], was
}

// effectOf says what e, which was just checked, does besides giving a value, or "": what
// it changed or moved since was, how it leaves, or what of the outside it uses.
func (fc *fnCtx) effectOf(e ast.Expr, was state) string {
	if name := unforgotten(was, was, fc.st); name != "" {
		return "changes " + strings.TrimPrefix(name, "state.")
	}
	var moved []string
	for v := range fc.st.moved {
		if _, had := was.ver[v]; had && !was.moved[v] {
			moved = append(moved, v.Name)
		}
	}
	if len(moved) > 0 {
		return "moves " + slices.Min(moved)
	}
	if canLeave(e, false) {
		return "can leave the function or a loop"
	}
	for _, m := range fc.c.madeIn(e) {
		if m.kind != madeGrow {
			return "uses " + m.what
		}
	}
	does := ""
	ast.Walk(e, func(n any) {
		if x, ok := n.(ast.Expr); ok && does == "" {
			t := fc.c.info.Types[x]
			if _, isCap := t.(*types.Capability); isCap && t != invalid {
				does = "uses " + exprString(x)
			}
		}
	})
	return does
}

// canLeave reports whether the code n can go on elsewhere than after it: at a return, a
// fail or a ?, or, when it is in no loop of its own, at a break or a continue.
func canLeave(n any, inLoop bool) bool {
	found := false
	ast.WalkInto(n, func(n any) bool {
		switch n := n.(type) {
		case *ast.FnLit:
			return false // a function of its own
		case *ast.ReturnStmt, *ast.FailStmt:
			found = true
		case *ast.Handled:
			found = found || n.Kind == ast.HandlePropagate
		case *ast.BreakStmt, *ast.ContinueStmt:
			found = found || !inLoop
		case *ast.ForStmt:
			found = found || canLeave(n.Iter, inLoop) || canLeave(n.Body, true)
			return false
		case *ast.WhileStmt:
			found = found || canLeave(n.Cond, inLoop) || canLeave(n.Body, true)
			return false
		}
		return !found
	})
	return found
}

// calledIn lists the functions that e, which was checked, calls itself.
func (fc *fnCtx) calledIn(e ast.Expr) []*Func {
	var out []*Func
	ast.Walk(e, func(n any) {
		if x, ok := n.(*ast.Call); ok {
			if ci := fc.c.info.Calls[x]; ci != nil && ci.Func != nil {
				out = append(out, ci.Func)
			}
		}
	})
	return out
}

func (fc *fnCtx) liveFactOrFalse(t *types.Table, id string) string {
	if id == "" {
		return "false"
	}
	return fc.liveFact(t, id)
}

// column checks `.name` inside a table predicate.
func (fc *fnCtx) column(x *ast.ColumnRef) val {
	if len(fc.preds) == 0 {
		fc.errorf(diag.CheckType, x.Span, ".%s refers to a column, so it is only used inside a table operation", x.Name.Name)
		return bad()
	}
	t := fc.preds[len(fc.preds)-1]
	ft, ok := t.Row.Field(x.Name.Name)
	if !ok {
		fc.errorf(diag.CheckUnknown, x.Name.Span, "table %s has no column %s", t.Name, x.Name.Name)
		return bad()
	}
	v := fc.freshVal(ft)
	v.declared = true
	return v
}

// tableFor checks `for row in t`, `for id, row in t` and `for row in edit t`.
func (fc *fnCtx) tableFor(x *ast.ForStmt, to *TableObj) {
	t := to.T
	fc.c.info.TableLoops[x] = to
	fc.access(to, x.Edit, x.Iter.ExprSpan(), "this loop")
	lp := fc.loopHead(x.Span, x.Body)
	loop := fc.turns(lp, nil, func(loop *loopCtx) {
		fc.pushScope()
		if x.Key != nil {
			kv := fc.newVar(x.Key.Name, t.Id, false)
			fc.c.def(fc.x.f, x.Key, kv)
			fc.assume(fc.liveFact(t, q(fc.st.ver[kv])))
		}
		lv := fc.newVar(x.Var.Name, &types.View{Table: t, Mutable: x.Edit}, false)
		fc.c.def(fc.x.f, &x.Var, lv)
		end := x.Body.Span.End
		fc.addView(lv, x.Body.Span.Start, &end)
		fc.tableLoops = append(fc.tableLoops, tableLoop{to, x.Edit})
		fc.turn(lp, loop, x.Body)
		fc.tableLoops = fc.tableLoops[:len(fc.tableLoops)-1]
		fc.popScope()
	})
	fc.exitLoop(loop, lp)
}
