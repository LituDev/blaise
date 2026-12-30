// The C++ of a statement tree, and the frame of the functions of light tasks.

package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// writer writes one tree, or a part of it. A plain one writes ordinary C++, where
// each block ends the life of what it declares. The other writes the function
// that runs a frame.
type writer struct {
	li     *tree
	plain  bool
	marked bool // references stay marked: the text goes into a fragment
	out    bool // the way out is through out_: a loop moved out of a function

	fn     *check.Func
	name   string // the frame, with its namespace
	result string // what the function gives, or void
	lines
	loops  []string // the loops moved into functions of their own
	scope  []*level
	params map[*sym]string // how a parameter is named
	states []string        // what each state waits for
}

// level is a block being written, and what it has declared so far.
type level struct {
	b    *block
	syms []*sym
}

// spell is how C++ names s where the code is being written.
func (o *writer) spell(s *sym) string {
	switch {
	case o.marked:
		return mark(s.name)
	case o.plain:
		return s.name
	case o.params[s] != "":
		return o.params[s]
	case s.crosses && s.ref == refPath:
		return "(" + o.code(s.init) + ")"
	case s.crosses && s.ref == refPlace:
		return "(*" + s.slotName() + ")"
	}
	return s.name
}

// code is the C++ fragment c with every reference spelled out.
func (o *writer) code(c string) string {
	if o.marked {
		return c
	}
	var out strings.Builder
	for {
		i := strings.IndexAny(c, "\x02\x04")
		if i < 0 {
			out.WriteString(c)
			return out.String()
		}
		n := i + strings.IndexByte(c[i:], refClose)
		s := o.li.syms[c[i+1:n]]
		out.WriteString(c[:i])
		if c[i] == refOpen {
			out.WriteString(o.spell(s))
		} else if s.crosses && s.owns {
			fmt.Fprintf(&out, "bz::light::drop(h_, %s); ", s.name)
		}
		c = c[n+1:]
	}
}

// ---------------------------------------------------------------- where things are

// inFrame and inRoom are the two places for a variable whose scope a wait is
// in: the frame when it is needed after one, and otherwise room on the stack
// of whoever runs the task, since C++ does not let the way back in jump past
// a declaration.
func inFrame(s *sym) bool { return s.crosses && s.live && s.ref != refPath && !s.param }

func inRoom(s *sym) bool {
	return s.crosses && !s.live && s.ref != refPath && !s.param && !onStack(s)
}

// onStack is a scalar that is in neither: a variable of the C++ function.
func onStack(s *sym) bool {
	return s.crosses && !s.live && s.ref == refNone && !s.param && isScalar(s.typ)
}

// slotName is what the slot of s is called: that of a place holds a pointer to it.
func (s *sym) slotName() string {
	if s.ref == refPlace {
		return s.name + "p"
	}
	return s.name
}

func (s *sym) slotType() string {
	if s.ref != refPlace {
		return s.typ
	}
	if s.isConst {
		return "const " + s.typ + "*"
	}
	return s.typ + "*"
}

// layout gives the members for the syms of b that in chooses. What b declares
// lies beside a union of what the blocks in it do and, in the frame, of the
// frames of the functions it calls: no two of those are ever in use at once.
func (o *writer) layout(b *block, path string, in func(*sym) bool, calls bool) string {
	var own, inner []string
	union := fmt.Sprintf("%su%d.", path, b.id)
	for _, n := range b.nodes {
		for _, s := range n.makes() {
			if in(s) {
				s.path = path + s.name
				own = append(own, fmt.Sprintf("bz::Slot<%s> %s;", s.slotType(), s.name))
			}
		}
		if n.wait != nil && n.wait.kind == "call" && calls {
			n.wait.slot = fmt.Sprintf("%sc%d", union, n.wait.id)
			inner = append(inner, fmt.Sprintf("bz::Slot<%s> c%d;", lightName(n.wait.fn), n.wait.id))
		}
		for _, c := range n.blocks() {
			if s := o.layout(c, fmt.Sprintf("%sb%d.", union, c.id), in, calls); s != "" {
				inner = append(inner, fmt.Sprintf("struct { %s } b%d;", s, c.id))
			}
		}
	}
	if o.li.mistake == "overlap" && len(own) > 0 && len(inner) > 0 && calls {
		last := own[len(own)-1]
		own, inner = own[:len(own)-1], append(inner, last)
		o.moveInto(b, union)
	}
	if len(inner) > 0 {
		own = append(own, fmt.Sprintf("union { %s } u%d;", strings.Join(inner, " "), b.id))
	}
	return strings.Join(own, " ")
}

