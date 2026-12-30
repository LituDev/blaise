// Process libraries (spec 14, import process): the program starts itself
// again as `<program> --blaise-child <lib>`, and that child runs the
// library's C++ code. Each foreign function becomes two: c_<name>, the C++
// call as for import cpp, which the child runs, and f_<name>, which sends
// the arguments to the child, waits for the answer and checks everything
// in it, as anything else from outside the program.

package emit

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

func isProc(m *check.Mod) bool { return m.Foreign != nil && m.Foreign.Lang == "process" }

func usesProc(prog *check.Program) bool { return slices.ContainsFunc(prog.Mods, isProc) }

func procChild(m *check.Mod) string { return "proc_" + nsOf(m.Name) }

// procForeign emits both halves of a process library's function.
func (e *emitter) procForeign(f *check.Func) {
	e.w("\nnamespace %s {", nsOf(f.Mod.Name))
	e.cppForeign(f, "static "+signature(f, "c_"+f.Name), "")
	e.w("}\n")
	e.procStub(f)
}

// procStub emits f_<name>, the program's side of a call.
func (e *emitter) procStub(f *check.Func) {
	pc := f.Foreign.Proc
	l := lines{ind: 1}
	line, fail := l.w, func(variant int) string { return failWith(f, variant) }
	ch := procChild(f.Mod)
	line("std::lock_guard<std::mutex> l_(%s.mu);", ch)
	line("bz::proc::Out q_;")
	for _, p := range f.Params {
		if p.Mode != ast.ModeSet {
			line("q_.put(p_%s_);", p.Name)
		}
	}
	line("std::vector<unsigned char> r_;")
	line("switch (%s.call(%d, q_, r_, %d)) {", ch, pc.ID, pc.TimeoutMs)
	line("  case bz::proc::Child::Ok: break;")
	if pc.Timeout >= 0 {
		line("  case bz::proc::Child::TimedOut: %s", fail(pc.Timeout))
	}
	line("  default: %s", fail(pc.Traps))
	line("}")
	line("bz::proc::In in_{r_.data(), r_.size()};")
	line("std::uint8_t st_ = 2;")
	line("(void)in_.get(st_);")
	line("if (st_ == 1) {")
	line("  std::uint32_t k_ = 0;")
	line("  if (in_.get(k_) && in_.done()) {")
	line("    switch (k_) {")
	for i := range f.Err.Variants {
		line("      case %d: %s", i, fail(i))
	}
	line("      default: break;")
	line("    }")
	line("  }")
	line("} else if (st_ == 0) {")
	var checks []string
	unit := isUnit(f.Result)
	if !unit {
		line("  %s v_%s;", ctype(f.Result), fresh(f.Result))
		line("  (void)in_.get(v_);")
		checks = append(checks, procRange("v_", f.Result)...)
	}
	var back []*check.Param
	for _, p := range f.Params {
		if passed(p) == toChange {
			back = append(back, p)
			line("  %s n_%s%s;", ctype(p.Type), p.Name, fresh(p.Type))
			line("  (void)in_.get(n_%s);", p.Name)
			checks = append(checks, procRange("n_"+p.Name, p.Type)...)
			// What the checker knows of the length after the call must
			// hold of what the child sent: `sets p.len = result`, or the
			// length unchanged, as C++ code cannot change it.
			if listLike(p.Type) {
				switch {
				case slices.Contains(f.Foreign.Sets, p):
					checks = append(checks, fmt.Sprintf("bz::I(n_%s.len) == bz::I(v_)", p.Name))
				case p.Mode == ast.ModeInout:
					checks = append(checks, fmt.Sprintf("n_%s.len == p_%s_.len", p.Name, p.Name))
				}
			}
		}
	}
	line("  if (%s) {", strings.Join(append([]string{"in_.done()"}, checks...), " && "))
	for _, p := range back {
		line("    p_%s_ = n_%s;", p.Name, p.Name)
	}
	val := "bz::Unit{}"
	if !unit {
		val = "std::move(v_)"
	}
	line("    return %s::okv(%s);", resultType(f), val)
	line("  }")
	line("}")
	line("%s.stop();  // a malformed answer: the child is not trusted again", ch)
	line("%s", fail(pc.Traps))
	e.w("\n%s {\n%s}\n", signature(f, funcName(f)), l.b.String())
}

