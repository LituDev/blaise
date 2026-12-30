// Function bodies: the per-function emitter and statements.

package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/token"
	"github.com/LituDev/blaise/internal/types"
)

type fnEm struct {
	e       *emitter
	info    *check.Info
	li      *tree // what is made of it
	light   bool  // it is the version of fn for light tasks
	tmp     int
	fn      *check.Func // nil in a test
	file    string
	result  types.Type
	errT    *types.Enum
	changed []any    // the variables and tables written so far (place, calls, tableOp)
	rows    []string // the row a column reference (.name) reads, innermost last

	wide  map[*check.Var]bool // locals declared 64 bits wide (wide.go)
	fresh map[string]bool     // temporaries that hold a value nothing else names
}

// begin starts a function or test body.
func (f *fnEm) begin(body *ast.Block) { f.wide = f.wideVars(body) }

func (f *fnEm) newTmp() string {
	f.tmp++
	return mark(f.li.sym(fmt.Sprintf("t%d_", f.tmp)).name)
}

// newValue is a temporary for a value that nothing else names.
func (f *fnEm) newValue() string {
	return f.alone(f.newTmp())
}

// alone notes that nothing else names the value of the temporary tmp.
func (f *fnEm) alone(tmp string) string {
	if f.fresh == nil {
		f.fresh = map[string]bool{}
	}
	f.fresh[tmp] = true
	return tmp
}

