package check

import (
	"cmp"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// val is the checked form of an expression.
type val struct {
	t        types.Type
	smt      string         // SMT term of an Int or Bool value
	len      string         // SMT term of the length of a collection or text
	elems    string         // SMT array of the elements of a collection of scalars
	some     string         // SMT Bool term: an optional holds a value (smt is that value)
	fields   map[string]val // field values of a record literal
	path     string         // raw symbol of a stable place: a variable or a field of one
	in       *spot          // the element of a collection it is, or is in (element.go)
	root     *Var           // root variable of a place expression
	untyped  bool           // an integer literal, or arithmetic on literals only
	declared bool           // the type comes from a declaration, not from arithmetic
	okFacts  []string       // facts that hold when a fallible value succeeds
	errFacts []string       // facts that hold when it fails
	cpp      *cppTerm       // C++ of the value, set only when a clause is translated for a run-time test
}

// content is what the solver knows of x, as a value of type t: that of an optional and
// of what is in it are the same.
func (x val) content(t types.Type) val {
	return val{t: t, smt: x.smt, len: x.len, elems: x.elems, fields: x.fields, path: x.path, in: x.in}
}

// state is the part of the checker's knowledge that differs between paths.
type state struct {
	ver    map[*Var]string // raw SMT symbol of each variable's current version
	uninit map[*Var]bool   // variables declared without a value and not yet set
	moved  map[*Var]bool   // variables whose value was moved out
	// pending holds the variables whose task may still be running: not
	// joined on some path (C027).
	pending map[*Var]bool
}

func newState() state {
	return state{ver: map[*Var]string{}, uninit: map[*Var]bool{}, moved: map[*Var]bool{}, pending: map[*Var]bool{}}
}

func (s state) clone() state {
	return state{ver: maps.Clone(s.ver), uninit: maps.Clone(s.uninit), moved: maps.Clone(s.moved), pending: maps.Clone(s.pending)}
}

type scope struct {
	parent *scope
	names  map[string]*Var
}

func (s *scope) find(name string) *Var {
	for ; s != nil; s = s.parent {
		if v, ok := s.names[name]; ok {
			v.Used = true
			return v
		}
	}
	return nil
}

type loopCtx struct {
	parallel bool // a parallel for, which break and continue do not leave
	hasBreak bool
	span     ast.Span
	ctr      string // SMT symbol of the implicit counter of a for loop, or ""
	backs    []edge // paths back to the head: the end of the body and continues
	breaks   []edge // paths out through a break
}

type fnCtx struct {
	floatless map[string]floatless // facts without floats, by the fact (nofloats.go)
	c         *checker
	x         ctx
	// wide is above zero inside the argument of narrow, where arithmetic
	// is exact up to 127 bits: narrow(a * b) is the checked product.
	wide int
	// anyCap is set for a slice that a View reads in place, so that no
	// time goes to finding its smallest capacity.
	anyCap bool
	parts  *operands // the expression whose parts are being checked (order.go)
	fn     *Func
	test   *Test
	// untranslatable holds the ensures clauses validateEnsures reported;
	// every other clause must translate at each return.
	untranslatable map[ast.Expr]bool
	result         types.Type
	err            *types.Enum
	scope          *scope
	nvars          int
	loops          []*loopCtx

	decls     []string
	declared  map[string]bool
	facts     []string
	st        state
	nver      map[*Var]int
	fresh     int
	entry     map[*Var]string
	nonlinear bool // a fact or goal multiplies or divides two variables
	trial     int  // the trial run this is in (try), 0 outside of one
	trials    int  // how many such runs there were
	frame     int64
	stateVars map[*StateObj]*Var
	tables    map[*types.Table]tableVars
	hidden    int // how many of these variables there are

	preds      []*types.Table // tables whose rows `.name` refers to, innermost last
	tableLoops []tableLoop    // enclosing for loops over tables
	views      []*viewInfo    // row views bound in this function
	accesses   []access       // table accesses, checked against live views at the end

	parLogs  []*parLog // what each parallel loop around this code does, innermost last
	inBody   int       // how many bodies of parallel loops this is in
	inSecond int       // and how many second blocks

	blocks []int // for each enclosing block, innermost last, len(loops) when it began

	tasks    []taskVar       // the variables that hold a task, to be joined (C027)
	joinSeen map[string]bool // unjoined tasks already reported
}

func (c *checker) newFnCtx(x ctx) *fnCtx {
	return &fnCtx{
		c:         c,
		x:         x,
		scope:     &scope{names: map[string]*Var{}},
		declared:  map[string]bool{},
		st:        newState(),
		nver:      map[*Var]int{},
		stateVars: map[*StateObj]*Var{},
		tables:    map[*types.Table]tableVars{},
	}
}

func (c *checker) checkFunc(fn *Func) {
	d := fn.Decl
	if d.Body == nil {
		return
	}
	fc := c.newFnCtx(fn.ctx())
	fc.fn = fn
	fc.initHidden()
	fc.result = fn.Result
	fc.err = fn.Err
	fc.params(fn)
	fc.entry = map[*Var]string{}
	for v, s := range fc.st.ver {
		fc.entry[v] = s
	}
	for _, r := range fn.Requires {
		if t, ok := fc.clauseSMT(r, fc.ownEnv(nil, true)); ok {
			fc.assume(t)
		}
	}
	fc.validateEnsures()
	leaves := fc.checkBlockStmts(d.Body)
	if !leaves {
		if fn.Result != types.Unit {
			c.errorf(diag.CheckReturn, fn.File, ast.Span{Start: d.Body.Span.End, End: d.Body.Span.End}, "%s must end with return", fn.Name).Expected = "return <" + fn.Result.String() + ">"
		} else {
			fc.checkSetParamsInit(d.Body.Span)
			fc.proveEnsures(nil, d.Body.Span)
		}
	}
	fc.checkViews()
	fn.NumVars = fc.nvars
	fn.Frame = fc.frame + 64
	fn.Checked = true
}

// params declares the parameters of fn as the variables of its body.
func (fc *fnCtx) params(fn *Func) {
	c, d := fc.c, fn.Decl
	for i, p := range fn.Params {
		v := fc.newVar(p.Name, p.Type, p.Mode == ast.ModeInout || p.Mode == ast.ModeSet)
		if n := sizeOf(p.Type); n > 16 {
			fc.frame -= n - 8 // passed by reference: the value is the caller's
		}
		v.Param = true
		v.Mode = p.Mode
		v.Owned = p.Mode == ast.ModeSink
		p.Var = v
		if i >= len(d.Params) {
			continue // what a function passed here names
		}
		c.def(fn.File, &d.Params[i].Name, v)
		c.defs[len(c.defs)-1].fn = fn
		if isTask(p.Type) {
			if isGroup(p.Type) && p.Mode == ast.ModeInout {
				continue // it starts tasks in the group, which the caller joins
			}
			if p.Mode != ast.ModeSink {
				c.errorf(diag.CheckTask, fn.File, d.Params[i].Name.Span, "a %s parameter is taken as sink: whoever holds a task joins it", p.Type)
			} else {
				fc.holdTask(v, d.Params[i].Name.Span)
			}
		}
		if p.Mode == ast.ModeSet {
			fc.st.uninit[v] = true
		}
	}
}

func (c *checker) checkTest(t *Test) {
	fc := c.newFnCtx(ctx{m: t.Mod, f: t.File})
	fc.test = t
	fc.initHidden()
	t.Callees = map[*Func]bool{}
	fc.result = types.Unit
	fc.checkBlockStmts(t.Decl.Body)
	fc.checkViews()
	t.NumVars = fc.nvars
	t.Frame = fc.frame + 64
}

func (fc *fnCtx) errorf(code string, sp ast.Span, format string, args ...any) *diag.Diagnostic {
	return fc.c.errorf(code, fc.x.f, sp, format, args...)
}

// ---------------------------------------------------------------- variables

func (fc *fnCtx) newVar(name string, t types.Type, mutable bool) *Var {
	v := &Var{Name: name, Type: t, Mutable: mutable, ID: fc.nvars}
	fc.nvars++
	fc.frame += sizeOf(t)
	if name != "_" {
		fc.scope.names[name] = v
	}
	fc.newVersion(v)
	return v
}

func (fc *fnCtx) pushScope() { fc.scope = &scope{parent: fc.scope, names: map[string]*Var{}} }
func (fc *fnCtx) popScope()  { fc.scope = fc.scope.parent }

// What the solver calls things. One body or test is one fnCtx, whose declarations no other
// sees, so a name has to be the only one there; two things of one name would be equal to
// the solver, and what is known of one a false proof about the other.
//
//   - n.3.2 is version 2 of the variable n: no two variables have its ID 3. An instance
//     of a generic and a function literal are bodies of their own, what a literal
//     captures is a parameter of it, and each block of a parallel for has new variables.
//   - n.3.2~7 is a version made in trial 7. Trials give IDs back, and no two of them
//     have a number, one in another neither.
//   - state.s.-1.2 is a version of a state. The states and the tables of all modules have
//     IDs, below 0 (hiddenVar).
//   - ~4, ~r4, ~g4 and ~k4 are unknown values, results, Bools and counters of loops, all
//     counted by fresh, which no trial sets back. describe(x) is one, new at each call.
//   - "the size of t.-3.2" is a version of the length of a table, and "the rows of
//     t.-2.2#live" the predicate that a row ID is live.
//   - fn:m.f#5 is the function f in a clause or a body: #5 is the instance, of all in the
//     program, and a literal has such a number too.
//   - "const m.K" is a constant, and p:n a parameter where only clauses are read.
//   - After any of these, /f is a field, #len, #at and #some a length, the elements and
//     whether an optional holds something, ? what is in an optional of an optional, #el/f
//     the field f of all elements. No name in a program has these characters.
//   - A comparison of floats is named by its text (nofloats.go): the same is the same.

// nextSym names the next version of v. What a trial run declares stays declared,
// and rests on what it assumed: the run that proves has symbols of its own.
func (fc *fnCtx) nextSym(v *Var) string {
	fc.nver[v]++
	raw := fmt.Sprintf("%s.%d.%d", v.Name, v.ID, fc.nver[v])
	if fc.trial > 0 {
		raw = fmt.Sprintf("%s~%d", raw, fc.trial)
	}
	return raw
}

// newVersion gives v a fresh SMT symbol, declared with its type's range.
func (fc *fnCtx) newVersion(v *Var) {
	raw := fc.nextSym(v)
	fc.declareSym(raw, v.Type)
	if types.Edited(v.Type) && fc.nver[v] == 1 {
		v.first = raw
	} else if types.Edited(v.Type) {
		// Whatever writes its elements, its length stays the first one.
		first := q(v.first + "#len")
		fc.decls = append(fc.decls, fmt.Sprintf("(assert (= %s %s))", q(raw+"#len"), first))
	}
	fc.st.ver[v] = raw
}

func q(raw string) string { return "|" + raw + "|" }

// declareSym declares the SMT symbols of a value of type t named raw: the
// value itself for Int and Bool, its length for collections and text.
func (fc *fnCtx) declareSym(raw string, t types.Type) {
	if fc.declared[raw] {
		return
	}
	fc.declared[raw] = true
	declare := func(sym, sort string) {
		fc.decls = append(fc.decls, fmt.Sprintf("(declare-const %s %s)", q(sym), sort))
	}
	always := func(format string, args ...any) {
		fc.decls = append(fc.decls, "(assert "+fmt.Sprintf(format, args...)+")")
	}
	switch t := t.(type) {
	case *types.Int:
		declare(raw, "Int")
		// A trial run, which assumes its obligations, can give c % 0 a range
		// with nothing in it. Declared, that would be false everywhere, and
		// prove anything (found by blaise fuzz).
		if t.Lo.Cmp(t.Hi) <= 0 {
			always("(<= %s %s %s)", smtInt(t.Lo), q(raw), smtInt(t.Hi))
		}
	case types.Basic:
		if t == types.Bool {
			declare(raw, "Bool")
		} else if s := fpSort(t); s != "" {
			declare(raw, s)
		}
	case *types.Coll:
		declare(raw+"#len", "Int")
		if t.Kind == types.KindArray {
			always("(= %s %d)", q(raw+"#len"), t.Cap)
		} else {
			always("(<= 0 %s %d)", q(raw+"#len"), t.Cap)
		}
		if s := scalarSort(t.Elem); s != "" {
			declare(raw+"#at", "(Array Int "+s+")")
		}
	case *types.Optional:
		declare(raw+"#some", "Bool")
		if in := inside(raw, t); in != raw {
			fc.declareSym(in, t.Elem)
			return
		}
		fc.declared[raw] = false
		fc.declareSym(raw, t.Elem)
	case *types.Text:
		declare(raw+"#len", "Int")
		always("(<= 0 %s %d)", q(raw+"#len"), t.Max)
	case *types.RowId:
		declare(raw, "Int")
	}
}

// inside is the symbol of what is in the optional at raw. It is raw as well, or both
// would have the same #some, when an optional is in it.
func inside(raw string, t *types.Optional) string {
	if _, nested := t.Elem.(*types.Optional); nested {
		return raw + "?"
	}
	return raw
}

// scalarSort is the SMT sort of a value of type t, or "" when the solver
// does not track its value.
func scalarSort(t types.Type) string {
	switch u := t.(type) {
	case *types.Int, *types.RowId:
		return "Int"
	case types.Basic:
		if u == types.Bool {
			return "Bool"
		}
	}
	return ""
}

func smtInt(v *big.Int) string {
	if v.Sign() < 0 {
		return "(- " + new(big.Int).Neg(v).String() + ")"
	}
	return v.String()
}

// symVal returns the value held at the SMT symbol raw.
func (fc *fnCtx) symVal(raw string, t types.Type) val {
	fc.declareSym(raw, t)
	v := val{t: t, path: raw, declared: true}
	switch u := t.(type) {
	case *types.Int, *types.RowId:
		v.smt = q(raw)
	case types.Basic:
		if u == types.Bool || fpSort(u) != "" {
			v.smt = q(raw)
		}
	case *types.Coll:
		v.len = q(raw + "#len")
		if scalarSort(u.Elem) != "" {
			v.elems = q(raw + "#at")
		}
	case *types.Text:
		v.len = q(raw + "#len")
	case *types.Optional:
		inner := fc.symVal(inside(raw, u), u.Elem)
		v.smt, v.len, v.elems = inner.smt, inner.len, inner.elems
		v.some = q(raw + "#some")
	}
	return v
}

// freshPlace is an unknown value of type t that keeps a symbol path, so
// the fields of a record result can be named.
func (fc *fnCtx) freshPlace(t types.Type) val {
	fc.fresh++
	v := fc.symVal(fmt.Sprintf("~r%d", fc.fresh), t)
	v.declared = true
	return v
}

// field is the value of field name (of type ft) of the record value x.
func (fc *fnCtx) field(x val, name string, ft types.Type) val {
	if f, ok := x.fields[name]; ok {
		return f
	}
	if x.path != "" {
		v := fc.symVal(x.path+"/"+name, ft)
		v.root = x.root
		return v
	}
	if x.in != nil {
		v := fc.at(x.in.field(name), ft)
		v.root = x.root
		return v
	}
	v := fc.freshVal(ft)
	v.declared = true
	return v
}

// equate gives the facts saying that the value at symbol raw, of type t,
// equals x, as far as the solver tracks either.
func (fc *fnCtx) equate(raw string, t types.Type, x val) []string {
	var out []string
	eq := func(a, b string) {
		if a != "" && b != "" {
			out = append(out, fmt.Sprintf("(= %s %s)", a, b))
		}
	}
	switch u := t.(type) {
	case *types.Int, *types.RowId:
		eq(q(raw), x.smt)
	case types.Basic:
		if u == types.Bool || fpSort(u) != "" {
			eq(q(raw), x.smt)
		}
	case *types.Coll:
		eq(q(raw+"#len"), x.len)
		if scalarSort(u.Elem) != "" {
			eq(q(raw+"#at"), x.elems)
		}
	case *types.Text:
		eq(q(raw+"#len"), x.len)
	case *types.Optional:
		fc.declareSym(raw, t)
		eq(q(raw+"#some"), x.some)
		out = append(out, fc.equate(inside(raw, u), u.Elem, x.content(u.Elem))...)
	case *types.Record:
		if x.fields == nil && x.path == "" && x.in == nil {
			return nil
		}
		for _, f := range u.Fields {
			fc.declareSym(raw+"/"+f.Name, f.Type)
			out = append(out, fc.equate(raw+"/"+f.Name, f.Type, fc.field(x, f.Name, f.Type))...)
		}
	}
	return out
}

// freshVal is an unknown value of type t.
func (fc *fnCtx) freshVal(t types.Type) val {
	fc.fresh++
	v := fc.symVal(fmt.Sprintf("~%d", fc.fresh), t)
	v.path = ""
	v.declared = false
	return v
}

func (fc *fnCtx) freshBool() string {
	fc.fresh++
	raw := fmt.Sprintf("~g%d", fc.fresh)
	fc.declareSym(raw, types.Bool)
	return q(raw)
}

// varVal is the current value of a variable.
func (fc *fnCtx) varVal(v *Var) val {
	r := fc.symVal(fc.st.ver[v], v.Type)
	r.root = v
	return r
}

// ---------------------------------------------------------------- facts

// assume adds the fact f, which must be so whenever the program is here: a false
// one proves anything. The solver is given one for what a term is (the quotient of
// a division, the length after a push: beside the term), and where paths meet or
// begin. These last are all of them, each with what makes it so.
//
//   - A branch (if, the arms of a match and of a select, the sides of && and ||,
//     the else of a failure) has its own test, and that no branch before it was
//     taken. Tests have no effect once asked: the state of the branch is the one
//     after the test (cond, matchExpr, logical).
//   - After branches (join) each one's facts hold under its guard, and one guard
//     holds, since a branch that is not taken has another in its place. One that
//     leaves is not among them; a break or a continue took its facts to an edge.
//   - At the head of a loop nothing is known of what a turn may change, condition
//     and bounds included (changedIn), save the
//     invariants that hold at the entry and after every turn (infer).
//   - After a loop without a break, its condition was false, as it was left by its
//     last test, or its counter is at the end; with one, only the invariants that
//     each way out keeps (exitLoop). What a way out moved is moved.
//   - A trial run of a loop takes its obligations as met: try drops its facts,
//     its symbols have a suffix of their own, and the last run proves them all. What
//     is a question and no obligation is asked in a trial too (holds).
//   - After an obligation that failed the program is refused, so what follows may
//     take it as met.
//   - After a call, its ensures: proven at each return of the callee. Before the
//     body of a function, its requires: proven at each call.
//   - In the parts of a parallel for, where a part starts and ends: what the runtime
//     cuts (partVars). After it, that all of them ran.
//   - A row that a for, an insert or a find gave is live, until its table changes
//     (kill).
func (fc *fnCtx) assume(f string) {
	if f != "" && f != "true" {
		fc.facts = append(fc.facts, f)
	}
}

// prove reports whether the current facts imply goal. On failure it
// reports a diagnostic with code, unless code is empty.
func (fc *fnCtx) prove(goal string, code string, sp ast.Span, msg string, expected string) bool {
	if goal == "true" || fc.trial > 0 {
		return true // a trial run assumes its obligations; the final run proves them
	}
	if fc.c.solver == nil {
		if code != "" {
			d := fc.errorf(code, sp, "%s (no solver available to prove it)", msg)
			d.Expected = expected
		}
		return false
	}
	ans, err := fc.c.solver.Check(fc.decls, fc.facts, goal, fc.limit())
	if err != nil {
		return fc.unanswered(err, sp)
	}
	ok := ans == Proven
	if ok && fc.c.solver.proved != nil {
		fc.c.solver.proved(fc, sp)
	}
	if !ok && code != "" {
		if ans == Unknown {
			msg += " (the solver gave up)"
		}
		d := fc.errorf(code, sp, "%s", msg)
		d.Expected = expected
	}
	return ok
}

// unanswered is what is taken for the answer when the solver fails: yes. The program
// is refused for it (V007), and a no would say more of the program than is known. It
// is reported once, at the very end (noMoreQuestions): a trial run leaves no
// diagnostics.
func (fc *fnCtx) unanswered(err error, sp ast.Span) bool {
	if fc.c.unanswered == nil {
		fc.c.unanswered = func() { fc.errorf(diag.ProveSolver, sp, "the solver failed: %v", err) }
	}
	return true
}

// here is the function or the test that is checked, for a question of no line.
func (fc *fnCtx) here() ast.Span {
	switch {
	case fc.fn != nil:
		return fc.fn.Decl.Name.Span
	case fc.test != nil:
		return fc.test.Decl.Span
	}
	return ast.Span{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: 1, Col: 1}}
}

