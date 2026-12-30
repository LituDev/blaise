// Unused values (spec 3): a value bound and never used is a compile error
// (C030), unless its name starts with _, which says it is not used on
// purpose. A value a program binds and never looks at is most often a
// mistake: a result meant to be checked, a variable meant to be returned.
//
// A use line whose module the file never names is an error too (C031): it
// says the file depends on a module it does not, and keeps the module in
// the build of every program that uses this one.

package check

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

type defAt struct {
	f  *project.SourceFile
	id *ast.Ident
	v  *Var
	fn *Func // the function of a parameter, whose clauses may use it
}

// def records that id binds v in f.
func (c *checker) def(f *project.SourceFile, id *ast.Ident, v *Var) {
	c.info.Defs[id] = v
	c.defs = append(c.defs, defAt{f: f, id: id, v: v})
}

func (c *checker) checkUnused() {
	for _, d := range c.defs {
		if d.v.Used || strings.HasPrefix(d.id.Name, "_") || inClauses(d.fn, d.id.Name) {
			continue
		}
		what := "value"
		if d.v.Param {
			what = "parameter"
		}
		c.errorf(diag.CheckUnused, d.f, d.id.Span, "%s %s is never used (expected _%s if it is not used on purpose)", what, d.id.Name, d.id.Name)
	}
}

// inClauses reports whether fn's requires and ensures clauses name a
// parameter: a parameter that only states a contract is used.
func inClauses(fn *Func, name string) bool {
	if fn == nil {
		return false
	}
	found := false
	for _, cl := range fn.Clauses {
		ast.Walk(cl, func(x any) {
			if n, ok := x.(*ast.Name); ok && n.Name == name {
				found = true
			}
		})
	}
	return found
}

// checkUnusedUses reports each use line of a checked module whose module the
// file never names: no mod.name in a type, a call, a value or an effect.
func (c *checker) checkUnusedUses(live []*Mod) {
	for _, m := range live {
		for _, f := range m.Files {
			if m.Std && !c.prog.Proj.IsStd() {
				// The library is checked in its own project, with its
				// examples, which may be all that names a module.
				continue
			}
			for _, u := range f.AST.Uses {
				alias := u.Path[len(u.Path)-1].Name
				if dep, ok := m.Imports[f][alias]; !ok || dep == nil || c.named[f][alias] {
					continue
				}
				c.errorf(diag.CheckUnusedUse, f, u.Span, "module %s is used but never named in this file; remove the use", usePath(u))
			}
		}
	}
}

// markNamed records that f names the module it uses as mod.
func (c *checker) markNamed(f *project.SourceFile, mod string) {
	if c.named[f] == nil {
		c.named[f] = map[string]bool{}
	}
	c.named[f][mod] = true
}

// sigNames marks the modules the types of a .api.blz signature name. The types
// themselves are resolved through the .blz copy, which the project rules
// hold equal to this one.
func (c *checker) sigNames(f *project.SourceFile, d *ast.FnDecl) {
	var parts []any
	for _, p := range d.Params {
		parts = append(parts, p.Type)
	}
	parts = append(parts, d.Result, d.Error)
	for _, p := range parts {
		ast.Walk(p, func(x any) {
			if t, ok := x.(*ast.NamedType); ok && t.Module != nil {
				c.markNamed(f, t.Module.Name)
			}
		})
	}
}
