// The C entry points of a library (spec 14.1): a header that C or C++ code
// includes, and the functions behind it. Nothing proves what a C caller
// passes, so every argument is tested where it comes in: integers against
// their ranges, lengths against capacities, text for UTF-8. A function with
// a `requires` clause is left out: only a Blaise caller can prove it.

package emit

import (
	"fmt"
	"maps"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// noComment keeps the text of a comment from ending it or starting another.
var noComment = strings.NewReplacer("*/", "* /", "/*", "/ *")

// cFunc is one public function seen from C.
type cFunc struct {
	f    *check.Func
	name string
}

// capi collects what a library shows to C.
type capi struct {
	prog  *check.Program
	lib   string
	funcs []*cFunc     // what C can call
	left  []string     // what it cannot, each with the reason
	named []types.Type // records, enums and ids, each after what it uses
	owner map[string]owner
}

// owner is what has a name in the header.
type owner struct {
	of any // the function or the type
	is string
}

// failure is an error as what functions fail with, not as a value.
type failure struct{ *types.Enum }

// cKeywords are the words a parameter or a field of the header cannot be named:
// the keywords of C and of C++, and the types that the header itself uses.
var cKeywords = func() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(`
		alignas alignof and and_eq asm auto bitand bitor bool break case catch char char8_t char16_t char32_t
		class co_await co_return co_yield compl concept const const_cast consteval constexpr constinit continue
		decltype default delete do double dynamic_cast else enum explicit export extern false float for friend
		goto if inline int long mutable namespace new noexcept not not_eq nullptr operator or or_eq private
		protected public register reinterpret_cast requires restrict return short signed sizeof static
		static_assert static_cast struct switch template this thread_local throw true try typedef typeid
		typename typeof typeof_unqual union unsigned using virtual void volatile wchar_t while xor xor_eq
		int8_t int16_t int32_t int64_t size_t uint8_t uint16_t uint32_t uint64_t`) {
		words[w] = true
	}
	return words
}()

func cParam(name string) string {
	if cKeywords[name] {
		return name + "_"
	}
	return name
}

// HasCAPI reports whether prog is a library, which gets a C header.
func HasCAPI(prog *check.Program) bool {
	return prog.Proj.Manifest.Kind == "lib" && prog.Main == nil
}

func newCAPI(prog *check.Program) *capi {
	c := &capi{prog: prog, lib: prog.Proj.Manifest.Name, owner: map[string]owner{}}
	for _, m := range prog.Mods {
		if m.Foreign != nil || m.TestOnly || m.Std || m.Name == "main" {
			continue
		}
		for _, f := range m.Funcs {
			if !m.Public[f.Name] || f.Inst > 0 {
				continue
			}
			cf := &cFunc{f, c.prefix(m.Name) + f.Name}
			reason := c.why(f)
			if reason == "" {
				reason = c.claim(cf)
			}
			if reason == "" {
				c.funcs = append(c.funcs, cf)
			} else {
				c.left = append(c.left, fullName(f)+": "+reason)
			}
		}
	}
	return c
}

// prefix is what every C name of a module starts with.
func (c *capi) prefix(mod string) string {
	return c.lib + "_" + strings.ReplaceAll(mod, ".", "_") + "_"
}

