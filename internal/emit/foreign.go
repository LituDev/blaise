// Foreign functions (spec 14): each becomes a C++ function that evaluates
// the contract's expression, maps its raw result to an error, checks the
// declared range and wraps owned handles.

package emit

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// includes emits the headers of the foreign libraries. Windows headers
// would otherwise define min and max as macros.
func (e *emitter) includes() {
	var hs []string
	for _, m := range e.prog.Mods {
		if m.Foreign != nil {
			hs = append(hs, m.Foreign.Header)
		}
	}
	for _, m := range e.prog.Mods {
		if isProc(m) {
			e.w("static bz::proc::Child %s(%s);\n", procChild(m), cquote(nsOf(m.Name)))
		}
	}
	for _, m := range e.prog.Mods {
		if m.Foreign != nil && callsBack(m) {
			e.w("static BZ_THREAD_LOCAL unsigned %s = 0;\n", inLibrary(m.Name))
		}
	}
	if len(hs) == 0 {
		return
	}
	// Those of the system in one order, whatever the program uses. After them the
	// project's own and the library's, put in so that what is generated is whole:
	// a contract's comes after those of the contracts it uses, as Mods do.
	var own []string
	hs = slices.DeleteFunc(hs, func(h string) bool {
		text, ok := e.prog.Proj.Headers[h]
		if ok && !slices.Contains(own, text) {
			own = append(own, text)
		}
		return ok
	})
	sort.Strings(hs)
	e.w("#ifndef NOMINMAX\n#define NOMINMAX\n#endif\n")
	for _, h := range slices.Compact(hs) {
		e.w("#include <%s>\n", h)
	}
	for _, text := range own {
		e.w("%s\n", text)
	}
}

// callbackArg is the C function pointer a foreign function receives for
// fn: a trampoline that tests what C passes against what the contract says of
// it, and when C calls, then calls fn.
func callbackArg(fn *check.Func, cb *types.Callback) string {
	var l lines
	line := l.w
	name := cb.Module + "." + cb.Name
	switch cb.When {
	case "call":
		line("if (bz::During<%s>::calls == 0) bz::trap(%s);", callbackTag(fn), cquote(name+" was called after the call it was given to had returned, or on another thread"))
	case "library":
		line("if (%s == 0) bz::trap(%s);", inLibrary(cb.Module), cquote(name+" was called outside any call into its library, or on another thread"))
	case "thread":
		line("static std::atomic<bool> busy_ = false; const bz::Alone alone_(busy_, %s);", cquote(name+" was called on two threads at once"))
	}
	var args []string
	for i, pt := range cb.Params {
		raw := fmt.Sprintf("bz::nth<%d>(a_...)", i)
		if cb.Exprs[i] != "" {
			raw = "(" + given(cb.Exprs[i]) + ")"
		}
		v := fmt.Sprintf("v%d_", i)
		switch t := pt.(type) {
		case *types.Int:
			line("const auto r%d_ = %s;", i, raw)
			trapOutside(line, fmt.Sprintf("bz::I(r%d_)", i), t, name+" received an argument outside its declared range")
			args = append(args, fmt.Sprintf("static_cast<%s>(r%d_)", ctype(pt), i))
		case *types.Coll:
			line("%s %s = bz::lent<%s>(%s, (%s), %s);", ctype(pt), v, ctype(pt), raw, given(cb.Lens[i]), cquote(name+" received a null pointer or a negative length"))
			args = append(args, v)
		case *types.Text:
			line("const char* s%d_ = %s; if (s%d_ == nullptr) bz::trap(%s);", i, raw, i, cquote(name+" received a null string"))
			line("const %s %s = bz::from_cstr<%d>(s%d_, %s);", ctype(pt), v, t.Max, i, cquote(name+" received a string longer than its bound or not UTF-8"))
			args = append(args, v)
		case *types.Record:
			line("const auto& r%d_ = %s; %s %s{};", i, raw, ctype(pt), v)
			for _, fd := range t.Fields {
				fromC(line, v+"."+fd.Name+"_", fmt.Sprintf("r%d_.%s", i, fd.Member()), fd.Type, fmt.Sprintf("%s received field %s outside its declared range", name, fd.Name))
			}
			args = append(args, v)
		default:
			args = append(args, fmt.Sprintf("static_cast<%s>(%s)", ctype(pt), raw))
		}
	}
	line("return %s(%s);", funcName(fn), strings.Join(args, ", "))
	made := fmt.Sprintf("bz::callback<%s>([]([[maybe_unused]] auto... a_) noexcept { %s})", ctype(cb), strings.ReplaceAll(l.b.String(), "\n", " "))
	if cb.When == "call" {
		return fmt.Sprintf("bz::During<%s>::with(%s)", callbackTag(fn), made)
	}
	return made
}

