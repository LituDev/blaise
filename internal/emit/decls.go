// Declarations: records, enums, constants, tables and state.

package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// types emits every record and enum, each after the types
// it contains.
func (e *emitter) types() {
	var all []types.Type
	for _, m := range e.prog.Mods {
		all = append(all, m.Types...)
	}
	done := map[types.Type]bool{}
	var visit func(t types.Type)
	var deps func(t types.Type)
	// named declares what the elements of a channel are, which has none of
	// them in it: they may come later, and may have the channel in them.
	var named func(t types.Type)
	named = func(t types.Type) {
		switch x := t.(type) {
		case *types.Record:
			if !done[x] {
				e.w("\nnamespace %s { struct %s_; }\n", nsOf(x.Module), x.Symbol(x.Name))
			}
		case *types.Enum:
			switch {
			case done[x] || x.Module == "":
			case x.HasPayload():
				e.w("\nnamespace %s { struct %s_; }\n", nsOf(x.Module), x.Symbol(x.Name))
			default:
				e.w("\nnamespace %s { enum class %s_ : std::uint8_t; }\n", nsOf(x.Module), x.Symbol(x.Name))
			}
		case *types.RowId, *types.Owned, *types.Callback:
			visit(x)
		case *types.Coll:
			named(x.Elem)
		case *types.Optional:
			named(x.Elem)
		case *types.Chan:
			named(x.Elem)
		}
	}
	deps = func(t types.Type) {
		switch x := t.(type) {
		case *types.Record, *types.RowId:
			visit(x)
		case *types.Enum:
			if x.Module != "" {
				visit(x)
			}
		case *types.Coll:
			deps(x.Elem)
		case *types.Optional:
			deps(x.Elem)
		case *types.Chan:
			named(x.Elem)
		}
	}
	visit = func(t types.Type) {
		if done[t] {
			return
		}
		done[t] = true
		switch x := t.(type) {
		case *types.Record:
			for _, f := range x.Fields {
				deps(f.Type)
			}
			e.record(x)
		case *types.Enum:
			for _, v := range x.Variants {
				for _, p := range v.Payload {
					deps(p)
				}
			}
			e.enum(x)
		case *types.RowId:
			e.w("\nnamespace %s { struct %s_tag; using %s_ = bz::Id<%s_tag>; }\n", nsOf(x.Table.Module), x.Name, x.Name, x.Name)
		case *types.Callback:
			e.w("\nnamespace %s { using %s_ = %s; }\n", nsOf(x.Module), x.Name, x.CType)
		case *types.Owned:
			e.w("\nnamespace %s {\nstruct %s_release {\n  void operator()(%s h) const noexcept { %s(h); }\n};\nusing %s_ = bz::Owned<%s, %s_release>;\n}\n",
				nsOf(x.Module), x.Name, x.CType, x.Release, x.Name, x.CType, x.Name)
		}
	}
	for _, m := range e.prog.Mods {
		for _, to := range m.Tables {
			visit(to.T.Id)
		}
	}
	for _, t := range all {
		visit(t)
	}
}

func tableName(to *check.TableObj) string { return nsOf(to.Mod.Name) + "::t_" + to.T.Name }

func stateName(so *check.StateObj) string { return nsOf(so.Mod.Name) + "::s_" + so.Name }

// globals declares every table and state. Tables start empty; reset_all
// gives each state its initial value and empties the tables, before main
// and before every test (spec 10.3).
//
// They are static: reached only from this file, like a module's private
// functions (see prototypes). As inline (weak) definitions they could not
// be zero-fill, so the file held every table as zeros (a game server was
// 87 MB, and is 117 kB), and each access went through the GOT on macOS.
func (e *emitter) globals() {
	var names []string
	for _, m := range e.prog.Mods {
		for _, to := range m.Tables {
			if !to.File.IsTest {
				names = append(names, tableName(to))
			}
			e.testOnly(to.File.IsTest, func() {
				e.global(m, "t_"+to.T.Name, to.T)
			})
		}
		for _, so := range m.States {
			if so.Type != nil {
				if !so.File.IsTest {
					names = append(names, stateName(so))
				}
				e.testOnly(so.File.IsTest, func() {
					e.global(m, "s_"+so.Name, so.Type)
				})
			}
		}
	}
	e.statics(names)
}