// why says what keeps C from calling f, or "".
func (c *capi) why(f *check.Func) string {
	switch {
	case f.Foreign != nil || f.Decl == nil || f.Decl.Body == nil:
		return "it is not an ordinary function"
	case len(f.Requires) > 0:
		return "it has a requires clause, which only a Blaise caller can prove"
	case f.Err != nil && f.Err.HasPayload():
		return fmt.Sprintf("its error %s carries values", f.Err.Name)
	}
	for _, p := range f.Params {
		if l, ok := p.Type.(*types.Coll); ok && l.Lent && !sameBytes(l.Elem) {
			return fmt.Sprintf("parameter %s is a %s, whose elements would need a check each", p.Name, p.Type)
		}
		if n := sizeOfC(p.Type); n >= bigLocal && c.prog.Proj.Manifest.Bare {
			return fmt.Sprintf("parameter %s is a %s, too large to copy to a kernel's stack: take a View", p.Name, p.Type)
		}
		if !plain(p.Type) && !buffer(p.Type) {
			return fmt.Sprintf("parameter %s is a %s", p.Name, p.Type)
		}
	}
	if n := sizeOfC(f.Result); n >= bigLocal && c.prog.Proj.Manifest.Bare {
		return fmt.Sprintf("its %s is too large for a kernel's stack: take it as an inout growable list", f.Result)
	}
	if r := f.Result; !isUnit(r) && !plain(resultValue(r)) && !buffer(r) {
		return fmt.Sprintf("it returns a %s", r)
	}
	return c.clash(f)
}

// cArg is one parameter of a C function: its type, its name, and what it is.
type cArg struct{ typ, name, is string }

// args are the C parameters that a value of type t crosses as: a list buf as
// buf and buf_len, and buf_cap when it is written.
func (c *capi) args(name, is string, t types.Type, written bool) []cArg {
	length := cArg{"size_t", name + "_len", "the length of " + is}
	switch {
	case types.Edited(t):
		return []cArg{{c.elemC(t) + "*", name, is}, length}
	case buffer(t) && written:
		length.typ += "*"
		return []cArg{{c.elemC(t) + "*", name, is}, {"size_t", name + "_cap", "the capacity of " + is}, length}
	case buffer(t):
		return []cArg{{"const " + c.elemC(t) + "*", name, is}, length}
	case written:
		return []cArg{{c.cType(resultValue(t)) + "*", name, is}}
	}
	return []cArg{{c.cType(t), name, is}}
}

func (c *capi) argsOf(f *check.Func) (all []cArg) {
	for _, p := range f.Params {
		all = append(all, c.args(cParam(p.Name), p.Name, p.Type, passed(p) == toChange)...)
	}
	if !isUnit(f.Result) {
		all = append(all, c.args("result", "the result", f.Result, true)...)
	}
	return all
}

// clash reports a C parameter name that two parameters would share, as one
// that is named buf_len or result.
func (c *capi) clash(f *check.Func) string {
	owner := map[string]string{}
	for _, a := range c.argsOf(f) {
		if prev, ok := owner[a.name]; ok {
			return fmt.Sprintf("%s and %s would share the C name %s", prev, a.is, a.name)
		}
		owner[a.name] = a.is
	}
	return ""
}

// claim takes the C names that cf and its types need, or says which of them
// something else has: C has no dots, so c of a.b and b_c of a are one name.
func (c *capi) claim(cf *cFunc) string {
	taken, clash := map[string]owner{}, ""
	need := func(name, is string, of any) bool {
		has, ok := c.owner[name]
		if !ok {
			has, ok = taken[name]
		}
		switch {
		case !ok:
			taken[name] = owner{of, is}
		case has.of != of:
			clash = fmt.Sprintf("the C name of %s, %s, is that of %s", is, name, has.is)
		}
		return !ok
	}
	var named []types.Type
	var note func(t types.Type)
	note = func(t types.Type) {
		new := false
		switch x := t.(type) {
		case *types.Record:
			if new = need(c.cType(t), x.Module+"."+x.Name, t); new {
				for _, f := range x.Fields {
					note(f.Type)
				}
			}
		case *types.Enum:
			new = need(c.cType(t), x.Module+"."+x.Name, t)
		case *types.RowId:
			new = need(c.cType(t), x.Table.Module+"."+x.Name, t)
		}
		if new {
			named = append(named, t) // after what it uses
		}
	}
	need(cf.name, fullName(cf.f), cf.f)
	for _, p := range cf.f.Params {
		note(elemOf(p.Type))
	}
	note(elemOf(resultValue(cf.f.Result)))
	if e := cf.f.Err; e != nil { // its constants count from 1, and those of a value from 0
		need(c.cType(e), "what fails with "+e.Name, failure{e})
	}
	if clash == "" {
		maps.Copy(c.owner, taken)
		c.named = append(c.named, named...)
	}
	return clash
}