// procRange is the checks that the value v, read from a child, lies in
// the declared range of t.
func procRange(v string, t types.Type) []string {
	it, ok := t.(*types.Int)
	if c, isColl := t.(*types.Coll); isColl {
		it, ok = c.Elem.(*types.Int)
	}
	if !ok {
		return nil
	}
	return []string{fmt.Sprintf("bz::proc::in_range(%s, %s, %s)", v, lit(it.Lo), lit(it.Hi))}
}

// procServers emits, for each process library, the child's request handler
// and bz_proc_child, which the child's main calls.
func (e *emitter) procServers() {
	if !usesProc(e.prog) {
		return
	}
	var libs []*check.Mod
	for _, m := range e.prog.Mods {
		if !isProc(m) {
			continue
		}
		libs = append(libs, m)
		ns := nsOf(m.Name)
		e.w("\nstatic bool bz_serve_%s(std::uint32_t fn_, bz::proc::In& in_, bz::proc::Out& out_) {\n", ns)
		e.w("  switch (fn_) {\n")
		for _, f := range m.Funcs {
			if f.Foreign == nil || f.Foreign.Proc == nil {
				continue
			}
			e.w("    case %d: {\n", f.Foreign.Proc.ID)
			var args []string
			for _, p := range f.Params {
				e.w("      %s p_%s_%s;\n", ctype(p.Type), p.Name, fresh(p.Type))
				if p.Mode != ast.ModeSet {
					e.w("      (void)in_.get(p_%s_);\n", p.Name)
				}
				args = append(args, "p_"+p.Name+"_")
			}
			e.w("      if (!in_.done()) return false;\n")
			e.w("      auto r_ = %s::c_%s(%s);\n", ns, f.Name, strings.Join(args, ", "))
			e.w("      if (!r_.ok()) {\n        std::uint32_t k_ = 0;\n        switch (r_.err()) {\n")
			for i, v := range f.Err.Variants {
				e.w("          case %s::%s_: k_ = %d; break;\n", ctype(f.Err), v.Name, i)
			}
			e.w("        }\n        out_.put(std::uint8_t{1});\n        out_.put(k_);\n        return true;\n      }\n")
			e.w("      out_.put(std::uint8_t{0});\n")
			if !isUnit(f.Result) {
				e.w("      out_.put(r_.val());\n")
			}
			for _, p := range f.Params {
				if passed(p) == toChange {
					e.w("      out_.put(p_%s_);\n", p.Name)
				}
			}
			e.w("      return true;\n    }\n")
		}
		e.w("    default:\n      return false;\n  }\n}\n")
	}
	e.w("\n// bz_proc_child runs the child of a process library: the program started\n// as `<program> --blaise-child <lib>`.\n")
	e.w("static int bz_proc_child(const char* lib) {\n")
	for _, m := range libs {
		ns := nsOf(m.Name)
		e.w("  if (std::strcmp(lib, %s) == 0) return bz::proc::serve(bz_serve_%s);\n", cquote(ns), ns)
	}
	e.w("  return 2;\n}\n")
}

// procMain is the start of a main that may be a library's child.
func (e *emitter) procMain() string {
	const head = "\nint main(int argc, char** argv) {\n"
	if !usesProc(e.prog) {
		return head
	}
	return head +
		"  if (argc == 3 && std::strcmp(argv[1], \"--blaise-child\") == 0) return bz_proc_child(argv[2]);\n"
}