// branch is the knowledge at the end of one path through a branching
// construct.
type branch struct {
	guard  string
	facts  []string
	st     state
	leaves bool
}

// endBranch captures the facts and state since mark, then restores the
// facts to mark and the state to base.
func (fc *fnCtx) endBranch(mark int, base state, guard string, leaves bool) branch {
	b := branch{guard: guard, facts: slices.Clone(fc.facts[mark:]), st: fc.st, leaves: leaves}
	fc.facts = fc.facts[:mark]
	fc.st = base.clone()
	return b
}

// join merges branches into the current knowledge. It reports whether
// every branch leaves.
func (fc *fnCtx) join(bs []branch) bool {
	var live []branch
	for _, b := range bs {
		if !b.leaves {
			live = append(live, b)
		}
	}
	switch len(live) {
	case 0:
		return true
	case 1:
		fc.facts = append(fc.facts, live[0].facts...)
		fc.st = live[0].st
		return false
	}
	merged := live[0].st.clone()
	eqs := make([][]string, len(live))
	// In the order of byVar, and not of a map: the same program asks the solver the same
	// questions each time, which the cache then knows, and a proof does not fail in one
	// run only. A variable that a branch does not have is out of scope.
	for _, v := range slices.SortedFunc(maps.Keys(live[0].st.ver), byVar) {
		first := live[0].st.ver[v]
		same, everywhere := true, true
		for _, b := range live[1:] {
			s, ok := b.st.ver[v]
			same, everywhere = same && s == first, everywhere && ok
		}
		if !everywhere {
			delete(merged.ver, v)
		} else if !same {
			now := fc.nextSym(v)
			fc.declareSym(now, v.Type)
			merged.ver[v] = now
			for i, b := range live {
				eqs[i] = append(eqs[i], fc.equate(now, v.Type, fc.symVal(b.st.ver[v], v.Type))...)
			}
		}
	}
	for _, b := range live[1:] {
		for v := range b.st.uninit {
			merged.uninit[v] = true
		}
		for v := range b.st.moved {
			merged.moved[v] = true
		}
		for v := range b.st.pending {
			merged.pending[v] = true
		}
	}
	var guards []string
	for i, b := range live {
		parts := slices.Concat(b.facts, eqs[i])
		g := b.guard
		if g == "" {
			g = fc.freshBool()
		}
		guards = append(guards, g)
		if len(parts) > 0 {
			fc.assume(fmt.Sprintf("(=> %s (and true %s))", g, strings.Join(parts, " ")))
		}
	}
	fc.assume("(or " + strings.Join(guards, " ") + ")")
	fc.st = merged
	return false
}

func byVar(a, b *Var) int { return cmp.Or(cmp.Compare(a.ID, b.ID), cmp.Compare(a.Name, b.Name)) }

func (fc *fnCtx) havoc(vs []*Var) {
	for _, v := range vs {
		fc.newVersion(v)
	}
}

// checkSetParamsInit reports set parameters not initialised on a path that
// returns.
func (fc *fnCtx) checkSetParamsInit(sp ast.Span) {
	if fc.fn == nil {
		return
	}
	for _, p := range fc.fn.Params {
		if p.Mode == ast.ModeSet && fc.st.uninit[p.Var] {
			fc.errorf(diag.CheckUninit, sp, "set parameter %s is not initialised on this path", p.Name)
		}
	}
}
