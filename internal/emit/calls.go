// Calls to user functions, variant constructors and the standard library.

package emit

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

func (f *fnEm) call(e *ast.Call) string {
	ci := f.info.Calls[e]
	if ci == nil {
		return "/* unresolved call */ 0"
	}
	rt := f.info.Types[e]
	switch {
	case ci.Func != nil:
		f.calls(ci)
		var args []string
		for i, p := range ci.Func.Params {
			fn := f.info.Callbacks[ci.Args[i]]
			switch {
			case fn != nil:
				args = append(args, callbackArg(fn, p.Type.(*types.Callback)))
			case types.Edited(p.Type):
				args = append(args, f.edited(ci.Args[i], p.Type))
			case passed(p) == toChange:
				args = append(args, f.place(ci.Args[i]))
			case f.mayWait() && (f.e.waits[ci.Func] || ci.Func.SocketWait()) && types.Lent(p.Type):
				args = append(args, f.lentKept(ci.Args[i], p.Type))
			default:
				args = append(args, f.letArg(ci.Func, ci.Args[i], p.Type))
			}
		}
		if f.mayWait() && f.e.waits[ci.Func] {
			return f.waitCall(ci, args, rt, e.Span.Start.Line)
		}
		if f.mayWait() && ci.Func.Sleeps() {
			return f.waitSleep(args, e.Span.Start.Line)
		}
		if f.mayWait() && ci.Func.SocketWait() {
			return f.waitForeign(ci, args, rt, e.Span.Start.Line)
		}
		if byRef(ci.Func) {
			tmp := f.newTmp()
			f.declBare(rt, ctype(rt), tmp)
			f.line("%s(%s);", funcName(ci.Func), strings.Join(append(args, tmp), ", "))
			return tmp
		}
		return f.hoist(fmt.Sprintf("%s(%s)", funcName(ci.Func), strings.Join(args, ", ")), rt)
	case ci.Variant != nil:
		v := ci.Variant.Enum.Variants[ci.Variant.Index]
		var args []string
		for i, a := range ci.Args {
			args = append(args, f.value(a, v.Payload[i]))
		}
		return fmt.Sprintf("%s::mk_%s(%s)", ctype(ci.Variant.Enum), v.Name, strings.Join(args, ", "))
	}
	return f.builtin(ci, rt)
}

// calls notes the tables that a call of a function changes, itself or in one that
// it is given.
func (f *fnEm) calls(ci *check.CallInfo) {
	note := func(fn *check.Func) {
		for o := range fn.Writes {
			if to, ok := o.(*check.TableObj); ok {
				f.changed = append(f.changed, to.T)
			}
		}
	}
	note(ci.Func)
	for _, a := range ci.Args {
		if fn := f.info.Callbacks[a]; fn != nil {
			note(fn)
		}
	}
}

// letArg returns an argument that fn only reads. copy(xs) is emitted as xs
// itself, which is a copy once it is bound; passed by reference, or as a
// view, it would be xs, which fn may change through another parameter or
// as a state.
func (f *fnEm) letArg(fn *check.Func, a ast.Expr, t types.Type) string {
	c, isCall := ast.Unparen(a).(*ast.Call)
	if !isCall || byValue(t) && !types.Lent(t) {
		return f.value(a, t)
	}
	if ci := f.info.Calls[c]; ci == nil || ci.Builtin != "copy" {
		return f.value(a, t)
	}
	changes := len(fn.Writes) > 0
	for _, p := range fn.Params {
		changes = changes || p.Mode != ast.ModeLet
	}
	if !changes {
		return f.value(a, t)
	}
	from := f.info.Types[a]
	if !types.Lent(t) && types.Identical(from, t) {
		return fmt.Sprintf("%s(%s)", ctype(t), f.value(a, t))
	}
	if types.Lent(t) && !types.Lent(from) {
		return fmt.Sprintf("%s(%s(%s))", ctype(t), ctype(from), f.expr(a))
	}
	return f.value(a, t)
}

// outOfRange is the error of a failed conversion or checked operation.
const outOfRange = "bz::OutOfRange_::OutOfRange_"

