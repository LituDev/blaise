// parallel for (spec 9.1). The parts are run by bz::parallel, which is given the
// two blocks as functions; how many threads there are is its business alone.

package emit

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// parallelDefine asks for the threads of the runtime where the program has a
// parallel for, and for its tests alone where only they have one.
func (e *emitter) parallelDefine() {
	if e.prog.Proj.Manifest.Bare {
		return // its parts run one after the other
	}
	switch code, tests := loopsIn(e.prog); {
	case code:
		e.w("#define BZ_PARALLEL 1\n")
	case tests:
		e.w("#ifdef BZ_TEST\n#define BZ_PARALLEL 1\n#endif\n")
	}
}

// loopsIn reports whether the code of prog has a parallel for, and its tests.
func loopsIn(prog *check.Program) (code, tests bool) {
	for _, m := range prog.Mods {
		for _, f := range m.Funcs {
			if !f.Parallel {
				continue
			}
			if m.TestOnly || f.File.IsTest || f.TestOnly {
				tests = true
			} else {
				code = true
			}
		}
		for _, t := range m.Tests {
			tests = tests || t.Parallel
		}
	}
	return code, tests
}

func (f *fnEm) parallelStmt(x *ast.ParallelStmt) {
	info := f.info.Parallels[x]
	if info == nil {
		f.line("bz::trap(\"parallel for not checked\");")
		return
	}
	fault := "bz::Unit"
	if f.errT != nil {
		fault = ctype(f.errT)
	}
	parts := f.parts(x, info)
	// The whole loop is one function of its own, called where it stands. What it
	// uses of the function around it is named in its captures: a light task keeps
	// some of that in its frame, and spells it otherwise.
	light := f.light
	f.light = false // no wait is in it, and it has the names of an ordinary function
	body := f.text(func() { f.parallelCall(x, info, parts, fault) })
	f.light = light
	head := "[&]"
	if light {
		var caps []string
		capture := func(name, from string) { // what only parts names is not in it
			if regexp.MustCompile(`\b` + name + `\b`).MatchString(body) {
				caps = append(caps, fmt.Sprintf("&%s = %s", name, from))
			}
		}
		for _, v := range info.Outside {
			capture(varName(v), f.name(v))
		}
		for _, tmp := range parts.tmps {
			capture(bareRef(tmp), tmp)
		}
		head = "[" + strings.Join(caps, ", ") + "]"
	}
	tmp := f.newTmp()
	typ := "std::optional<" + fault + ">"
	f.decl("const "+typ+" ", nil, typ, tmp, head+"() -> "+typ+" {\n"+body+"}()", refNone)
	switch {
	case f.fn == nil:
		f.leave(leaveReturn, tmp+".has_value()", "false") // the second block said why
	case f.errT != nil:
		f.leave(leaveReturn, tmp+".has_value()", fmt.Sprintf("bz::Fail<%s>{*%s}", fault, tmp))
	default:
		f.line("(void)%s;", tmp)
	}
}

// parts is what a parallel for goes over: C++ expressions, and the temporaries in them.
type parts struct {
	from, to, size string
	lists, tmps    []string
}

// parts makes them in the function itself, and not in that of the loop: the function may
// be left from there, or a loop around this one.
func (f *fnEm) parts(x *ast.ParallelStmt, info *check.ParallelInfo) *parts {
	p := &parts{from: "bz::i128{0}"}
	keep := func(typ, val string) string {
		tmp := f.newTmp()
		f.decl("const "+typ+" ", nil, typ, tmp, val, refNone)
		p.tmps = append(p.tmps, tmp)
		return bareRef(tmp)
	}
	for i, a := range x.Args {
		if r, ok := a.Value.(*ast.RangeExpr); ok {
			more := ""
			if r.Inclusive {
				more = " + 1"
			}
			p.from = keep("bz::i128", "bz::I("+f.value(r.Lo, nil)+")")
			p.to = keep("bz::i128", "bz::I("+f.value(r.Hi, nil)+")"+more)
			continue
		}
		t := info.Lists[i].Type
		v := ""
		if types.Edited(t) {
			v = f.edited(a.Value, t)
		} else {
			v = f.lent(a.Value, t)
		}
		l := keep(ctype(t), v)
		p.lists = append(p.lists, l)
		if i == 0 {
			p.to = "bz::I(" + l + ".len)"
		}
	}
	p.size = keep("bz::i128", "bz::I("+f.value(x.Size, nil)+")")
	return p
}

func (f *fnEm) parallelCall(x *ast.ParallelStmt, info *check.ParallelInfo, parts *parts, fault string) {
	deep := ""
	if f.fn != nil && f.fn.Depth > 0 && f.fn.DepthErr != nil {
		// How deep the function is in itself is counted on each thread: a part is
		// as deep as the loop, whichever runs it.
		deep = f.newTmp()
		f.line("const int %s = depth_;", deep)
	}
	first := "void"
	if x.Order != nil {
		first = ctype(info.Value)
	}
	if f.errT != nil {
		unit := first
		if x.Order == nil {
			unit = "bz::Unit"
		}
		first = fmt.Sprintf("bz::Res<%s, %s>", unit, fault)
	}
	f.line("return bz::parallel<%s, %d>(", fault, info.Ahead)
	f.group(2, func() {
		f.line("%s, %s, %s,", parts.from, parts.to, parts.size)
		f.line("[&](bz::i128 number_, bz::i128 at_, bz::i128 end_) -> %s {", first)
		f.group(1, func() {
			if deep != "" {
				f.line("const bz::Set deep_(depth_, %s);", deep)
			}
			for _, v := range []*check.Var{info.Number, info.At, info.End} {
				src := v.Name[strings.LastIndexByte(v.Name, '.')+1:] + "_"
				f.line("[[maybe_unused]] const %s %s = static_cast<%s>(%s);", ctype(v.Type), varName(v), ctype(v.Type), src)
			}
			for i, v := range info.Lists {
				f.line("[[maybe_unused]] %s %s = %s.part(static_cast<std::size_t>(at_), static_cast<std::size_t>(end_));", ctype(v.Type), varName(v), parts.lists[i])
			}
			if x.Order == nil {
				f.body(x.Body.Stmts)
				if f.errT != nil {
					f.line("return %s::okv(bz::Unit{});", first)
				}
			} else {
				value := f.newTmp()
				f.line("%s %s%s;", ctype(info.Value), value, fresh(info.Value))
				f.blockInto(x.Body, value, info.Value)
				if f.errT != nil {
					f.line("return %s::okv(std::move(%s));", first, value)
				} else {
					f.line("return %s;", value)
				}
			}
		})
		f.line("},")
		f.secondBlock(x, info, fault)
	})
}

func (f *fnEm) secondBlock(x *ast.ParallelStmt, info *check.ParallelInfo, fault string) {
	if x.Order == nil {
		f.line("nullptr);")
		return
	}
	ret, end := "void", ""
	switch {
	case f.fn == nil:
		ret, end = "bool", "return true;"
	case f.errT != nil:
		ret = fmt.Sprintf("bz::Res<bz::Unit, %s>", fault)
		end = "return " + ret + "::okv(bz::Unit{});"
	}
	f.line("[&]([[maybe_unused]] %s& %s) -> %s {", ctype(info.Value), varName(info.Binder), ret)
	f.group(1, func() {
		f.body(x.Order.Stmts)
		if end != "" {
			f.line("%s", end)
		}
	})
	f.line("});")
}