// callbackTag is a type for each function that is given to C.
func callbackTag(fn *check.Func) string {
	return fmt.Sprintf("bz::Tag<&%s>", funcName(fn))
}

// given is the C++ of a contract's callback clause, with $1 for the first thing
// that C passes.
func given(text string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		j := i + 1
		for j < len(text) && text[j] >= '0' && text[j] <= '9' {
			j++
		}
		n, err := strconv.Atoi(text[i+1 : max(j, i+1)])
		if text[i] != '$' || err != nil || n < 1 {
			b.WriteByte(text[i])
			continue
		}
		fmt.Fprintf(&b, "bz::nth<%d>(a_...)", n-1)
		i = j - 1
	}
	return b.String()
}

// inLibrary is the variable that counts the calls this thread is in, of those
// into the library of module m that may call back.
func inLibrary(m string) string { return "bz_in_" + nsOf(m) }

// callsBack reports whether some callback of m is called during any call into it.
func callsBack(m *check.Mod) bool {
	for _, f := range m.Funcs {
		for _, p := range f.Params {
			if cb, ok := p.Type.(*types.Callback); ok && cb.When == "library" {
				return true
			}
		}
	}
	return false
}

func isColl(t types.Type) bool {
	_, ok := t.(*types.Coll)
	return ok
}

// foreignArg is the C++ text a reference to a parameter stands for.
func foreignArg(s check.Seg) string {
	p := s.Param
	name := "p_" + p.Name + "_"
	if cRecord(p.Type) != nil {
		if s.Part == "ptr" {
			return "&s_" + p.Name
		}
		return "s_" + p.Name
	}
	switch s.Part {
	case "cstr":
		return "c_" + p.Name + ".data"
	case "ptr":
		if p.Mode == ast.ModeSet && !isColl(p.Type) {
			return "o_" + p.Name
		}
		if ct, ok := p.Type.(*types.Coll); ok && cRecord(ct.Elem) != nil {
			return fmt.Sprintf("bz::as_c<%s>(%s.data)", cRecord(ct.Elem).CType, name)
		}
		return name + ".data"
	case "len":
		return name + ".len"
	case "cap":
		switch t := p.Type.(type) {
		case *types.Coll:
			return fmt.Sprintf("%d", t.Cap)
		case *types.Text:
			return fmt.Sprintf("%d", t.Max)
		}
	}
	if _, ok := p.Type.(*types.Owned); ok {
		if p.Mode == ast.ModeSink {
			return name + ".release()"
		}
		return name + ".get()"
	}
	return name
}

func (e *emitter) foreign(f *check.Func) {
	if f.Foreign.Proc != nil {
		e.procForeign(f)
	} else {
		e.cppForeign(f, signature(f, funcName(f)), "")
		if e.waitsLight(f) {
			e.cppForeign(f, lightForeign(f, lightName(f)), "bz::tls::connect(")
		}
	}
}

// waitsLight reports whether f is called by light tasks as a wait (waitForeign).
func (e *emitter) waitsLight(f *check.Func) bool {
	return f.SocketWait() && e.prog.HasLight()
}

// lightForeign is the signature of f's version for light tasks. It is called before the
// wait, to begin, and after it, for what f gives: st_ knows which.
func lightForeign(f *check.Func, name string) string {
	return strings.TrimSuffix(signature(f, name), ")") + ", bz::tls::Start& st_)"
}

// foreignArgs emits what the parameters of f need before the call: slots for what
// C writes, strings that end with a zero, and C structs.
func foreignArgs(f *check.Func, line func(string, ...any), fail func(int) string) {
	ff := f.Foreign
	for _, p := range ff.Outs {
		line("bz::OutSlot o_%s;", p.Name)
	}
	for _, p := range ff.CStrs {
		t := p.Type.(*types.Text)
		line("bz::CStr<%d> c_%s;", t.Max, p.Name)
		line("if (!c_%s.set(p_%s_.view())) %s", p.Name, p.Name, fail(ff.Nul))
	}
	for _, p := range ff.Structs {
		r := cRecord(p.Type)
		line("%s s_%s{};", r.CType, p.Name)
		if p.Mode != ast.ModeSet {
			toC(line, "s_"+p.Name, "p_"+p.Name+"_", r, fullName(f)+": ", " of "+p.Name)
		}
	}
	for _, p := range f.Params {
		if ct, ok := p.Type.(*types.Coll); ok && cRecord(ct.Elem) != nil {
			sameLayout(line, cRecord(ct.Elem))
		}
	}
}