// floatFuncs are the builtins that take floats, alone or as well as
// integers; bz::f<name>_ is each one's function in the runtime.
var floatFuncs = map[string]bool{
	"floor": true,
	"min":   true, "max": true, "abs": true, "clamp": true,
}

func isFloatType(t types.Type) bool {
	return t == types.Type(types.F32) || t == types.Type(types.F64)
}

// numberConv is a conversion between number types: narrow and to_int give
// an optional integer of type t (or its element), to_f32 and to_f64 a float.
func numberConv(name string, from, t types.Type, x string) string {
	switch name {
	case "to_f32":
		return fmt.Sprintf("static_cast<float>(%s(%s))", widthOf(from), x)
	case "to_f64":
		return fmt.Sprintf("static_cast<double>(%s(%s))", widthOf(from), x)
	}
	if o, ok := t.(*types.Optional); ok {
		t = o.Elem
	}
	it := t.(*types.Int)
	if name == "to_int" {
		return fmt.Sprintf("bz::to_int<%s>(%s, %s, %s)", intType(it), x, lit(it.Lo), lit(it.Hi))
	}
	if fits64(from) && fits64(it) {
		return fmt.Sprintf("bz::narrow<%s>(bz::L(%s), %s, %s)", intType(it), x, lit(it.Lo), lit(it.Hi))
	}
	return fmt.Sprintf("bz::narrow<%s>(bz::I(%s), %s, %s)", intType(it), x, lit(it.Lo), lit(it.Hi))
}

// embedded is a view of a file that embed put in the program.
func (f *fnEm) embedded(ci *check.CallInfo) string {
	return fmt.Sprintf("bz::Slice<std::uint8_t>(reinterpret_cast<const std::uint8_t*>(bz_file_%d), %d)", ci.File, len(f.info.Files[ci.File].Bytes))
}

// bound is min, max, abs or clamp.
func (f *fnEm) bound(ci *check.CallInfo) string {
	parts := make([]string, len(ci.Args))
	ts := make([]types.Type, len(ci.Args))
	for i, a := range ci.Args {
		ts[i] = f.info.Types[a]
	}
	width := boundWidth(ci.Builtin, ts)
	for i := range ci.Args {
		parts[i] = width + "(" + f.value(ci.Args[i], nil) + ")"
	}
	return fmt.Sprintf("bz::%s_(%s)", ci.Builtin, strings.Join(parts, ", "))
}

// wire is how a read or a write such as read_be_u16 has its bytes: the type, and
// whether the high byte comes first.
func wire(name string) string {
	of := strings.Split(name, "_")
	return fmt.Sprintf("std::uint%s_t, %t", of[2][1:], of[1] == "be")
}

// bitsOf is x between a number and its bits, by a builtin such as i16_bits or
// i16_from_bits.
func bitsOf(name, x string) string {
	if name[0] == 'f' {
		return fmt.Sprintf("bz::%s(%s)", name, x)
	}
	of, back := strings.CutSuffix(strings.TrimSuffix(name, "_bits"), "_from")
	from, to := "std::int"+of[1:]+"_t", "std::uint"+of[1:]+"_t"
	if back {
		from, to = to, from
	}
	return fmt.Sprintf("bz::recast<%s, %s>(%s)", from, to, x)
}