// global declares one of them. With os = "none" nothing runs before the first call,
// constructors neither, and GCC leaves some for then that clang works out: there
// the variable is storage of zeros under another name.
func (e *emitter) global(m *check.Mod, name string, t types.Type) {
	typ := ctype(t)
	if e.prog.Proj.Manifest.Bare {
		e.w("\nnamespace %s { static constinit bz::Still<%s> still_%s; static constexpr %s& %s = still_%s.v; }\n", nsOf(m.Name), typ, name, typ, name, name)
		return
	}
	e.w("\nnamespace %s { static %s %s%s; }\n", nsOf(m.Name), typ, name, fresh(t))
}

// commitAll makes main touch the stack, every table and every state before
// anything else when the project commits at startup, so that memory the
// machine cannot give ends the program there and not in the middle of a run.
func (e *emitter) commitAll() {
	if e.prog.Proj.Manifest.Commit != "startup" {
		return
	}
	e.w("  bz::commit_stack(%d);\n", min(e.prog.Proj.Manifest.StackMax, MainStack-StackSlack))
	for _, m := range e.prog.Mods {
		for _, to := range m.Tables {
			e.testOnly(to.File.IsTest, func() {
				e.w("  bz::commit(&%s, sizeof %s);\n", tableName(to), tableName(to))
			})
		}
		for _, so := range m.States {
			if so.Type != nil {
				e.testOnly(so.File.IsTest, func() {
					e.w("  bz::commit(&%s, sizeof %s);\n", stateName(so), stateName(so))
				})
			}
		}
	}
}

// The first time, before main, what is all zeros is so already: the system gives
// static memory cleared, and a page no one writes costs nothing.
func (e *emitter) resetAll() {
	fe := &fnEm{e: e, info: e.info, li: newTree(""), result: types.Unit}
	reset := func(in *project.SourceFile, emit func()) {
		fe.file = in.Path
		e.testOnly(in.IsTest, func() { e.w("%s", fe.text(emit)) })
	}
	e.w("\n[[maybe_unused]] static void bz_reset_all([[maybe_unused]] bool first) {\n")
	for _, m := range e.prog.Mods {
		for _, to := range m.Tables {
			reset(to.File, func() { fe.line("%s.reset();", tableName(to)) })
		}
		for _, so := range m.States {
			switch {
			case so.Type == nil:
			case so.IsChan():
				reset(so.File, func() { fe.line("bz::task::renew(%s);", stateName(so)) })
			default:
				reset(so.File, func() { fe.resetInto(stateName(so), so.Decl.Value, so.Type) })
			}
		}
	}
	e.w("}\n")
}

// isZero reports whether e is written as zero, whose bytes are all zero.
func isZero(e ast.Expr) bool {
	switch x := ast.Unparen(e).(type) {
	case *ast.IntLit:
		return strings.Trim(x.Text, "0_") == ""
	case *ast.FloatLit:
		return strings.Trim(x.Text, "0_.") == ""
	}
	return false
}