// cppForeign emits the function sig that runs a C++ foreign call. parted is the start of
// one that st_ has in parts, if it does.
func (e *emitter) cppForeign(f *check.Func, sig, parted string) {
	ff := f.Foreign
	l := lines{ind: 1}
	line, fail := l.w, func(variant int) string { return failWith(f, variant) }
	where := fullName(f)
	foreignArgs(f, line, fail)
	// The few instructions behind these are the runtime's own, and all that they
	// give is tested in every build but one that trusts proofs: there the tests
	// would cost more than what they test.
	own := f.Mod.IsStd("std.math.bits") || f.Mod.IsStd("std.simd")
	checked := func(format string, a ...any) {
		if own && strings.HasPrefix(format, "if (") {
			format = "if constexpr (!bz::trust_proofs) " + format
		}
		line(format, a...)
	}
	olds, ensures := foreignEnsures(f)
	for _, o := range olds {
		line("%s", o)
	}
	if callsBack(f.Mod) {
		to := inLibrary(f.Mod.Name) + " + 1"
		if f.Decl.Foreign.NoCallbacks {
			to = "0"
		}
		line("const bz::Set in_(%s, %s);", inLibrary(f.Mod.Name), to)
	}
	var expr strings.Builder
	for _, s := range ff.Segs {
		if s.Param == nil {
			expr.WriteString(s.Text)
		} else {
			expr.WriteString(foreignArg(s))
		}
	}
	call := expr.String()
	if parted != "" {
		call = "st_.call_(" + strings.TrimPrefix(call, parted)
	}
	res := f.Result
	discard := isUnit(f.Result) && len(ff.Results) == 0
	if ff.Throws >= 0 {
		line("auto call_ = [&]() { return (%s); };", call)
		if discard {
			line("try { call_(); } catch (...) { %s }", fail(ff.Throws))
		} else {
			line("decltype(call_()) raw_{};")
			line("try { raw_ = call_(); } catch (...) { %s }", fail(ff.Throws))
		}
	} else {
		// nothrow: an exception escaping the expression stops the program.
		if discard {
			line("[&]() noexcept { (void)(%s); }();", call)
		} else {
			line("auto raw_ = [&]() noexcept { return (%s); }();", call)
		}
	}
	for _, r := range ff.Results {
		test := resultTests[r.Test]
		if r.Variant >= 0 {
			line("if (%s) %s", test, fail(r.Variant))
			continue
		}
		line("if (%s) {", test)
		code := "static_cast<long long>(raw_)"
		if r.Test == "null" {
			code = "errno" // a null pointer has no code; the C library's does
		}
		line("  switch (%s) {", code)
		for i, v := range f.Err.Variants {
			if v.Code != nil {
				line("    case %s: %s", lit(v.Code), fail(i))
			}
		}
		line("    default: %s", fail(r.Fallback))
		line("  }")
		line("}")
	}
	val := foreignResult(f, checked)
	for _, p := range ff.Structs {
		if p.Mode == ast.ModeLet {
			continue
		}
		for _, fd := range cRecord(p.Type).Fields {
			fromC(line, "p_"+p.Name+"_"+"."+fd.Name+"_", "s_"+p.Name+"."+fd.Member(), fd.Type, fmt.Sprintf("%s set field %s of %s outside its declared range", where, fd.Name, p.Name))
		}
	}
	for _, p := range ff.Sets {
		line("p_%s_.len = static_cast<std::size_t>(raw_);", p.Name)
	}
	for _, p := range ff.Outs {
		if it, ok := p.Type.(*types.Int); ok {
			trapOutside(line, "o_"+p.Name+".value()", it, where+" set "+p.Name+" outside its declared range")
			line("p_%s_ = static_cast<%s>(o_%s.value());", p.Name, ctype(p.Type), p.Name)
		} else {
			line("p_%s_ = o_%s.value() != 0;", p.Name, p.Name)
		}
	}
	if len(ensures) > 0 {
		if _, isInt := res.(*types.Int); isInt || res == types.Bool {
			line("const auto r_ = %s;", val)
			val = "r_"
		}
		for _, e := range ensures {
			checked("if (!%s) bz::trap(%s);", e.holds, e.why)
		}
	}
	switch {
	case f.Err != nil:
		line("return %s::okv(%s);", resultType(f), val)
	case byRef(f):
		// foreignResult wrote it
	case !isUnit(f.Result):
		line("return %s;", val)
	}
	e.w("\n%s {\n%s}\n", sig, l.b.String())
}