func (f *fnEm) builtin(ci *check.CallInfo, rt types.Type) string {
	name := ci.Builtin
	arg := func(i int) string { return f.value(ci.Args[i], nil) }
	if s, ok := f.floatOrSystem(ci, name, rt); ok {
		return s
	}
	switch {
	case name == "narrow", name == "to_int":
		return fmt.Sprintf("bz::or_fail(%s, %s)", numberConv(name, f.info.Types[ci.Args[0]], ci.T, arg(0)), outOfRange)
	case name == "to_f32", name == "to_f64":
		return numberConv(name, f.info.Types[ci.Args[0]], ci.T, arg(0))
	case strings.HasPrefix(name, "read_"):
		return fmt.Sprintf("bz::read<%s>(%s, %s)", wire(name), arg(0), f.size(ci.Args[1]))
	case strings.HasPrefix(name, "write_"):
		// The buffer is a place, written in place as an inout argument is.
		return fmt.Sprintf("bz::write<%s>(%s, %s, %s)", wire(name), f.place(ci.Args[0]), f.size(ci.Args[1]), arg(2))
	case name == "filled":
		ct := ci.T.(*types.Coll)
		return fmt.Sprintf("%s::filled(%s)", ctype(ct), f.value(ci.Args[0], ct.Elem))
	case strings.HasSuffix(name, "_bits"):
		return bitsOf(name, arg(0))
	case name == "min", name == "max", name == "abs", name == "clamp":
		return f.bound(ci)
	case name == "copy":
		return arg(0)
	case name == "hash_of":
		return fmt.Sprintf("bz::hash_of(%s)", arg(0))
	case name == "utf8":
		return fmt.Sprintf("bz::utf8<%d>(%s)", ci.T.(*types.Optional).Elem.(*types.Text).Max, arg(0))
	case name == "describe":
		switch t := f.info.Types[ci.Args[0]]; {
		case t == types.Bool:
			return fmt.Sprintf("bz::describe_value(static_cast<bool>(%s))", arg(0))
		case isIntType(t):
			return fmt.Sprintf("bz::describe_value(bz::I(%s))", arg(0))
		}
		return fmt.Sprintf("describe(%s)", arg(0))
	case name == "Env.of":
		arr := ci.Args[0].(*ast.ArrayLit)
		if len(arr.Elems) == 0 {
			return "bz::Env{nullptr, 0, false}"
		}
		tbl := f.newTmp()
		var pairs []string
		for _, el := range arr.Elems {
			tup := el.(*ast.TupleLit)
			k := check.DecodeText(tup.Elems[0].(*ast.TextLit).Text)
			v := check.DecodeText(tup.Elems[1].(*ast.TextLit).Text)
			pairs = append(pairs, fmt.Sprintf("{%s, %s}", cstr(k), cstr(v)))
		}
		f.constant(tbl)
		f.line("static const bz::EnvPair %s[] = {%s};", tbl, strings.Join(pairs, ", "))
		return fmt.Sprintf("bz::Env{%s, %d, false}", tbl, len(pairs))
	case name == "env.parse":
		recv := f.expr(ci.Recv)
		nm := arg(0) + ".view()"
		var call string
		switch t := ci.T.(type) {
		case *types.Int:
			call = fmt.Sprintf("bz::env_int<%s>(%s, %s, %s, %s)", intType(t), recv, nm, lit(t.Lo), lit(t.Hi))
		case *types.Text:
			call = fmt.Sprintf("bz::env_text<%d>(%s, %s)", t.Max, recv, nm)
		case *types.Enum:
			call = fmt.Sprintf("bz::env_enum<%s>(%s, %s, %s::parse_%s_)", ctype(t), recv, nm, nsOf(t.Module), t.Symbol(t.Name))
		default:
			call = fmt.Sprintf("bz::env_bool(%s, %s)", recv, nm)
		}
		return f.hoist(call, rt)
	case name == "out.write_line" || name == "out.write":
		recv := f.expr(ci.Recv)
		text := ""
		if ci.T != nil {
			text = f.value(ci.Args[0], ci.T) // a view of bytes
		} else {
			text = arg(0)
		}
		return f.hoist(fmt.Sprintf("%s.%s(%s)", recv, strings.TrimPrefix(name, "out."), text), types.Unit)
	case name == "list.push":
		ct := f.info.Types[ci.Recv].(*types.Coll)
		to := f.place(ci.Recv) // before the value is made (spec 6.1.1), as in each of these
		v := once(f.value(ci.Args[0], ct.Elem))
		return f.hoist(fmt.Sprintf("%s.push(%s)", to, v), rt)
	case name == "list.append":
		to := f.place(ci.Recv)
		if _, base, bounds := f.sliced(ci.Args[0]); base != "" {
			return f.hoist(fmt.Sprintf("bz::append(%s, %s%s)", to, base, bounds), rt)
		}
		v := f.expr(ci.Args[0])
		if _, ok := f.info.Types[ci.Args[0]].(*types.Text); ok {
			v = "bz::Slice<std::uint8_t>(" + v + ")"
		}
		return f.hoist(fmt.Sprintf("bz::append_all(%s, %s)", to, v), rt)
	case name == "list.truncate":
		f.line("bz::truncate(%s, %s);", f.place(ci.Recv), f.size(ci.Args[0]))
		return ""
	case name == "list.reserve":
		return f.hoist(fmt.Sprintf("bz::reserve(%s, %s)", f.place(ci.Recv), f.size(ci.Args[0])), rt)
	case name == "list.append_back":
		return f.hoist(fmt.Sprintf("bz::append_back(%s, %s, %s)", f.place(ci.Recv), f.size(ci.Args[0]), f.size(ci.Args[1])), rt)
	case name == "list.append_filled":
		ct := f.info.Types[ci.Recv].(*types.Coll)
		to := f.place(ci.Recv)
		v := once(f.value(ci.Args[0], ct.Elem))
		return f.hoist(fmt.Sprintf("bz::append_filled(%s, %s, %s)", to, v, f.size(ci.Args[1])), rt)
	case name == "text.append":
		return f.hoist(fmt.Sprintf("bz::append(%s, %s)", f.place(ci.Recv), arg(0)), rt)
	case name == "list.pop":
		return f.hoist(fmt.Sprintf("%s.pop()", f.place(ci.Recv)), rt)
	case strings.HasPrefix(name, "table."):
		return f.tableOp(ci, strings.TrimPrefix(name, "table."), rt)
	case name == "list.get":
		recv := f.expr(ci.Recv)
		return f.hoist(fmt.Sprintf("%s.get(bz::I(%s))", recv, arg(0)), rt)
	}
	return fmt.Sprintf("/* unsupported builtin %s */ 0", name)
}