// resetInto gives the place its initial value field by field and list by
// list, in place. A state can hold buffers of many megabytes, and building
// its value in a temporary first would put all of them on the stack.
func (f *fnEm) resetInto(place string, e ast.Expr, t types.Type) {
	switch x := e.(type) {
	case *ast.RecordLit:
		if rt := f.info.Records[x]; rt != nil {
			for _, fi := range x.Fields {
				ft, _ := rt.Field(fi.Name.Name)
				f.resetInto(place+"."+fi.Name.Name+"_", fi.Value, ft)
			}
			return
		}
	case *ast.ArrayLit:
		if f.fillList(place, x, t) {
			return
		}
	case *ast.Call:
		// filled(v) of an array: written element by element in place, not
		// built as a temporary of the whole array and copied in.
		if ci := f.info.Calls[x]; ci != nil && ci.Builtin == "filled" {
			if ct, ok := ci.T.(*types.Coll); ok && ct.Kind == types.KindArray {
				fill := fmt.Sprintf("%s.fill(%s);", place, f.value(ci.Args[0], ct.Elem))
				if isZero(ci.Args[0]) {
					fill = "if (!first) " + fill
				}
				f.line("%s", fill)
				return
			}
		}
	}
	f.line("%s = %s;", place, f.value(e, t))
}

// fresh is what follows the name of a variable of type t that is given no value
// yet. A large value must not be cleared first: it costs what it has room for, and
// not what it holds. {} clears a class that C++ calls an aggregate, with GCC always
// and with clang in some places. So a record and an enum have a constructor that is
// written out, which gives each member its first value and clears nothing. An Array
// has none, or a constant could not be in read-only data: it gets no {} here, and
// its elements have their first value all the same.
func fresh(t types.Type) string {
	if ct, ok := t.(*types.Coll); ok && ct.Kind == types.KindArray {
		return ""
	}
	return "{}"
}

// early is "constexpr " for the constructor of t, so that a constant is in read-only
// data and a program with os = "none" runs nothing before its first call. GCC then
// writes all of a local variable that has an optional or an enum in it (bz::nothing),
// so a large one goes without.
func (e *emitter) early(t types.Type) string {
	if !e.prog.Proj.Manifest.Bare && check.SizeOf(t) > 1024 && holdsChoice(t) {
		return ""
	}
	return "constexpr "
}

// holdsChoice reports whether t has room in it for a value that may not be there.
func holdsChoice(t types.Type) bool {
	switch x := t.(type) {
	case *types.Optional:
		return true
	case *types.Enum:
		return x.HasPayload()
	case *types.Coll:
		return holdsChoice(x.Elem)
	case *types.Record:
		return slices.ContainsFunc(x.Fields, func(f types.Field) bool { return holdsChoice(f.Type) })
	}
	return false
}

func (e *emitter) record(r *types.Record) {
	n := r.Symbol(r.Name)
	e.w("\nnamespace %s {\nstruct %s_ {\n", nsOf(r.Module), n)
	for _, f := range r.Fields {
		e.w("  %s %s_{};\n", ctype(f.Type), f.Name)
	}
	e.w("  %s%s_() noexcept {}\n", e.early(r), n) // see fresh
	if !slices.ContainsFunc(r.Fields, func(f types.Field) bool { return holdsQueue(f.Type) }) {
		e.w("  bool operator==(const %s_&) const = default;\n", n)
	}
	e.w("};\n")
	if e.prog.Hash && types.Hashable(r) {
		e.w("inline std::uint64_t hash_value([[maybe_unused]] const %s_& x) {\n  std::uint64_t h = 0;\n", n)
		for _, f := range r.Fields {
			e.w("  h = bz::hash_two(h, bz::hash_of(x.%s_));\n", f.Name)
		}
		e.w("  return h;\n}\n")
	}
	e.w("}\n")
}

// holdsQueue reports whether t has a queue in it, which == is not defined for.
func holdsQueue(t types.Type) bool {
	return types.Holds(t, func(t types.Type) bool {
		c, ok := t.(*types.Coll)
		return ok && c.Kind == types.KindQueue
	})
}