// cType is the C name of a plain type.
func (c *capi) cType(t types.Type) string {
	switch x := t.(type) {
	case *types.Int:
		return strings.TrimPrefix(intType(x), "std::")
	case types.Basic:
		switch x {
		case types.F32:
			return "float"
		case types.F64:
			return "double"
		}
		return "bool"
	case *types.Enum:
		return c.prefix(x.Module) + x.Name
	case *types.Record:
		return c.prefix(x.Module) + x.Name
	case *types.RowId:
		return c.prefix(x.Table.Module) + x.Name
	}
	return "void"
}

// elemC is the C type of what a buffer holds.
func (c *capi) elemC(t types.Type) string {
	if l, ok := t.(*types.Coll); ok {
		return c.cType(l.Elem)
	}
	return "char"
}

// errors lists the error types the functions fail with.
func (c *capi) errors() []*types.Enum {
	var out []*types.Enum
	seen := map[*types.Enum]bool{}
	for _, cf := range c.funcs {
		if e := cf.f.Err; e != nil && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

func (c *capi) upper() string { return strings.ToUpper(c.lib) }

// decls writes the types, the status codes and the prototypes: the body of
// the header, and what the functions behind it are compiled against.
func (c *capi) decls(b *strings.Builder) {
	w := func(format string, args ...any) { fmt.Fprintf(b, format, args...) }
	up := c.upper()
	w("/* What every function returns. A positive value is the error the function\n")
	w(" * failed with, one of the constants of its error type below. */\n")
	w("#define %s_OK 0\n", up)
	w("#define %s_BAD_ARGUMENT (-1) /* out of its range, too long, not UTF-8, or a null pointer */\n", up)
	w("#define %s_TOO_SMALL (-2)    /* an output buffer is too small; its length says what is needed */\n", up)
	w("#define %s_NONE (-3)         /* there is no such value */\n", up)
	w("#define %s_NO_MEMORY (-4)    /* no memory to take an argument in; the function did not run */\n", up)
	for _, t := range c.named {
		w("\n")
		switch x := t.(type) {
		case *types.Enum:
			n := c.cType(x)
			w("typedef uint8_t %s;\nenum {\n", n)
			for i, v := range x.Variants {
				w("  %s_%s = %d,\n", n, v.Name, i)
			}
			w("};\n")
		case *types.RowId:
			w("/* Names one row of %s. It stops being valid when the row is removed. */\n", x.Table.Name)
			w("typedef struct {\n  uint32_t slot;\n  uint32_t gen;\n} %s;\n", c.cType(x))
		case *types.Record:
			w("typedef struct {\n")
			for _, f := range x.Fields {
				w("  %s %s;%s\n", c.cType(f.Type), cParam(f.Name), rangeNote(f.Type))
			}
			w("} %s;\n", c.cType(x))
		}
	}
	for _, e := range c.errors() {
		n := c.cType(e)
		w("\nenum {\n")
		for i, v := range e.Variants {
			w("  %s_%s = %d,\n", n, v.Name, i+1)
		}
		w("};\n")
	}
	w("\n/* Empties every table and gives every state its first value. */\nvoid %s_reset(void);\n", c.lib)
	for _, cf := range c.funcs {
		w("\n")
		if doc := c.doc(cf.f); len(doc) == 1 {
			w("/* %s */\n", noComment.Replace(doc[0]))
		} else if len(doc) > 1 {
			for i, l := range doc {
				lead := " * "
				if i == 0 {
					lead = "/* "
				}
				w("%s\n", strings.TrimRight(lead+noComment.Replace(l), " "))
			}
			w(" */\n")
		}
		w("%s;\n", c.proto(cf))
	}
	if len(c.left) > 0 {
		w("\n/* Not callable from C:\n")
		for _, l := range c.left {
			w(" *   %s\n", l)
		}
		w(" */\n")
	}
}

// rangeNote says the range of an integer narrower than its C type.
func rangeNote(t types.Type) string {
	x, ok := t.(*types.Int)
	if !ok || fullWidth(x) {
		return ""
	}
	return fmt.Sprintf(" /* %s..=%s */", x.Lo, x.Hi)
}

// doc is the documentation of f in its .api.blz, with the ranges and
// capacities C does not show.
func (c *capi) doc(f *check.Func) []string {
	var out []string
	if f.ClauseFile != nil && f.ClauseFile.AST != nil {
		for _, it := range f.ClauseFile.AST.Items {
			if d, ok := it.(*ast.FnDecl); ok && d.Name.Name == f.Name {
				for _, l := range d.Doc.Lines {
					out = append(out, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "///")))
				}
			}
		}
	}
	for _, p := range f.Params {
		switch x := p.Type.(type) {
		case *types.Int:
			if !fullWidth(x) {
				out = append(out, fmt.Sprintf("%s: %s..=%s", cParam(p.Name), x.Lo, x.Hi))
			}
		case *types.Coll:
			out = append(out, fmt.Sprintf("%s: at most %d", cParam(p.Name), x.Cap))
		case *types.Text:
			out = append(out, fmt.Sprintf("%s: UTF-8, at most %d bytes", cParam(p.Name), x.Max))
		}
	}
	return out
}