func isOptional(t types.Type) bool {
	_, ok := t.(*types.Optional)
	return ok
}

func isIntType(t types.Type) bool {
	_, ok := t.(*types.Int)
	return ok
}

// floatOrSystem emits the builtins that take floats, and the functions of
// Clock and Net; false for any other.
func (f *fnEm) floatOrSystem(ci *check.CallInfo, name string, rt types.Type) (string, bool) {
	switch {
	case name == "embed":
		return f.embedded(ci), true
	case name == "to_f32" && isOptional(rt):
		// From an F64 that may be past the largest F32.
		return fmt.Sprintf("bz::to_f32(%s)", f.value(ci.Args[0], nil)), true
	case (name == "to_f32" || name == "to_f64") && isFloatType(f.info.Types[ci.Args[0]]):
		to := map[string]string{"to_f32": "float", "to_f64": "double"}[name]
		return fmt.Sprintf("static_cast<%s>(%s)", to, f.value(ci.Args[0], nil)), true
	case isFloatType(ci.T) && floatFuncs[name]:
		// A function of floats: every argument has the result's type.
		parts := make([]string, len(ci.Args))
		for i, a := range ci.Args {
			parts[i] = fmt.Sprintf("static_cast<%s>(%s)", ctype(ci.T), f.value(a, ci.T))
		}
		if name != "min" && name != "max" && name != "clamp" {
			name = "f" + name // the system's, for floats alone
		}
		return fmt.Sprintf("bz::%s_(%s)", name, strings.Join(parts, ", ")), true
	case name == "clock.millis":
		return fmt.Sprintf("bz::clock_millis(%s)", f.expr(ci.Recv)), true
	case name == "Clock.fixed":
		return fmt.Sprintf("bz::Clock{true, static_cast<std::uint64_t>(%s)}", f.value(ci.Args[0], types.Named("U64"))), true
	case strings.HasPrefix(name, "net."):
		return f.netCall(ci, strings.TrimPrefix(name, "net."), rt), true
	case name == "chan" || name == "tasks" || strings.HasPrefix(name, "chan.") || name == "task.join":
		return f.taskCall(ci, name, rt), true
	}
	return "", false
}