func (e *emitter) enum(en *types.Enum) {
	n := en.Symbol(en.Name) + "_"
	e.w("\nnamespace %s {\n", nsOf(en.Module))
	if !en.HasPayload() {
		e.w("enum class %s : std::uint8_t {", n)
		for i, v := range en.Variants {
			if i > 0 {
				e.w(",")
			}
			e.w(" %s_", v.Name)
		}
		e.w(" };\n")
		e.w("inline std::string_view name_of(%s e) {\n  switch (e) {\n", n)
		for _, v := range en.Variants {
			e.w("    case %s::%s_: return %q;\n", n, v.Name, v.Name)
		}
		e.w("  }\n  return \"\";\n}\n")
		e.w("inline bz::Text<128> describe(%s e) { return bz::Text<128>(name_of(e)); }\n", n)
		e.w("inline bool parse_%s(std::string_view s, %s& out) {\n", n, n)
		for _, v := range en.Variants {
			e.w("  if (s == %q) { out = %s::%s_; return true; }\n", v.Name, n, v.Name)
		}
		e.w("  return false;\n}\n}\n")
		return
	}
	var alts []string
	for _, v := range en.Variants {
		var ps []string
		for _, p := range v.Payload {
			ps = append(ps, ctype(p))
		}
		alts = append(alts, "std::tuple<"+strings.Join(ps, ", ")+">")
	}
	e.w("struct %s {\n  std::variant<%s> v;\n  %s%s() noexcept {}\n", n, strings.Join(alts, ", "), e.early(en), n) // see fresh
	for i, v := range en.Variants {
		var params, names []string
		for j, p := range v.Payload {
			params = append(params, fmt.Sprintf("%s a%d", ctype(p), j))
			names = append(names, fmt.Sprintf("std::move(a%d)", j))
		}
		e.w("  static %s mk_%s(%s) {\n    %s r;\n    r.v.template emplace<%d>(%s);\n    return r;\n  }\n",
			n, v.Name, strings.Join(params, ", "), n, i, strings.Join(names, ", "))
	}
	e.w("  bool operator==(const %s&) const = default;\n};\n", n)
	if e.prog.Hash && types.Hashable(en) {
		e.w("inline std::uint64_t hash_value(const %s& x) { return bz::hash_variant(x.v); }\n", n)
	}
	e.w("inline bz::Text<128> describe(const %s& e) {\n  bz::Text<128> t;\n  switch (e.v.index()) {\n", n)
	for i, v := range en.Variants {
		e.w("    case %d: {\n      t.append(%q);\n", i, v.Name)
		if len(v.Payload) > 0 {
			e.w("      const auto& p = std::get<%d>(e.v);\n      t.append(\"(\");\n", i)
			for j, p := range v.Payload {
				if j > 0 {
					e.w("      t.append(\", \");\n")
				}
				e.putValue(fmt.Sprintf("std::get<%d>(p)", j), p, "      ", 0)
			}
			e.w("      t.append(\")\");\n")
		}
		e.w("      break;\n    }\n")
	}
	e.w("  }\n  return t;\n}\n}\n")
}

func (e *emitter) consts() {
	for _, m := range e.prog.Mods {
		for _, k := range m.Consts {
			e.w("\nnamespace %s { ", nsOf(m.Name))
			switch leafType(k.Type).(type) {
			case *types.Int, types.Basic:
				e.w("inline constexpr %s k_%s = %s;", ctype(k.Type), k.Name, constExpr(k))
			default:
				e.w("inline const %s k_%s = %s;", ctype(k.Type), k.Name, constExpr(k))
			}
			e.w(" }\n")
		}
	}
}

// leafType is the type of what an array of arrays holds in the end.
func leafType(t types.Type) types.Type {
	for {
		c, ok := t.(*types.Coll)
		if !ok {
			return t
		}
		t = c.Elem
	}
}

