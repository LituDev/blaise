package diag_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// elsewhere are the codes that no program can be written for, with the test that
// has them reported.
var elsewhere = map[string]struct{ file, test string }{
	"V007": {"../check/solver_test.go", "TestSolverFails"},
}

// TestEveryCodeIsReported wants each code of codes.go in the expected.txt of a
// project in testdata, which other tests compare with what is reported.
func TestEveryCodeIsReported(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "codes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	reported := map[string]bool{}
	for _, dir := range []string{"broken", "unproven"} { // those that are compared
		files, _ := filepath.Glob("../testdata/" + dir + "/*/expected.txt")
		for _, name := range files {
			b, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for line := range strings.Lines(string(b)) { // file:line:col: CODE message
				if _, rest, ok := strings.Cut(line, ": "); ok {
					code, _, _ := strings.Cut(rest, " ")
					reported[code] = true
				}
			}
		}
	}
	codes := 0
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		code, err := strconv.Unquote(v.Values[0].(*ast.BasicLit).Value)
		if err != nil {
			t.Fatal(err)
		}
		codes++
		by, other := elsewhere[code]
		switch {
		case other && reported[code]:
			t.Errorf("%s (%s) is in an expected.txt, so it is not one of elsewhere", code, v.Names[0])
		case other:
			if b, err := os.ReadFile(by.file); err != nil || !strings.Contains(string(b), "func "+by.test+"(") {
				t.Errorf("%s (%s) has no test: %s is not in %s", code, v.Names[0], by.test, by.file)
			}
		case !reported[code]:
			t.Errorf("no project in testdata reports %s (%s)", code, v.Names[0])
		}
		return true
	})
	if codes < 80 {
		t.Errorf("found %d codes in codes.go", codes)
	}
}
