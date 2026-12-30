// Projects with no operating system under them, os = "none" (spec 14.2):
// what needs one is refused here, where the message can name it, and not
// by the linker of the kernel the library goes into.

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

func (c *checker) bare() bool {
	return c.prog.Proj != nil && c.prog.Proj.Manifest != nil && c.prog.Proj.Manifest.Bare
}

// refuseBare reports a value of type t in the program, once for each kind.
// The tests run on the machine they are built on, and may have any.
func (c *checker) refuseBare(f *project.SourceFile, sp ast.Span, t types.Type) {
	if f == nil || f.IsTest || !c.bare() {
		return
	}
	switch x := t.(type) {
	case types.Basic:
		if isFloat(x) {
			c.noOS(f, sp, "floats", "a kernel does not keep the registers of floats")
		}
	case *types.Capability:
		c.noOS(f, sp, x.Name, "it comes from the operating system")
	case *types.Chan, *types.TaskType:
		c.noOS(f, sp, "tasks", "they are threads of the operating system")
	}
}

func (c *checker) noOS(f *project.SourceFile, sp ast.Span, what, why string) {
	if c.bareSaid[what] {
		return
	}
	if c.bareSaid == nil {
		c.bareSaid = map[string]bool{}
	}
	c.bareSaid[what] = true
	c.errorf(diag.CheckUnsupported, f, sp, "a project with os = \"none\" has no %s: %s", what, why)
}

func (c *checker) checkBare(live []*Mod) {
	if !c.bare() {
		return
	}
	for _, m := range live {
		if m.Foreign != nil && m.Foreign.Lang != "cpp" && len(m.Files) > 0 {
			c.noOS(m.Files[0], ast.Span{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: 1, Col: 1}}, "process libraries", "import "+m.Foreign.Lang+" needs one")
		}
		for _, f := range m.Funcs {
			if f.Depth > 0 && !f.File.IsTest {
				c.noOS(f.File, f.Decl.Name.Span, "recursion", "its depth is counted for each thread")
			}
		}
	}
}