// constExpr is the C++ value of constant k. A record is built field by
// field in a lambda, as a record literal is (expr.go).
func constExpr(k *check.Const) string {
	switch t := k.Type.(type) {
	case *types.Int:
		return fmt.Sprintf("static_cast<%s>(%s)", intType(t), lit(k.Int))
	case *types.Text:
		return fmt.Sprintf("%s(%s)", ctype(t), cstr(k.Text))
	case *types.Record:
		var b strings.Builder
		fmt.Fprintf(&b, "[] { %s r{};", ctype(t))
		for _, fk := range k.Fields {
			fmt.Fprintf(&b, " r.%s_ = %s;", fk.Name[strings.LastIndex(fk.Name, ".")+1:], constExpr(fk))
		}
		b.WriteString(" return r; }()")
		return b.String()
	case *types.Coll:
		// Written into the program's read-only data, not built at the start.
		var b strings.Builder
		fmt.Fprintf(&b, "%s{{", ctype(t))
		for i, fk := range k.Fields {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(constExpr(fk))
		}
		b.WriteString("}}")
		return b.String()
	case types.Basic:
		switch t {
		case types.F32:
			return fmt.Sprintf("static_cast<float>(%s)", k.Float)
		case types.F64:
			return k.Float
		}
		return fmt.Sprint(k.Bool)
	}
	return "{}"
}

// putValue writes the C++ statements that append the value x of type t to
// the describe text t: integers in decimal, floats in their shortest exact
// form, text in quotes, records as Name { field: value }, collections as
// [a, b], optionals as some(x) or none. ind is the indentation and depth
// names the loop counters of nested collections.
func (e *emitter) putValue(x string, t types.Type, ind string, depth int) {
	switch pt := t.(type) {
	case *types.Int:
		e.w("%sbz::put(t, bz::I(%s));\n", ind, x)
	case *types.Text:
		e.w("%sbz::put(t, %s);\n", ind, x)
	case *types.Enum:
		e.w("%st.append(describe(%s).view());\n", ind, x)
	case types.Basic:
		switch pt {
		case types.Bool:
			e.w("%sbz::put(t, static_cast<bool>(%s));\n", ind, x)
		case types.F32:
			e.w("%sbz::put_float(t, %s);\n", ind, x)
		case types.F64:
			e.w("%sbz::put_float(t, %s);\n", ind, x)
		default:
			e.w("%st.append(\"()\");\n", ind)
		}
	case *types.Record:
		e.w("%st.append(%q);\n", ind, pt.Name+" { ")
		for i, f := range pt.Fields {
			sep := ", "
			if i == 0 {
				sep = ""
			}
			e.w("%st.append(%q);\n", ind, sep+f.Name+": ")
			e.putValue(fmt.Sprintf("%s.%s_", x, f.Name), f.Type, ind, depth)
		}
		e.w("%st.append(\" }\");\n", ind)
	case *types.Coll:
		i := fmt.Sprintf("i%d_", depth)
		elem := fmt.Sprintf("%s.data[%s]", x, i)
		if pt.Kind == types.KindQueue {
			elem = fmt.Sprintf("%s.at(%s)", x, i)
		}
		e.w("%st.append(\"[\");\n", ind)
		e.w("%sfor (std::size_t %s = 0; %s < %s.len; %s++) {\n", ind, i, i, x, i)
		e.w("%s  if (%s != 0) t.append(\", \");\n", ind, i)
		e.putValue(elem, pt.Elem, ind+"  ", depth+1)
		e.w("%s}\n", ind)
		e.w("%st.append(\"]\");\n", ind)
	case *types.Optional:
		if _, view := pt.Elem.(*types.View); view {
			e.w("%st.append(%s ? \"some(<row>)\" : \"none\");\n", ind, x)
			return
		}
		e.w("%sif (%s) {\n%s  t.append(\"some(\");\n", ind, x, ind)
		e.putValue("(*"+x+")", pt.Elem, ind+"  ", depth)
		e.w("%s  t.append(\")\");\n%s} else {\n%s  t.append(\"none\");\n%s}\n", ind, ind, ind, ind)
	case *types.Owned:
		e.w("%st.append(\"<handle>\");\n", ind)
	default:
		e.w("%st.append(\"<id>\");\n", ind) // a row ID
	}
}