// u32 is a deadline as the runtime takes it.
func (f *fnEm) u32(e ast.Expr) string {
	return fmt.Sprintf("static_cast<std::uint32_t>(%s)", f.value(e, nil))
}

// size is an index, an offset or a length as the runtime takes it.
func (f *fnEm) size(e ast.Expr) string {
	return fmt.Sprintf("static_cast<std::size_t>(%s)", f.value(e, nil))
}

// netWaits are the calls of Net that wait, as a light task has them while it does.
var netWaits = map[string]string{"accept": "Accepting", "connect": "Connecting", "read": "Reading", "write": "Writing"}

// netCall emits a function of Net (bz::sock in the runtime). The ones that
// give a count are told the integer type the checker gave it.
func (f *fnEm) netCall(ci *check.CallInfo, name string, rt types.Type) string {
	within := ci.NetWithin()
	light := f.mayWait() && within != nil
	args := f.value(ci.Args[0], nil)
	count, room := "", ""
	if name == "read" || name == "write" {
		count = intType(rt.(*types.Result).Val.(*types.Int))
	}
	var held []string // what a light task has to keep
	switch name {
	case "listen":
		args = fmt.Sprintf("static_cast<std::uint16_t>(%s)", args)
		if len(ci.Args) == 2 {
			args += ", " + f.value(ci.Args[1], nil) + ".view()"
		}
	case "connect":
		args = fmt.Sprintf("%s.view(), static_cast<std::uint16_t>(%s)", args, f.value(ci.Args[1], nil))
	case "read":
		held = []string{f.place(ci.Args[1])}
		args += ", " + held[0]
		room = fmt.Sprintf(", %d", f.info.Types[ci.Args[1]].(*types.Coll).Cap)
	case "write":
		from, base, bounds := f.sliced(ci.Args[1])
		stays := false
		if base == "" {
			from = ast.Unparen(ci.Args[1])
			base, stays = f.expr(from), types.Lent(f.info.Types[from])
		}
		if light && !stays { // a View is given as it is
			base = f.stays(from, base)
		}
		held = []string{base}
		args += ", " + base + bounds
	}
	if light {
		typ := "bz::sock::" + netWaits[name]
		if count != "" {
			typ += "<" + count + room + ">"
		}
		at := fmt.Sprintf("%d: %s", ci.Args[0].ExprSpan().Start.Line, name)
		begin := func(st string) string { return fmt.Sprintf("%s = %s(%s)", st, typ, args) }
		give := func(st string) string { return st + ".end()" }
		return f.waitSocket(typ, at, f.u32(within), begin, give, held, rt)
	}
	if count != "" {
		name += "<" + count + ">"
	}
	if within != nil {
		args += fmt.Sprintf(", bz::sock::Within{%s}", f.u32(within))
	}
	return f.hoist(fmt.Sprintf("bz::sock::%s(%s)", name, args), rt)
}

// taskCall emits chan(), a channel's members and a task's join (bz::task in
// the runtime).
func (f *fnEm) taskCall(ci *check.CallInfo, name string, rt types.Type) string {
	switch name {
	case "chan":
		ct := ci.T.(*types.Chan)
		return f.hoist(fmt.Sprintf("bz::task::make<%s, %d>()", ctype(ct.Elem), ct.Cap), rt)
	case "tasks":
		return fmt.Sprintf("bz::task::group<%d>()", ci.T.(*types.TaskType).Max)
	}
	recv := f.value(ci.Recv, nil)
	_, name, _ = strings.Cut(name, ".")
	switch name {
	case "take":
		return f.hoist(fmt.Sprintf("bz::task::take(%s)", recv), rt)
	case "closed":
		return fmt.Sprintf("bz::task::closed(%s)", recv)
	case "close":
		return f.hoist(fmt.Sprintf("bz::task::close(%s)", recv), types.Unit)
	}
	// send, recv and join wait.
	light := f.mayWait()
	if light {
		recv = f.kept(recv, f.info.Types[ci.Recv])
	}
	sent, args := "", recv
	if name == "send" {
		elem := ci.T.(*types.Chan).Elem
		sent = f.value(ci.Args[0], elem)
		if light {
			sent = f.kept(sent, elem)
		}
		args += fmt.Sprintf(", %s(%s)", ctype(elem), sent)
	}
	ms := f.u32(ci.Args[len(ci.Args)-1])
	if !light {
		return f.hoist(fmt.Sprintf("bz::task::%s(%s, %s)", name, args, ms), rt)
	}
	what := map[string]string{"recv": "recv from", "send": "send to", "join": "join"}[name]
	at := fmt.Sprintf("%d: %s %s", ci.Recv.ExprSpan().Start.Line, what, check.ExprString(ci.Recv))
	return f.waitFor(&wait{kind: name, at: at, on: recv, send: sent, ms: ms}, rt)
}