// isTmp reports whether s is exactly a temporary made by newTmp.
func isTmp(s string) bool {
	s = bareRef(s)
	if len(s) < 3 || s[0] != 't' || s[len(s)-1] != '_' {
		return false
	}
	for _, c := range s[1 : len(s)-1] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (f *fnEm) where(sp ast.Span) string {
	return cquote(fmt.Sprintf("%s:%d", f.file, sp.Start.Line))
}

// site is a reference to the counter of one hidden-event site (bz::Site),
// created on first use.
func (f *fnEm) site(sp ast.Span, kind string) string {
	where := cquote(fmt.Sprintf("%s:%d:%d", f.file, sp.Start.Line, sp.Start.Col))
	return fmt.Sprintf("[]() -> bz::Site& { static constinit bz::Site s{%s, bz::Hid::%s}; return s; }()", where, kind)
}

func (f *fnEm) body(stmts []ast.Stmt) {
	for _, s := range stmts {
		f.stmt(s)
	}
}

func (f *fnEm) stmt(s ast.Stmt) {
	switch x := s.(type) {
	case *ast.Block:
		f.openBlock()
		f.body(x.Stmts)
		f.close()
	case *ast.LetStmt:
		f.bindStmt(&x.Name, x.Value)
	case *ast.VarStmt:
		if x.Value == nil {
			v := f.info.Defs[&x.Name]
			f.decl(f.localType(v)+" ", v.Type, f.localType(v), f.name(v), "", refNone)
			return
		}
		f.bindStmt(&x.Name, x.Value)
	case *ast.AssignStmt:
		tt := f.info.Types[x.Target]
		target := f.place(x.Target) // found before the value is made (spec 6.1.1)
		if lit, ok := x.Value.(*ast.ArrayLit); ok && x.Op == token.Assign && f.fillList(target, lit, tt) {
			return
		}
		var val string
		if bin, ok := f.info.Compounds[x]; ok {
			val = f.conv(f.expr(bin), f.info.Types[bin], tt, false)
		} else {
			val = f.value(x.Value, tt)
		}
		if n, ok := x.Target.(*ast.Name); ok {
			if v, ok := f.info.Refs[n].(*check.Var); ok {
				val = f.local(v, val)
			}
		}
		f.assign(target, val)
	case *ast.ReturnStmt:
		f.returnStmt(x)
	case *ast.FailStmt:
		if x.Value == nil {
			f.leave(leaveReturn, "", fmt.Sprintf("bz::test_fail(%s, \"fail\")", f.where(x.Span)))
			return
		}
		f.leave(leaveReturn, "", fmt.Sprintf("bz::Fail<%s>{%s}", ctype(f.errT), f.value(x.Value, f.errT)))
	case *ast.BreakStmt:
		f.leave(leaveBreak, "", "")
	case *ast.ContinueStmt:
		f.leave(leaveContinue, "", "")
	case *ast.ExpectStmt:
		c := f.value(x.Cond, types.Bool)
		f.leave(leaveReturn, "!("+c+")", fmt.Sprintf("bz::test_fail(%s, \"expect failed\")", f.where(x.Span)))
	case *ast.ForStmt:
		f.forStmt(x)
	case *ast.ParallelStmt:
		f.parallelStmt(x)
	case *ast.WhileStmt:
		f.whileStmt(x)
	case *ast.ExprStmt:
		f.into(x.X, "", nil)
	case *ast.SelectStmt:
		f.selectStmt(x)
	default:
		f.line("bz::trap(\"statement not supported\");")
	}
}

func (f *fnEm) bindStmt(name *ast.Ident, value ast.Expr) {
	v := f.info.Defs[name]
	if v == nil || isNever(f.info.Types[value]) {
		f.into(value, "", nil)
		return
	}
	val := f.local(v, f.value(value, v.Type))
	if tmp := returned(val); f.fresh[tmp] && !byValue(v.Type) && types.Identical(f.info.Types[value], v.Type) {
		// The temporary becomes the variable: a copy of a record of a few MB would
		// be 1,000 pages more for the system to find.
		s := f.li.sym(bareRef(tmp))
		s.name = varName(v)
		f.li.syms[s.name] = s
		return
	}
	ref := refNone
	if _, isView := v.Type.(*types.View); isView {
		ref = refPlace
	}
	f.decl(f.localType(v)+" ", v.Type, f.localType(v), f.name(v), val, ref)
}

func (f *fnEm) returnStmt(x *ast.ReturnStmt) {
	switch {
	case f.fn == nil:
		f.leave(leaveReturn, "", "true")
	case f.errT != nil:
		rt := resultType(f.fn)
		if x.Value == nil {
			f.leave(leaveReturn, "", rt+"::okv(bz::Unit{})")
			return
		}
		if _, ok := f.info.Types[x.Value].(*types.Result); ok {
			f.leave(leaveReturn, "", f.expr(x.Value))
			return
		}
		f.leave(leaveReturn, "", fmt.Sprintf("%s::okv(%s)", rt, f.value(x.Value, f.result)))
	case x.Value == nil:
		f.leave(leaveReturn, "", "")
	case byRef(f.fn) && !f.light:
		f.line("r_out = %s;", f.value(x.Value, f.result))
		f.line("return;")
	default:
		f.leave(leaveReturn, "", returned(f.value(x.Value, f.result)))
	}
}

func moved(s string) string { return "std::move(" + s + ")" }

// once is s, moved when it is a temporary: that is read once.
func once(s string) string {
	if isTmp(s) {
		return moved(s)
	}
	return s
}

// returned drops the std::move value() puts around a temporary holding a
// handle: `return t1_;` already moves a local, and the explicit move would
// stop copy elision (clang's -Wpessimizing-move).
func returned(s string) string {
	if in, ok := strings.CutPrefix(s, "std::move("); ok && strings.HasSuffix(in, ")") && isIdent(bareRef(in[:len(in)-1])) {
		return in[:len(in)-1]
	}
	return s
}

// failReturn leaves the function with the error err (a C++ expression of
// type errType), or fails the test, if cond holds.
func (f *fnEm) failReturn(cond, err string, sp ast.Span) {
	switch {
	case f.fn == nil:
		f.leave(leaveReturn, cond, fmt.Sprintf("bz::test_fail(%s, \"failed\")", f.where(sp)))
	case f.errT == nil:
		f.line("if (%s) bz::trap(\"failure in an infallible function\");", cond)
	default:
		f.leave(leaveReturn, cond, fmt.Sprintf("bz::Fail<%s>{%s}", ctype(f.errT), err))
	}
}

func (f *fnEm) forStmt(x *ast.ForStmt) {
	if to, ok := f.info.TableLoops[x]; ok {
		f.tableFor(x, to)
		return
	}
	if r, ok := x.Iter.(*ast.RangeExpr); ok {
		f.rangeFor(x, r)
		return
	}
	c, k := f.newTmp(), f.newTmp()
	it := f.info.Types[x.Iter]
	var walked *node // of a collection that may have to be copied
	iter := ""
	if x.Edit {
		f.decl("auto& ", it, ctype(it), c, f.place(x.Iter), refPlace)
	} else {
		iter = f.expr(x.Iter)
		walked = f.decl("const auto& ", it, ctype(it), c, iter, f.placeOf(x.Iter, iter))
	}
	before := len(f.changed)
	f.openFor("std::size_t", k, "0", fmt.Sprintf("%s < %s.len; ++%s", k, c, k))
	v := f.info.Defs[&x.Var]
	el := fmt.Sprintf("%s.data[%s]", c, k)
	switch {
	case x.Edit:
		f.decl("auto& ", v.Type, ctype(v.Type), f.name(v), el, refPlace)
	case !byValue(v.Type):
		// The collection walked cannot change (it is kept, or a copy), so a
		// reference reads the same value a copy would.
		f.decl("const "+ctype(v.Type)+"& ", v.Type, ctype(v.Type), f.name(v), el, refPlace)
	default:
		f.variable(v.Type, f.name(v), el)
	}
	f.loopBody(x)
	if walked != nil && !types.Lent(it) && !f.keeps(x.Iter, f.changed[before:]) {
		// Walk a copy taken at entry, as value semantics require and as the
		// checker assumes (it bounds the iterations by the length at entry).
		f.declAt(walked, "const auto ", it, ctype(it), c, iter, refNone)
	}
}

// loopBody emits the rest of a loop whose variable is declared, and closes it.
func (f *fnEm) loopBody(x *ast.ForStmt) {
	f.body(x.Body.Stmts)
	f.close()
}

// rangeFor counts over r.
func (f *fnEm) rangeFor(x *ast.ForStmt, r *ast.RangeExpr) {
	v := f.info.Defs[&x.Var]
	lo, hi := f.value(r.Lo, nil), f.value(r.Hi, nil)
	i, end := f.newTmp(), f.newTmp()
	cmp := "<"
	if r.Inclusive {
		cmp = "<="
	}
	ct, wrap := "bz::i128", "bz::I"
	if loopFits64(f.info.Types[r.Lo], f.info.Types[r.Hi], r.Inclusive) {
		ct, wrap = "std::int64_t", "bz::L"
	}
	f.decl("const "+ct+" ", nil, ct, end, wrap+"("+hi+")", refNone)
	f.openFor(ct, i, wrap+"("+lo+")", fmt.Sprintf("%s %s %s; ++%s", i, cmp, end, i))
	f.variable(v.Type, f.name(v), fmt.Sprintf("static_cast<%s>(%s)", ctype(v.Type), i))
	f.loopBody(x)
}

// keeps reports whether the collection that a loop walks stays as it is while
// the loop's body changes the variables and tables changed.
func (f *fnEm) keeps(iter ast.Expr, changed []any) bool {
	if root := f.rootVar(iter); root != nil {
		// A row may change through another view of it.
		view, isView := root.Type.(*types.View)
		return !slices.Contains(changed, any(root)) && !(isView && slices.Contains(changed, any(view.Table)))
	}
	call, isCall := iter.(*ast.Call)
	if !isCall {
		// A state that the function does not write stays as it is.
		so, isState := f.info.Root(iter).(*check.StateObj)
		return isState && f.fn != nil && !f.fn.Writes[so]
	}
	// A temporary; but copy(xs) is emitted as xs itself.
	ci := f.info.Calls[call]
	return ci == nil || ci.Builtin != "copy"
}

func (f *fnEm) whileStmt(x *ast.WhileStmt) {
	f.openWhile()
	binds := f.cond(x.Cond, func(test string) { f.leave(leaveBreak, "!("+test+")", "") })
	binds()
	f.body(x.Body.Stmts)
	f.close()
}

// cond evaluates an if/while condition, passes the C++ test to emit, and
// returns the function declaring the pattern's bindings.
func (f *fnEm) cond(c ast.Cond, emit func(test string)) func() {
	if c.Pat == nil {
		emit(unparen(f.value(c.X, types.Bool)))
		return func() {}
	}
	s := f.subject(c.X)
	test, binds := f.pat(c.Pat, s, f.info.Types[c.X])
	emit(unparen(test))
	return binds
}

// subject names the value of e, which patterns are tried against.
func (f *fnEm) subject(e ast.Expr) string {
	s, t, v := f.newTmp(), f.info.Types[e], f.expr(e)
	if o, ok := t.(*types.Optional); ok && isOwned(o.Elem) && isTmp(v) {
		return f.alone(v)
	}
	f.decl("const auto& ", t, ctype(t), s, v, f.placeOf(e, v))
	return s
}

// unparen removes one pair of parentheses around the whole of a C++
// expression, so `if ((a == b))` does not trip -Wparentheses-equality.
func unparen(s string) string {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return s
	}
	depth := 0
	for i := 0; i < len(s)-1; i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
		case '"', '\'':
			return s // a literal could hold a parenthesis; leave it
		}
		if depth == 0 {
			return s // the first '(' closes before the end: `(a) + (b)`
		}
	}
	return s[1 : len(s)-1]
}