// resultTests are the C++ conditions on raw_ that the tests of a contract name: the
// call failed when one holds.
var resultTests = map[string]string{
	"negative": "raw_ < 0", "zero": "raw_ == 0", "nonzero": "raw_ != 0",
	"null": "raw_ == decltype(raw_){}", "false": "!raw_",
}

// foreignResult emits, through line, the checks that turn raw_, the value
// a C++ foreign call returned, into f's result, and returns the expression
// that holds it.
func foreignResult(f *check.Func, line func(string, ...any)) string {
	res, where := f.Result, fullName(f)
	switch rt := res.(type) {
	case *types.Int:
		trapOutside(line, "bz::I(raw_)", rt, where+" returned a value outside its declared range")
		return fmt.Sprintf("static_cast<%s>(raw_)", ctype(f.Result))
	case *types.Owned:
		return fmt.Sprintf("%s(raw_)", ctype(f.Result))
	case *types.Text:
		// The pointer stays the library's; the text is copied, checked.
		line("const char* s_ = raw_;")
		line("if (s_ == nullptr) bz::trap(%s);", cquote(where+" returned a null string"))
		return fmt.Sprintf("bz::from_cstr<%d>(s_, %s)", rt.Max, cquote(where+" returned a string longer than its bound or not UTF-8"))
	case *types.Coll:
		if byRef(f) {
			line("bz::from_c(r_out, raw_);")
			return ""
		}
		line("%s v_;", ctype(f.Result))
		line("bz::from_c(v_, raw_);")
		return "v_"
	case *types.Record:
		line("%s v_{};", ctype(f.Result))
		for _, fd := range rt.Fields {
			fromC(line, "v_."+fd.Name+"_", "raw_."+fd.Member(), fd.Type, fmt.Sprintf("%s returned field %s outside its declared range", where, fd.Name))
		}
		if f.Err != nil {
			return "std::move(v_)"
		}
		return "v_" // returned whole: copy elision
	}
	switch res {
	case types.Bool:
		return "static_cast<bool>(raw_)"
	case types.F32, types.F64:
		return fmt.Sprintf("static_cast<%s>(raw_)", ctype(res))
	}
	return "bz::Unit{}"
}

// toC emits the statements that store the record src of type r in the C struct
// dst, a struct in it and an array too; before and after go around the name of a
// field in the message.
func toC(line func(string, ...any), dst, src string, r *types.Record, before, after string) {
	for _, fd := range r.Fields {
		d, s := dst+"."+fd.Member(), src+"."+fd.Name+"_"
		switch t := fd.Type.(type) {
		case *types.Record:
			toC(line, d, s, t, before, " of "+fd.Name+after)
		case *types.Coll:
			line("bz::array_to_c(%s, %s);", d, s)
		default:
			line("%s = bz::to_c<decltype(%s)>(%s, %s);", d, d, s, cquote(before+"field "+fd.Name+after+" does not fit its C member"))
		}
	}
}

// sameLayout emits the proof that r lies in memory as the C struct that it
// mirrors does, so that C can read a list of them where it is.
func sameLayout(line func(string, ...any), r *types.Record) {
	why := cquote(r.Name + " is not laid out as " + r.CType + ": a list of them needs the same fields, each of the same size, in the same order")
	line("static_assert(sizeof(%s) == sizeof(%s), %s);", ctype(r), r.CType, why)
	for _, fd := range r.Fields {
		line("static_assert(offsetof(%s, %s_) == offsetof(%s, %s) && bz::same_kind<decltype(%s::%s_), decltype(%s::%s)>, %s);",
			ctype(r), fd.Name, r.CType, fd.Member(), ctype(r), fd.Name, r.CType, fd.Member(), why)
		if in := cRecord(fd.Type); in != nil {
			sameLayout(line, in)
		}
	}
}