// goExpr emits `go heavy f(args)`: the arguments are evaluated here and moved
// into the closure the new thread runs. `go light` moves them into the frame.
func (f *fnEm) goExpr(x *ast.GoExpr) string {
	ci := f.info.Calls[x.Call]
	if ci == nil || ci.Func == nil {
		return "/* unresolved go */ 0"
	}
	f.calls(ci)
	if x.Within != nil {
		return f.heavyCall(x, ci)
	}
	var caps, args []string
	for i, p := range ci.Func.Params {
		tmp := f.newTmp()
		f.variable(p.Type, tmp, f.value(ci.Args[i], p.Type))
		caps = append(caps, fmt.Sprintf("%s = std::move(%s)", tmp, tmp))
		args = append(args, moved(tmp))
	}
	in, most := "", int64(0)
	if x.In != nil {
		most = f.info.Types[x.In].(*types.TaskType).Max
		in = f.place(x.In) + ", "
	}
	if x.Kind == ast.GoLight {
		return f.hoist(f.goLight(ci.Func, in, most, args), f.info.Types[x])
	}
	call := in + fmt.Sprintf("%d, [%s]() mutable { %s(%s); }",
		f.e.prog.Proj.Manifest.StackMax, strings.Join(caps, ", "), funcName(ci.Func), strings.Join(args, ", "))
	return f.hoist("bz::task::go("+call+")", f.info.Types[x])
}

// heavyCall emits `heavy f(args) within: ms`. The arguments move into a closure in
// memory of its own, which the thread runs and which then has the result.
func (f *fnEm) heavyCall(x *ast.GoExpr, ci *check.CallInfo) string {
	fn := ci.Func
	var caps, args []string
	for i, p := range fn.Params {
		tmp := f.newTmp()
		f.variable(p.Type, tmp, f.value(ci.Args[i], p.Type))
		caps = append(caps, fmt.Sprintf("a%d_ = std::move(%s)", i, tmp))
		args = append(args, fmt.Sprintf("std::move(a%d_)", i))
	}
	res := ctype(fn.Result)
	call := fmt.Sprintf("%s(%s)", funcName(fn), strings.Join(args, ", "))
	run := fmt.Sprintf("to_.emplace(%s);", call)
	switch {
	case isUnit(fn.Result):
		run = call + "; to_.emplace();"
	case byRef(fn):
		run = fmt.Sprintf("%s(%s);", funcName(fn), strings.Join(append(args, "to_.emplace()"), ", "))
	}
	ms := f.u32(x.Within)
	made := fmt.Sprintf("bz::task::heavy<%s>(%d, \"%s\", [%s](std::optional<%s>& to_) mutable { %s })",
		res, f.e.prog.Proj.Manifest.StackMax, fn.Name, strings.Join(caps, ", "), res, run)
	rt := f.info.Types[x]
	if !f.mayWait() {
		return f.hoist(fmt.Sprintf("bz::task::call(%s, %s)", made, ms), rt)
	}
	ms = f.kept(ms, types.Named("U32"))
	st := f.newTmp()
	f.declBare(nil, fmt.Sprintf("bz::task::Heavy<%s>", res), st)
	f.group(0, func() { f.line("%s = %s;", st, made) })
	return f.waitFor(&wait{kind: "heavy", at: fmt.Sprintf("%d: heavy %s", x.Span.Start.Line, fn.Name), ms: ms, on: st, held: []string{st}}, rt)
}