// moveInto is part of the seeded mistake "overlap".
func (o *writer) moveInto(b *block, union string) {
	var last *sym
	for _, n := range b.nodes {
		for _, s := range n.makes() {
			if inFrame(s) {
				last = s
			}
		}
	}
	last.path = union + last.name
}

// shares reports whether the layout of b has a union.
func (o *writer) shares(b *block, in func(*sym) bool, calls bool) bool {
	for _, n := range b.nodes {
		if calls && n.wait != nil && n.wait.kind == "call" {
			return true
		}
		for _, c := range n.blocks() {
			if o.shares(c, in, calls) {
				return true
			}
			for _, m := range c.nodes {
				if slices.ContainsFunc(m.makes(), in) {
					return true
				}
			}
		}
	}
	return false
}

// ---------------------------------------------------------------- statements

func (o *writer) block(b *block) {
	o.scope = append(o.scope, &level{b: b})
	for _, n := range b.nodes {
		o.node(n)
	}
	if !o.plain {
		o.drops(len(o.scope)-1, true)
	}
	o.scope = o.scope[:len(o.scope)-1]
}

func (o *writer) declare(s *sym) {
	l := o.scope[len(o.scope)-1]
	l.syms = append(l.syms, s)
}

// inner writes a block in braces that someone else writes. What the block had
// in the frame is nobody's before it and after it.
func (o *writer) inner(b *block, path [2]string) {
	o.ind++
	if path[0] != "" {
		o.w("bz::light::fresh(%s);", path[0])
	}
	if path[1] != "" {
		o.w("bz::light::wipe(%s);", path[1])
	}
	o.block(b)
	o.ind--
}

// drops releases what the open blocks from the one at index from inwards hold.
//
// That is what has been declared by the statement being written, and no more:
// declare adds each variable as its declaration is written, and the end of its
// block takes it away. One declared after a way out is not released on it.
//
// A variable whose value was moved out, on some path or on all, is released like
// any other: it still holds a value, the empty one a move leaves, and its
// destructor does nothing. C++ does the same with its own locals, so no path has
// to know whether the move was made, and each variable is counted once.
func (o *writer) drops(from int, atEnd bool) {
	if o.li.mistake == "unreleased" && !atEnd {
		return
	}
	for i := len(o.scope) - 1; i >= from; i-- {
		syms := o.scope[i].syms
		for j := len(syms) - 1; j >= 0; j-- {
			if s := syms[j]; s.owns && (s.crosses || s.param) {
				o.w("bz::light::drop(h_, %s);", o.spell(s))
				if o.li.mistake == "twice" {
					o.w("bz::light::drop(h_, %s);", o.spell(s))
				}
			}
		}
	}
}

func (o *writer) node(n *node) {
	switch n.kind {
	case nText:
		if n.write != nil && inFrame(n.write) {
			// Perhaps not needed at the last wait, and so overwritten there.
			o.w("bz::light::give(%s, %s);", o.spell(n.write), o.code(n.value))
			break
		}
		o.text(o.code(n.text))
	case nDecl:
		o.decl(n)
	case nBlock:
		o.w("{")
		o.inner(n.body, o.paths())
		o.w("}")
	case nIf:
		for i, a := range n.arms {
			switch {
			case i == 0:
				o.w("if (%s) {", o.code(a.cond))
			case a.cond != "":
				o.w("} else if (%s) {", o.code(a.cond))
			default:
				o.w("} else {")
			}
			o.inner(a.body, o.paths())
		}
		o.w("}")
	case nLoop:
		o.loop(n)
	case nLeave:
		o.leave(n)
	case nWait:
		o.wait(n.wait)
	}
}

// paths names the unions, in the frame and in the room, that the blocks in the
// one being written share.
func (o *writer) paths() [2]string {
	b := o.scope[len(o.scope)-1].b
	if o.plain {
		return [2]string{}
	}
	path := ""
	for i, l := range o.scope {
		path += fmt.Sprintf("u%d.", l.b.id)
		if i+1 < len(o.scope) {
			path += fmt.Sprintf("b%d.", o.scope[i+1].b.id)
		}
	}
	path = strings.TrimSuffix(path, ".")
	var out [2]string
	if o.shares(b, inFrame, true) {
		out[0] = "h_->v_." + path
	}
	if o.shares(b, inRoom, false) {
		out[1] = "room_." + path
	}
	return out
}