// proto is the C prototype of a function.
func (c *capi) proto(cf *cFunc) string {
	var ps []string
	for _, a := range c.argsOf(cf.f) {
		ps = append(ps, a.typ+" "+a.name)
	}
	if len(ps) == 0 {
		ps = []string{"void"}
	}
	return fmt.Sprintf("int %s(%s)", cf.name, strings.Join(ps, ", "))
}

// CHeader returns the header a C or C++ program includes to call the
// library prog.
func CHeader(prog *check.Program) string {
	c := newCAPI(prog)
	var b strings.Builder
	guard := c.upper() + "_H"
	fmt.Fprintf(&b, "/* Generated by blaise from project %s. Do not edit.\n", c.lib)
	b.WriteString(" *\n * The library keeps its tables and states in one place: call it from one\n")
	std := "#include <stdbool.h>\n#include <stddef.h>\n#include <stdint.h>\n"
	if prog.Proj.Manifest.Bare {
		fmt.Fprintf(&b, " * thread at a time, and call %s_reset() before anything else.\n", c.lib)
		b.WriteString(" * Supply blaise_trap, which must not return, and where the library has growable\n")
		b.WriteString(" * lists blaise_realloc (NULL when there is no memory) and blaise_free. */\n")
		std = "#ifdef __KERNEL__\n#include <linux/types.h>\n#else\n" + std + "#endif\n"
	} else {
		b.WriteString(" * thread at a time. Link the object file with a C++ compiler driver. */\n")
	}
	fmt.Fprintf(&b, "#ifndef %s\n#define %s\n\n%s\n", guard, guard, std)
	b.WriteString("#ifdef __cplusplus\nextern \"C\" {\n#endif\n\n")
	if prog.Proj.Manifest.Bare {
		b.WriteString("void blaise_trap(const char* what);\nvoid* blaise_realloc(void* p, size_t bytes);\nvoid blaise_free(void* p);\n\n")
	}
	c.decls(&b)
	b.WriteString("\n#ifdef __cplusplus\n}\n#endif\n\n#endif\n")
	return b.String()
}

