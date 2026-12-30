// Functions that wait, for light tasks: the waits, and what they pass on.

package emit

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

func (f *fnEm) wait(w *wait) { f.li.add(&node{kind: nWait, wait: w}) }

// waitFor adds w, and is what it gives, of type t.
func (f *fnEm) waitFor(w *wait, t types.Type) string {
	tmp := f.newValue()
	s := f.li.sym(bareRef(tmp))
	s.typ, s.owns, s.addr = ctype(t), mustRelease(t), holdsAddress(t)
	s.t, s.bytes = t, check.SizeOf(t)
	if w.kind == "call" && s.addr {
		s.deps.add(f.li.refs(w.args))
	}
	w.res = s
	f.wait(w)
	return tmp
}

// stays is the value s of e where it is, when that is a place, and otherwise kept.
func (f *fnEm) stays(e ast.Expr, s string) string {
	if f.placeOf(e, s) == refNone {
		return f.kept(s, f.info.Types[e])
	}
	return s
}

// kept is the value s of e as something that can be named again after a wait:
// s itself when it is a variable, and otherwise a new one that holds it.
func (f *fnEm) kept(s string, t types.Type) string {
	if v := returned(s); bareRef(v) != v {
		if x := f.li.sym(bareRef(v)); x.typ == ctype(t) {
			return v
		}
	}
	tmp := f.newTmp()
	f.variable(t, tmp, s)
	return tmp
}

// waitCall emits a call of fn, which may wait. Its frame is in this one. What
// fn takes by address must stay where it is, so it is held.
func (f *fnEm) waitCall(ci *check.CallInfo, args []string, rt types.Type, line int) string {
	fn := ci.Func
	w := &wait{kind: "call", fn: fn, at: fmt.Sprintf("%d: %s", line, fn.Name)}
	for i, p := range fn.Params {
		_, isCall := p.Type.(*types.Callback)
		switch {
		case isCall:
		case types.Lent(p.Type), passed(p) == toChange:
			w.held = append(w.held, args[i])
		case passed(p) != toRead:
		case types.Identical(f.info.Types[ci.Args[i]], p.Type) && f.placeOf(ci.Args[i], args[i]) != refNone:
			w.held = append(w.held, args[i])
		default:
			args[i] = f.kept(args[i], p.Type)
			w.held = append(w.held, args[i])
		}
	}
	w.args = strings.Join(args, ", ")
	if isUnit(rt) || isNever(rt) {
		f.wait(w)
		return ""
	}
	return f.waitFor(w, rt)
}

// waitSocket emits a call of a socket that waits. typ is what the runtime has it in,
// begun by begin before the wait; give is what it gives after it. What begin takes the
// address of is held.
func (f *fnEm) waitSocket(typ, at, ms string, begin, give func(st string) string, held []string, rt types.Type) string {
	st := f.newTmp()
	f.declBare(nil, typ, st)
	f.group(0, func() { f.line("%s;", begin(st)) })
	return f.waitFor(&wait{kind: "socket", at: at, ms: ms, on: st, give: give(st), held: held}, rt)
}

// waitSleep emits a call of ctime.sleep(clock, ms). A fixed clock does not sleep.
func (f *fnEm) waitSleep(args []string, line int) string {
	ms := fmt.Sprintf("%s.fixed ? 0U : static_cast<std::uint32_t>(%s)", args[0], args[1])
	f.wait(&wait{kind: "sleep", ms: ms, at: fmt.Sprintf("%d: sleep", line)})
	return ""
}

// waitForeign emits a call of a contract's function that waits for a socket: its
// arguments are used before the wait and after it.
func (f *fnEm) waitForeign(ci *check.CallInfo, args []string, rt types.Type, line int) string {
	fn := ci.Func
	var held []string
	ms := ""
	for i, p := range fn.Params {
		if !types.Lent(p.Type) {
			args[i] = f.kept(args[i], p.Type)
		}
		if p.Name == "within" {
			ms = fmt.Sprintf("static_cast<std::uint32_t>(%s)", args[i])
		}
		held = append(held, args[i])
	}
	call := func(st string) string {
		return fmt.Sprintf("%s(%s, %s)", lightName(fn), strings.Join(args, ", "), st)
	}
	begin := func(st string) string { return "(void)" + call(st) }
	return f.waitSocket("bz::tls::Start", fmt.Sprintf("%d: %s", line, fn.Name), ms, begin, call, held, rt)
}

// lentKept is a View of e, for a function that waits. A view of something that
// has no name would look at what is gone after the wait.
func (f *fnEm) lentKept(e ast.Expr, t types.Type) string {
	if types.Lent(f.info.Types[e]) {
		return f.lent(e, t)
	}
	return fmt.Sprintf("%s(%s)", ctype(t), f.stays(e, f.expr(e)))
}

