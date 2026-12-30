package docs

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/gbnf"
)

func grammar(t *testing.T) *gbnf.Grammar {
	t.Helper()
	g, err := gbnf.Parse(Grammar, "root")
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// The grammar accepts every source file of the examples and of the test
// projects that parse.
func TestGrammarAcceptsCorpus(t *testing.T) {
	g := grammar(t)
	n := 0
	for _, dir := range []string{"../examples", "../internal/testdata"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && (d.Name() == "broken" || d.Name() == "generated") {
				return filepath.SkipDir
			}
			ext := filepath.Ext(path)
			if ext != ".blz" && ext != ".contract" || strings.HasSuffix(path, ".test.blz") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			n++
			if err := g.Recognize(string(src)); err != nil {
				t.Errorf("%s:%v", path, err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 50 {
		t.Errorf("only %d files checked", n)
	}
}

func TestGrammarRejects(t *testing.T) {
	g := grammar(t)
	for _, src := range []string{
		"fn f() {\n  let x = 1;\n}\n",               // semicolon
		"fn f() {\n  let x = 1\n",                   // unclosed block
		"fn f() {\n  if x { a }\n  else { b }\n}\n", // the else of an if on its own line
		"fn f() {\n  let x = a +\n    b\n}\n",       // a line break inside an expression
		"type P { x: U8, y: U8 }\n",                 // fields separated by commas
		"fn f(x: let U8)\n",                         // let is not written
		"fn f() { return x } fn g() {}\n",           // two items on a line
		"fn f() {\n  let z = a or b\n}\n",           // or is not a boolean operator
		"fn f() {\n  let t = go g(x)?\n}\n",         // go says light or heavy
		"fn f() {\n  let t = go light(x)?\n}\n",     // a function named light, and no kind
	} {
		if err := g.Recognize(src); err == nil {
			t.Errorf("accepted:\n%s", src)
		}
	}
}

// The code blocks of the context page that hold whole items are valid.
func TestContextSamples(t *testing.T) {
	g := grammar(t)
	blocks := regexp.MustCompile("(?s)```\n(.*?)```").FindAllStringSubmatch(Context, -1)
	n := 0
	for _, b := range blocks {
		src := b[1]
		first := strings.Fields(src)
		if len(first) == 0 {
			continue
		}
		switch first[0] {
		case "use", "const", "type", "table", "fn", "enum", "error":
		default:
			continue
		}
		n++
		if err := g.Recognize(src); err != nil {
			t.Errorf("%v in\n%s", err, src)
		}
	}
	if n < 4 {
		t.Errorf("only %d samples checked", n)
	}
}