// capi writes the functions behind the header.
func (e *emitter) capi() {
	c := newCAPI(e.prog)
	var b strings.Builder
	// The declarations carry the header's guard, so that a file that
	// includes both the header and this one sees them once.
	guard := c.upper() + "_H"
	fmt.Fprintf(&b, "\n// The C entry points (spec 14.1).\nextern \"C\" {\n#ifndef %s\n#define %s\n", guard, guard)
	c.decls(&b)
	b.WriteString("#endif\n")
	fmt.Fprintf(&b, "\nvoid %s_reset(void) { bz_reset_all(false); }\n", c.lib)
	for _, cf := range c.funcs {
		c.wrapper(&b, cf)
	}
	b.WriteString("}\n")
	// The states take their first values before any call. Nothing runs before
	// the first call where there is no system: there the header asks for it.
	if e.prog.Proj.Manifest.Bare {
		e.w("%s", b.String())
		return
	}
	b.WriteString("\nnamespace {\n[[maybe_unused]] const bool bz_c_started = (bz_reset_all(true), true);\n}\n")
	e.w("%s", b.String())
}

// in copies a C value into a Blaise one, testing what a C caller can get
// wrong; bad is the statement that leaves on a failed test.
func (c *capi) in(w func(string, ...any), dst, src string, t types.Type, bad string) {
	switch x := t.(type) {
	case *types.Int:
		if !fullWidth(x) {
			w("if (%s) %s", outside("(bz::i128)"+src, x), bad)
		}
		w("%s = %s;", dst, src)
	case *types.Enum:
		w("if (%s >= %d) %s", src, len(x.Variants), bad)
		w("%s = static_cast<%s>(%s);", dst, ctype(x), src)
	case *types.RowId:
		w("%s.slot = %s.slot;", dst, src)
		w("%s.gen = %s.gen;", dst, src)
	case *types.Record:
		for _, f := range x.Fields {
			c.in(w, dst+"."+f.Name+"_", src+"."+cParam(f.Name), f.Type, bad)
		}
	default:
		w("%s = %s;", dst, src)
	}
}

// out copies a Blaise value into a C one.
func (c *capi) out(w func(string, ...any), dst, src string, t types.Type) {
	switch x := t.(type) {
	case *types.Enum:
		w("%s = static_cast<std::uint8_t>(%s);", dst, src)
	case *types.RowId:
		w("%s.slot = %s.slot;", dst, src)
		w("%s.gen = %s.gen;", dst, src)
	case *types.Record:
		for _, f := range x.Fields {
			c.out(w, dst+"."+cParam(f.Name), src+"."+f.Name+"_", f.Type)
		}
	default:
		w("%s = %s;", dst, src)
	}
}

// bigLocal is the size from which a wrapper's copy of a buffer is kept
// outside the stack.
const bigLocal = 4096

