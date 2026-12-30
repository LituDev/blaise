// embed: the bytes of a file, put in the program when it is compiled.

package check

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// embedMax is how large such a file may be: a compiler takes its bytes as a
// text, and needs many times the memory.
const embedMax = 16 << 20

// Embedded is a file that is part of the program.
type Embedded struct {
	Path  string
	Bytes []byte
}

// embedCall checks embed("path"), a view of the bytes of a file. The path is
// relative to the project, and leads to nothing outside it.
func (fc *fnCtx) embedCall(args []ast.Expr, info *CallInfo) val {
	lit, ok := ast.Unparen(args[0]).(*ast.TextLit)
	if !ok {
		fc.value(args[0], nil)
		fc.errorf(diag.CheckLiteral, args[0].ExprSpan(), "embed reads the file when the program is compiled, so its path has to be written here").Expected = "embed(\"pages/index.html\")"
		return bad()
	}
	n, why := fc.c.embed(filepath.ToSlash(DecodeText(lit.Text)))
	if why != "" {
		fc.errorf(diag.CheckLiteral, args[0].ExprSpan(), "embed: %s", why)
		return bad()
	}
	info.File = n
	return val{
		t:   types.ViewOf(types.Named("U8")),
		len: fmt.Sprint(len(fc.c.info.Files[n].Bytes)),
	}
}

// embed reads a file once, and says which of the program's files it is, or why
// it cannot be one.
func (c *checker) embed(path string) (n int, why string) {
	for i, f := range c.info.Files {
		if f.Path == path {
			return i, ""
		}
	}
	if !filepath.IsLocal(path) {
		return 0, "the path is relative to the project, and may not lead out of it"
	}
	root, err := os.OpenRoot(c.prog.Proj.Root)
	if err != nil {
		return 0, "there is no project to read " + path + " from"
	}
	defer func() { _ = root.Close() }()
	st, err := root.Stat(path)
	switch {
	case err != nil:
		return 0, "there is no file " + path + " in the project"
	case !st.Mode().IsRegular():
		return 0, path + " is not a file"
	case st.Size() > embedMax:
		return 0, fmt.Sprintf("%s has %d bytes; at most %d fit in a program", path, st.Size(), embedMax)
	}
	b, err := root.ReadFile(path)
	if err != nil {
		return 0, path + " cannot be read"
	}
	c.info.Files = append(c.info.Files, Embedded{path, b})
	return len(c.info.Files) - 1, ""
}