// selectStmt emits a select (spec 13.5) in two parts. The first finds a
// ready arm under the channels' lock, trying the arms in turn from the one
// after the arm this select ran last, and waits for a change while none is
// ready; it runs no Blaise code. The second runs the arm found, outside any
// C++ loop, so that break and continue in an arm reach the loop around the
// select.
func (f *fnEm) selectStmt(x *ast.SelectStmt) {
	si := f.info.Selects[x]
	if si == nil {
		f.line("bz::trap(\"unchecked select\");")
		return
	}
	f.openBlock()
	n := len(x.Arms)
	s := &selectArms{chans: make([]string, n), sends: make([]string, n), vals: make([]string, n), slot: make([]int, n)}
	timeout := -1
	for i, a := range x.Arms {
		if a.Kind == ast.SelectTimeout {
			timeout = i
			continue
		}
		s.slot[i] = s.k
		s.k++
		s.chans[i] = f.newTmp()
		if a.Kind == ast.SelectReady {
			f.decl("const auto ", si.Sockets[i], ctype(si.Sockets[i]), s.chans[i], f.value(a.Chan, nil), refNone)
			s.socks = append(s.socks, fmt.Sprintf("bz::sock::Ready(%s)", s.chans[i]))
			continue
		}
		f.decl("const auto ", si.Chans[i], ctype(si.Chans[i]), s.chans[i], f.value(a.Chan, nil), refNone)
		elem := si.Chans[i].Elem
		switch a.Kind {
		case ast.SelectRecv:
			s.vals[i] = f.newTmp()
			if !f.light {
				f.declBare(nil, "std::optional<"+ctype(elem)+">", s.vals[i])
			}
		case ast.SelectSend:
			// A number declared wider than its type (wide.go) is converted too.
			same := types.Identical(f.info.Types[a.Value], elem) && !f.wide[f.rootVar(a.Value)]
			switch {
			case same && f.movable(a.Value):
				s.sends[i] = f.place(a.Value)
			case same:
				// A value the function only borrows (a let parameter) is
				// const here: the send takes a copy.
				s.sends[i] = f.newTmp()
				f.variable(elem, s.sends[i], f.place(a.Value))
			default:
				// A number of another width: converted, and copied.
				s.sends[i] = f.newTmp()
				f.variable(elem, s.sends[i], f.conv(f.place(a.Value), f.info.Types[a.Value], elem, false))
			}
		}
		send := a.Kind == ast.SelectSend || a.Kind == ast.SelectClosed && si.SendsTo[check.ExprString(a.Chan)]
		look := map[bool]string{false: "items", true: "room"}[send]
		if a.Kind == ast.SelectClosed {
			look = map[bool]string{false: "drained", true: "shut"}[send]
		}
		s.wants = append(s.wants, fmt.Sprintf("bz::task::want(%s, bz::task::%s)", s.chans[i], look))
	}
	if timeout >= 0 {
		s.slot[timeout] = s.k
	}
	ms := f.newTmp()
	f.decl("const auto ", nil, "std::uint32_t", ms, "static_cast<std::uint32_t>("+f.value(x.Within, nil)+")", refNone)
	s.arm = f.newTmp()
	if f.light {
		f.waitSelect(x, si, s, ms)
	} else {
		f.sleepSelect(x, si, s, ms)
	}
	for i, a := range x.Arms {
		test := fmt.Sprintf("%s == %d", s.arm, s.slot[i])
		if i == 0 {
			f.openIf(test)
		} else {
			f.orElse(test)
		}
		if a.Kind == ast.SelectRecv {
			if v := si.Binders[i]; v != nil {
				f.variable(v.Type, f.name(v), moved("*"+s.vals[i]))
			}
		}
		f.into(a.Body, "", nil)
	}
	f.close()
	f.close()
}