func (o *writer) decl(n *node) {
	s := n.sym
	init := o.code(n.init)
	switch {
	case o.plain || !s.crosses:
		switch {
		case s.big && o.plain && !o.out:
			o.w("static thread_local %s %s;", s.typ, o.spell(s))
		case strings.HasPrefix(s.typ, "std::optional<") && !strings.Contains(n.head, "auto") && (init == "" || init == "std::nullopt" || init == s.typ+"()"):
			o.w("%s%s(bz::nothing());", n.head, o.spell(s))
		case s.bare:
			o.w("%s %s;", s.typ, o.spell(s))
		case init == "":
			o.w("%s%s{};", n.head, o.spell(s))
		default:
			o.w("%s%s = %s;", n.head, o.spell(s), init)
		}
	case s.ref == refPath:
	case onStack(s):
		if init == "" {
			init = "{}"
		}
		o.w("%s = %s;", s.name, init)
	case s.ref == refPlace:
		o.w("new (bz::light::room<false>(h_, %s)) %s(std::addressof(%s));", s.slotName(), s.slotType(), init)
	default:
		o.make(s, init)
	}
	o.declare(s)
}

// make writes the start of the life of s, which is in the frame or the room.
func (o *writer) make(s *sym, init string) {
	value := "(" + init + ")"
	switch {
	case s.bare:
		value = ""
	case init == "":
		value = "{}" // with () a record is cleared first, and its large lists with it
	}
	o.w("new (bz::light::room<%t>(h_, %s)) %s%s;", s.owns, s.name, s.typ, value)
}

func (o *writer) leave(n *node) {
	cond := ""
	if n.cond != "" {
		cond = "if (" + o.code(n.cond) + ") "
	}
	value := o.code(n.value)
	switch {
	case o.out && n.leave == leaveReturn:
		if value == "" {
			o.w("%sreturn true;", cond)
			return
		}
		o.w("%s{", cond)
		o.w("  new (&out_) %s(%s);", o.result, value)
		o.w("  return true;")
		o.w("}")
		return
	case o.plain:
		o.w("%s%s", cond, leaveText(n.leave, value))
		return
	}
	o.w("%s{", cond)
	o.ind++
	from := 0
	if n.leave != leaveReturn {
		from = len(o.scope) - 1
		for !o.scope[from].b.loop {
			from--
		}
	}
	if value != "" {
		o.w("%s r_ = %s;", o.result, value)
	}
	o.drops(from, false)
	switch {
	case n.leave != leaveReturn:
		o.w("%s", leaveText(n.leave, ""))
	case value != "":
		o.w("return bz::light::done(h_, h_->r_, std::move(r_));")
	default:
		o.w("return bz::light::done(h_);")
	}
	o.ind--
	o.w("}")
}

// ---------------------------------------------------------------- waits

func (o *writer) wait(w *wait) {
	o.states = append(o.states, w.at)
	if w.kind == "call" {
		slot := "h_->v_." + w.slot
		args := o.code(w.args)
		if args != "" {
			args = ", " + args
		}
		o.w("new (bz::light::enter(%s)) %s(h_%s);", slot, lightName(w.fn), args)
		o.w("h_->s = %d;", w.id)
		o.lost(w)
		o.w("if (!bz::light::call(h_, %s.ref())) return false;", slot)
		o.w("[[fallthrough]];")
		o.w("case %d:;", w.id)
		if w.res != nil {
			o.gives(w.res, fmt.Sprintf("std::move(%s.ref().r_.ref())", slot))
		}
		o.w("bz::light::over(%s);", slot)
		return
	}
	o.w("bz::light::until(h_, %s);", o.code(w.ms))
	o.w("h_->s = %d;", w.id)
	o.w("[[fallthrough]];")
	o.w("case %d:;", w.id)
	o.lost(w)
	if w.kind == "select" {
		return // the search follows
	}
	if w.kind == "sleep" {
		o.w("if (!bz::light::sleep(h_)) return false;")
		return
	}
	if w.kind == "socket" {
		o.w("if (!bz::light::socket(h_, %s)) return false;", o.code(w.on))
		o.gives(w.res, o.code(w.give))
		return
	}
	res := w.res
	again := ""
	if res.crosses {
		o.make(res, "")
		if res.owns {
			again = fmt.Sprintf("bz::light::drop(h_, %s); ", res.name)
		}
	} else {
		o.w("%s %s;", res.typ, res.name)
	}
	o.declare(res)
	args := []string{"h_", o.code(w.on)}
	if w.send != "" {
		args = append(args, o.code(w.send))
	}
	o.w("if (!bz::light::%s(%s, %s)) { %sreturn false; }", w.kind, strings.Join(args, ", "), res.name, again)
}