// goLight emits `go light fn(args)`, in the group in, of most tasks, if there is one.
func (f *fnEm) goLight(fn *check.Func, in string, most int64, args []string) string {
	ts := []string{lightName(fn), fmt.Sprint(f.e.prog.LightRoom(fn))}
	name := "go"
	if in != "" {
		name = "go_in"
		ts = append(ts, fmt.Sprint(most))
	}
	for _, p := range fn.Params {
		ts = append(ts, ctype(p.Type))
	}
	call := append([]string{fmt.Sprint(f.e.prog.Proj.Manifest.StackMax)}, args...)
	return fmt.Sprintf("bz::light::%s<%s>(%s%s)", name, strings.Join(ts, ", "), in, strings.Join(call, ", "))
}

// lightName is the frame of fn, and the start of the name of what runs it.
func lightName(fn *check.Func) string { return nsOf(fn.Mod.Name) + "::" + lightOwn(fn) }

// lightOwn is that name in its module. What belongs to it is named with an
// upper-case letter after it (_Run, _At, _Loop1), which no function's name has:
// a program may have a function a, and one called a_run.
func lightOwn(fn *check.Func) string { return "L_" + ownName(fn) }

// selectArms is what the two versions of a select share: the names it uses.
type selectArms struct {
	chans, sends, vals []string
	slot               []int // each arm's place in the turn; the timeout arm's is k
	k                  int
	arm                string   // which arm runs
	wants              []string // what it waits for at the channels
	socks              []string // and the sockets, as the runtime has them,
	ready              string   // which are here
}

func (s *selectArms) sockets() string {
	return fmt.Sprintf("std::array<bz::sock::Ready, %d>", len(s.socks))
}

// waitSelect emits the part of a select that finds the arm to run, for a light
// task: the same as the ordinary one, but where that one sleeps the task is
// put aside, and starts the search again when it goes on.
func (f *fnEm) waitSelect(x *ast.SelectStmt, si *check.SelectInfo, s *selectArms, ms string) {
	typ := fmt.Sprintf("std::array<bz::task::Node, %d>", len(s.wants))
	ws := f.newTmp()
	f.declBare(nil, typ, ws)
	f.li.sym(bareRef(ws)).addr = false
	f.li.sym(bareRef(ws)).bytes = nodeBytes * int64(s.k)
	f.group(0, func() { f.line("%s = bz::task::nodes(%s);", ws, strings.Join(s.wants, ", ")) })
	w := &wait{kind: "select", ms: ms, at: fmt.Sprintf("%d: select", x.Span.Start.Line)}
	w.held = append(append(append(w.held, s.chans...), s.sends...), ws)
	if len(s.socks) > 0 {
		s.ready = f.newTmp()
		f.declBare(nil, s.sockets(), s.ready)
		f.li.sym(bareRef(s.ready)).addr = false
		f.group(0, func() { f.line("%s = {%s};", s.ready, strings.Join(s.socks, ", ")) })
		w.held = append(w.held, s.ready)
	}
	f.wait(w)
	var again strings.Builder // releases what the last search made
	for i, v := range s.vals {
		if v != "" {
			t := &types.Optional{Elem: si.Chans[i].Elem}
			f.declBare(t, "std::optional<"+ctype(t.Elem)+">", v)
			again.WriteString(string(dropMark) + bareRef(v) + string(refClose))
		}
	}
	f.decl("std::size_t ", nil, "std::size_t", s.arm, fmt.Sprint(s.k+1), refNone)
	f.group(0, func() {
		f.openBlock()
		last, n := f.newTmp(), f.newTmp()
		f.line("bz::light::settle(h_->task);")
		more := ""
		if s.ready != "" {
			more = fmt.Sprintf(", %s.data(), %s.size()", s.ready, s.ready)
			f.line("bz::sock::disarm_all(%s);", more[2:])
		}
		f.line("if (bz::light::tired(h_)) {")
		f.line("  %sreturn false;", again.String())
		f.line("}")
		f.line("static thread_local std::size_t %s = %d;", last, s.k-1)
		f.selectTurn(x, si, s, last, n)
		f.line("if (%s < %d) {", s.arm, s.k)
		f.line("  %s = %s;", last, s.arm)
		f.line("  bz::task::took(*h_->task);")
		f.line("} else if (bz::light::park(h_, %s.data(), %s.size()%s)) {", ws, ws, more)
		f.line("  %sreturn false;", again.String())
		f.line("} else {")
		f.line("  %s = %d;", s.arm, s.k)
		f.line("}")
		if s.ready != "" {
			f.line("bz::sock::done_all(%s);", more[2:])
		}
		f.close()
	})
}