// sleepSelect emits the first part of a select, for a thread, which sleeps
// while no arm is ready.
func (f *fnEm) sleepSelect(x *ast.SelectStmt, si *check.SelectInfo, s *selectArms, ms string) {
	f.line("std::size_t %s = %d;", s.arm, s.k+1)
	f.openBlock()
	dl, last, n := f.newTmp(), f.newTmp(), f.newTmp()
	f.line("const auto %s = bz::task::deadline(%s);", dl, ms)
	f.line("static thread_local std::size_t %s = %d;", last, s.k-1)
	ws, sl := f.newTmp(), f.newTmp()
	f.line("auto %s = bz::task::nodes(%s);", ws, strings.Join(s.wants, ", "))
	f.line("auto& %s = bz::task::sleeper();", sl)
	wait, more := "bz::task::wait", ""
	if len(s.socks) > 0 {
		s.ready = f.newTmp()
		f.line("%s %s = {%s};", s.sockets(), s.ready, strings.Join(s.socks, ", "))
		wait, more = "bz::sock::wait", fmt.Sprintf("%s.data(), %s.size(), ", s.ready, s.ready)
	}
	f.line("for (;;) {")
	f.group(1, func() {
		f.selectTurn(x, si, s, last, n)
		f.line("if (%s < %d) {", s.arm, s.k)
		f.line("  %s = %s;", last, s.arm)
		f.line("  bz::task::took(%s);", sl)
		f.line("  break;")
		f.line("}")
		f.line("if (!%s(%s, %s.data(), %s.size(), %s%s)) {", wait, sl, ws, ws, more, dl)
		f.line("  %s = %d;", s.arm, s.k)
		f.line("  break;")
		f.line("}")
	})
	f.line("}")
	if s.ready != "" {
		f.line("bz::sock::done_all(%s.data(), %s.size());", s.ready, s.ready)
	}
	f.close()
}