// gives makes res, what a wait gives, of the C++ expression from.
func (o *writer) gives(res *sym, from string) {
	if res.crosses {
		o.make(res, from)
	} else {
		o.w("%s %s = %s;", res.typ, res.name, from)
	}
	o.declare(res)
}

// lost overwrites, in a test build, all that is in scope at w and is not
// needed after it, wherever it is: a value wrongly left out of the frame is
// then seen to be wrong, even when the task was not put aside.
func (o *writer) lost(w *wait) {
	for _, s := range w.scope {
		if s.param || s.ref == refPath || w.live[s] && s.live {
			continue
		}
		name := s.slotName()
		how := "wipe"
		if inFrame(s) {
			how = "fresh"
		}
		o.w("bz::light::%s(%s);", how, name)
	}
}

// ---------------------------------------------------------------- functions

// lightFrames writes the frame of every function that a light task may wait
// in, and keeps the functions that run them for lightBodies.
func (e *emitter) lightFrames() {
	order, waits := e.prog.LightFuncs()
	e.waits = waits
	for _, f := range order {
		e.testOnly(f.File.IsTest || f.TestOnly, func() { e.lightFunc(f) })
	}
}

func (e *emitter) lightBodies() {
	for _, l := range e.light {
		e.testOnly(l.test, func() { e.b.WriteString(l.code) })
	}
}

type lightBody struct {
	test bool
	code string
}

// lightFunc writes the frame of f, and keeps the function that runs it.
func (e *emitter) lightFunc(f *check.Func) {
	fe := e.body(f)
	fe.light = true
	o := &writer{li: fe.li, fn: f, name: lightName(f), result: resultType(f), lines: lines{ind: 1}, params: map[*sym]string{}}
	params, owned := o.parameters(f)
	fe.begin(f.Decl.Body)
	fe.body(f.Decl.Body.Stmts)
	switch {
	case f.Err != nil && isUnit(f.Result):
		fe.leave(leaveReturn, "", resultType(f)+"::okv(bz::Unit{})")
	case isUnit(f.Result):
		fe.leave(leaveReturn, "", "")
	default:
		fe.line("bz::trap(\"%s ended without return\");", f.Name)
	}
	fe.li.analyse(fullName(f))

	frame := o.layout(fe.li.root, "", inFrame, true)
	room := o.layout(fe.li.root, "", inRoom, false)
	e.sizes[f] = o.size()
	o.w("switch (h_->s) {")
	o.w("default: bz::trap(\"no such state\");")
	o.w("case 0:;")
	o.w("bz::light::begin(h_, %d);", owned)
	if frame != "" {
		o.w("bz::light::fresh(h_->v_);")
	}
	o.scope = []*level{{b: fe.li.root}}
	for _, s := range fe.li.order {
		if s.param {
			o.declare(s)
		}
	}
	for _, n := range fe.li.root.nodes {
		o.node(n)
	}
	o.w("}")
	e.w("%s", o.frame(frame, params))
	e.light = append(e.light, lightBody{f.File.IsTest || f.TestOnly, o.run(room, params)})
}