// wrapper writes the C function for cf: copy the arguments in, call, copy
// the results out. Its own variables end in _, which no Blaise name does, so
// that none is taken for a parameter.
func (c *capi) wrapper(b *strings.Builder, cf *cFunc) {
	f := cf.f
	up := c.upper()
	bad := fmt.Sprintf("return %s_BAD_ARGUMENT;", up)
	l := lines{ind: 1}
	w := l.w
	var args []string
	var after []func() // copies out, run whether the call failed or not
	local := func(i int, t types.Type) string {
		a := fmt.Sprintf("a%d_", i)
		store := ""
		if sizeOfC(t) >= bigLocal {
			store = "static "
		}
		w("%s%s %s;", store, ctype(t), a)
		return a
	}
	bufIn := func(a, n string, t types.Type, length string) {
		limit := int64(0)
		switch x := t.(type) {
		case *types.Coll:
			limit = x.Cap
		case *types.Text:
			limit = x.Max
		}
		w("if (%s > %d || (%s != 0 && %s == nullptr)) %s", length, limit, length, n, bad)
		if types.Lent(t) {
			w("%s = {%s, %s};", a, n, length)
			return
		}
		if types.Growable(t) {
			w("%s.len = 0;", a)
			w("if (!%s.reserve(%s)) return %s_NO_MEMORY;", a, length, up)
		}
		w("%s.len = %s;", a, length)
		switch x := t.(type) {
		case *types.Text:
			w("if (%s != 0) std::memcpy(%s.data, %s, %s);", length, a, n, length)
			w("if (!bz::valid_utf8(std::string_view(%s.data, %s.len))) %s", a, a, bad)
		case *types.Coll:
			if sameBytes(x.Elem) {
				w("if (%s != 0) std::memcpy(%s.data, %s, %s * sizeof %s.data[0]);", length, a, n, length, a)
			} else {
				l.block("for (std::size_t i_ = 0; i_ < "+length+"; i_++) {", func() {
					c.in(w, a+".data[i_]", n+"[i_]", x.Elem, bad)
				})
			}
		}
	}
	place := func(n string, t types.Type) { // tests what C gives for a value to be written to
		if buffer(t) {
			w("if (%s_len == nullptr || (%s_cap != 0 && %s == nullptr)) %s", n, n, n, bad)
		} else {
			w("if (%s == nullptr) %s", n, bad)
		}
	}
	bufOut := func(a, n string, t types.Type) {
		w("if (%s.len > %s_cap) {", a, n)
		w("  *%s_len = %s.len;", n, a)
		w("  return %s_TOO_SMALL;", up)
		w("}")
		if ct, ok := t.(*types.Coll); ok && !sameBytes(ct.Elem) {
			l.block("for (std::size_t i_ = 0; i_ < "+a+".len; i_++) {", func() {
				c.out(w, n+"[i_]", a+".data[i_]", ct.Elem)
			})
		} else {
			w("if (%s.len != 0) std::memcpy(%s, %s.data, %s.len * sizeof %s.data[0]);", a, n, a, a, a)
		}
		w("*%s_len = %s.len;", n, a)
	}
	for i, p := range f.Params {
		n := cParam(p.Name)
		a := local(i, p.Type)
		if passed(p) == byMove {
			args = append(args, moved(a))
		} else {
			args = append(args, a)
		}
		isOut := passed(p) == toChange
		if isOut {
			place(n, p.Type)
		}
		switch {
		case buffer(p.Type) && isOut:
			if p.Mode == ast.ModeInout {
				bufIn(a, n, p.Type, "*"+n+"_len")
			} else {
				w("%s.len = 0;", a)
			}
			after = append(after, func() { bufOut(a, n, p.Type) })
		case buffer(p.Type):
			bufIn(a, n, p.Type, n+"_len")
		case isOut:
			if p.Mode == ast.ModeInout {
				c.in(w, a, "(*"+n+")", p.Type, bad)
			} else {
				w("%s = {};", a)
			}
			after = append(after, func() { c.out(w, "(*"+n+")", a, p.Type) })
		default:
			c.in(w, a, n, p.Type, bad)
		}
	}
	r := f.Result
	if !isUnit(r) {
		place("result", r)
	}
	call := fmt.Sprintf("%s(%s)", funcName(f), strings.Join(args, ", "))
	value := "r_"
	switch {
	case f.Err != nil:
		w("auto r_ = %s;", call)
		value = "r_.val()"
	case isUnit(r):
		w("%s;", call)
	case byRef(f):
		w("%s r_;", ctype(r))
		w("%s(%s);", funcName(f), strings.Join(append(args, "r_"), ", "))
	default:
		w("auto r_ = %s;", call)
	}
	for _, copyOut := range after {
		copyOut()
	}
	if f.Err != nil {
		w("if (!r_.ok()) return 1 + static_cast<int>(r_.err());")
	}
	switch o, isOpt := r.(*types.Optional); {
	case isUnit(r):
	case buffer(r):
		w("const auto& v_ = %s;", value)
		bufOut("v_", "result", r)
	case isOpt:
		w("if (!%s.has_value()) return %s_NONE;", value, up)
		c.out(w, "(*result)", "(*"+value+")", o.Elem)
	default:
		c.out(w, "(*result)", value, r)
	}
	w("return %s_OK;", up)
	fmt.Fprintf(b, "\n%s {\n%s}\n", c.proto(cf), l.b.String())
}