// selectTurn emits the search for a ready arm, from the one after the last run.
func (f *fnEm) selectTurn(x *ast.SelectStmt, si *check.SelectInfo, s *selectArms, last, n string) {
	f.line("for (std::size_t %s = 1; %s <= %d && %s > %d; ++%s) {", n, n, s.k, s.arm, s.k, n)
	f.group(1, func() { f.selectTry(x, si, s, last, n) })
	f.line("}")
}

// selectTry emits the test of one arm, the n-th after the last one run.
func (f *fnEm) selectTry(x *ast.SelectStmt, si *check.SelectInfo, s *selectArms, last, n string) {
	f.line("switch ((%s + %s) %% %d) {", last, n, s.k)
	socks := 0
	for i, a := range x.Arms {
		c := s.chans[i]
		switch a.Kind {
		case ast.SelectRecv:
			f.line("  case %d: if (bz::task::take(%s, %s)) %s = %d; break;", s.slot[i], c, s.vals[i], s.arm, s.slot[i])
		case ast.SelectSend:
			f.line("  case %d: if (bz::task::try_send(%s, %s)) %s = %d; break;", s.slot[i], c, s.sends[i], s.arm, s.slot[i])
		case ast.SelectReady:
			f.line("  case %d: if (%s[%d].is()) %s = %d; break;", s.slot[i], s.ready, socks, s.arm, s.slot[i])
			socks++
		case ast.SelectClosed:
			test := "closed"
			if si.SendsTo[check.ExprString(a.Chan)] {
				test = "is_shut"
			}
			f.line("  case %d: if (bz::task::%s(%s)) %s = %d; break;", s.slot[i], test, c, s.arm, s.slot[i])
		}
	}
	f.line("  default: break;")
	f.line("}")
}

// movable reports whether e names a place this function may move out of:
// not a variable it only borrows (a parameter without a mode, which the
// C++ takes as a const reference).
func (f *fnEm) movable(e ast.Expr) bool {
	v := f.rootVar(e)
	return v == nil || v.Mutable || !v.Param
}