// frame is the C++ type of the frame, whose variables are the members in vars, and the
// texts that say where a task waits.
func (o *writer) frame(vars string, params []lightParam) string {
	f, own := o.fn, lightOwn(o.fn)
	inner := "struct { " + vars + " } v_;"
	if o.result != "void" {
		inner = fmt.Sprintf("union { bz::Slot<%s> r_; %s };", o.result, inner)
	}
	at := []string{cquote(fmt.Sprintf("%s:%d: %s", f.File.Path, f.Decl.Span.Start.Line, f.Name))}
	for _, s := range o.states {
		at = append(at, cquote(f.File.Path+":"+s))
	}
	takes, inits := []string{"bz::light::Frame* up"}, []string{fmt.Sprintf("bz::light::Frame(up, &%s_Run, %s_At)", own, own)}
	var b strings.Builder
	fmt.Fprintf(&b, "\nnamespace %s {\nstatic bool %s_Run(bz::light::Frame* f);\nstatic const char* const %s_At[] = {%s};\n", nsOf(f.Mod.Name), own, own, strings.Join(at, ", "))
	fmt.Fprintf(&b, "struct %s : bz::light::Frame {\n", own)
	for _, p := range params {
		fmt.Fprintf(&b, "  %s\n", p.field)
		takes, inits = append(takes, p.takes), append(inits, p.init)
	}
	fmt.Fprintf(&b, "  %s\n  explicit %s(%s) : %s {}\n};\n}\n", inner, own, strings.Join(takes, ", "), strings.Join(inits, ", "))
	return b.String()
}

// run is the C++ function that goes on with a frame, once its statements are written:
// it names what is in the frame and in the room, and then has them.
func (o *writer) run(room string, params []lightParam) string {
	own := lightOwn(o.fn)
	var b strings.Builder
	fmt.Fprintf(&b, "\nnamespace %s {\n%s", nsOf(o.fn.Mod.Name), strings.Join(o.loops, ""))
	fmt.Fprintf(&b, "static bool %s_Run(bz::light::Frame* f) {\n  [[maybe_unused]] auto* const h_ = static_cast<%s*>(f);\n", own, own)
	for _, p := range params {
		fmt.Fprintf(&b, "  [[maybe_unused]] %s\n", p.name)
	}
	if room != "" {
		fmt.Fprintf(&b, "  struct { %s } room_;\n  bz::light::wipe(room_);\n", room)
	}
	for _, s := range o.li.order {
		name := s.slotName()
		switch {
		case inFrame(s):
			fmt.Fprintf(&b, "  [[maybe_unused]] auto& %s = h_->v_.%s.ref();\n", name, s.path)
		case inRoom(s):
			fmt.Fprintf(&b, "  [[maybe_unused]] auto& %s = room_.%s.ref();\n", name, s.path)
		case onStack(s):
			fmt.Fprintf(&b, "  [[maybe_unused]] %s %s{};\n  bz::light::wipe(%s);\n", s.typ, name, name)
		}
	}
	b.WriteString(o.b.String() + "}\n}\n")
	return b.String()
}

// lightParam is a parameter in a frame: the member that holds it, what the constructor
// takes and how that sets the member, and the name that the body has for it.
type lightParam struct{ field, takes, init, name string }

// parameters gives those of f, and how many the frame owns. What the caller keeps is
// held by its address.
//
// Each parameter is a member of its own from the start of the frame to its end.
// None is ever left out, shares its room or is overwritten at a wait, whatever
// is needed after it (inFrame, inRoom and lost pass over them). So liveness has
// nothing to say about a parameter, and a list taken as sink that nothing names
// after a wait is still there to be released: lightFunc declares the parameters
// in the outermost block, so every way out releases it (drops).
func (o *writer) parameters(f *check.Func) (params []lightParam, owned int) {
	for _, p := range f.Params {
		t, n := ctype(p.Type), varName(p.Var)
		s := o.li.sym(n)
		s.param, s.typ = true, t
		o.params[s] = n
		s.addr = types.Lent(p.Type)
		how := passed(p)
		if how == byMove {
			s.owns = true
			owned++
		}
		if how == toChange || how == toRead {
			if s.isConst = how == toRead; s.isConst {
				t = "const " + t
			}
			params = append(params, lightParam{
				field: fmt.Sprintf("%s* p_%s;", t, n),
				takes: fmt.Sprintf("%s& a_%s", t, n),
				init:  fmt.Sprintf("p_%s(std::addressof(a_%s))", n, n),
				name:  fmt.Sprintf("%s& %s = *h_->p_%s;", t, n, n),
			})
			continue
		}
		// No frame is ever destroyed: the body releases what is owned.
		params = append(params, lightParam{
			field: fmt.Sprintf("%s p_%s;", t, n),
			takes: fmt.Sprintf("%s a_%s", t, n),
			init:  fmt.Sprintf("p_%s(std::move(a_%s))", n, n),
			name:  fmt.Sprintf("%s& %s = h_->p_%s;", t, n, n),
		})
	}
	return params, owned
}