// fromC emits the statements that store the C member src in the Blaise
// field dst of type t: integers are checked against their declared range.
func fromC(line func(string, ...any), dst, src string, t types.Type, what string) {
	switch u := t.(type) {
	case *types.Record:
		for _, fd := range u.Fields {
			fromC(line, dst+"."+fd.Name+"_", src+"."+fd.Member(), fd.Type, what)
		}
	case *types.Coll:
		line("bz::from_c(%s, %s);", dst, src)
	case *types.Int:
		trapOutside(line, "bz::I("+src+")", u, what)
		line("%s = static_cast<%s>(%s);", dst, ctype(t), src)
	default:
		if u == types.Bool {
			line("%s = %s != 0;", dst, src)
		} else {
			line("%s = static_cast<%s>(%s);", dst, ctype(t), src)
		}
	}
}

// cRecord returns t as a record that mirrors a C struct, or nil.
func cRecord(t types.Type) *types.Record {
	if r, ok := t.(*types.Record); ok && r.CType != "" {
		return r
	}
	return nil
}

// withoutIdle leaves out, of the library's own project, what binds a library that
// nothing there uses: it is checked, but whoever tests the rest need not have
// it installed.
func withoutIdle(prog *check.Program) *check.Program {
	if !prog.Proj.IsStd() {
		return prog
	}
	used := map[string]bool{}
	for _, m := range prog.Mods {
		for _, f := range m.Files {
			for _, u := range f.AST.Uses {
				var path []string
				for _, id := range u.Path {
					path = append(path, id.Name)
				}
				used[strings.Join(path, ".")] = true
			}
		}
	}
	p := *prog
	p.Mods = nil
	for _, m := range prog.Mods {
		if m.Foreign == nil || len(m.Foreign.Links) == 0 || used[m.Name] {
			p.Mods = append(p.Mods, m)
		}
	}
	return &p
}

// ForeignFlags returns the compiler and linker flags of the foreign
// libraries prog links (spec 14): pkg-config's when it knows the library,
// -l<lib> otherwise.
func ForeignFlags(prog *check.Program, native bool) (cflags, libs []string) {
	prog = withoutIdle(prog)
	seen := map[string]bool{}
	for _, m := range prog.Mods {
		if m.Foreign == nil {
			continue
		}
		for _, l := range m.Foreign.Links {
			if seen[l] {
				continue
			}
			seen[l] = true
			c, err1 := pkgConfig(native, "--cflags", l)
			k, err2 := pkgConfig(native, "--libs", l)
			if err1 == nil && err2 == nil {
				cflags = append(cflags, c...)
				if !native {
					// The rest of a Windows program is linked statically, which
					// would leave out a library that is a DLL.
					k = slices.Concat([]string{"-Wl,-Bdynamic"}, k, []string{"-Wl,-Bstatic"})
				}
				libs = append(libs, k...)
				continue
			}
			libs = append(libs, "-l"+l)
		}
	}
	if usesProc(prog) {
		libs = append(libs, "-pthread")
	}
	if usesNet(prog) && !native {
		libs = append(libs, "-lws2_32") // Winsock, for Net and std.net.udp
	}
	return cflags, libs
}

// windowsPackages names the directories of the .pc files of libraries for
// Windows, for a build on another system; Rust's pkg-config crate reads the same.
const windowsPackages = "PKG_CONFIG_PATH_x86_64_w64_mingw32"

// pkgConfig asks for the flags of a library. This system's own libraries are of
// no use to a build for Windows, so that looks in windowsPackages alone.
func pkgConfig(native bool, what, lib string) ([]string, error) {
	cmd := exec.Command("pkg-config", what, lib)
	if !native {
		dirs := os.Getenv(windowsPackages)
		if dirs == "" {
			return nil, errors.New(windowsPackages + " is not set")
		}
		cmd.Env = append(os.Environ(), "PKG_CONFIG_LIBDIR="+dirs, "PKG_CONFIG_PATH=")
	}
	out, err := cmd.Output()
	return strings.Fields(string(out)), err
}

// usesNet reports whether prog needs the socket part of the runtime
// (BZ_NET): it opens sockets, or uses std.net.udp, std.net.dns or
// std.crypto.tls.
func usesNet(prog *check.Program) bool {
	return hasSockets(prog) || usesStd(prog, "std.net.udp") || usesStd(prog, "std.net.dns")
}

// hasSockets reports whether prog needs those of Net (bz::sock).
func hasSockets(prog *check.Program) bool {
	return prog.Net || usesStd(prog, "std.crypto.tls")
}

// usesStd reports whether prog uses the module name of the standard library.
func usesStd(prog *check.Program, name string) bool {
	return slices.ContainsFunc(prog.Mods, func(m *check.Mod) bool { return m.IsStd(name) })
}
