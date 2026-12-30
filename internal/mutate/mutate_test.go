package mutate

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

const surface = `/// The larger of a and b.
fn larger(a: U8, b: U8) -> U8

/// Whether x is past the limit.
fn past(x: U8) -> Bool

/// The first byte, or 0.
fn first(xs: List[U8, max 4]) -> U8
`

const impl = `fn larger(a: U8, b: U8) -> U8 {
  if a > b { return a }
  return b
}

fn past(x: U8) -> Bool {
  var limit: Int in 0..=200 = 100
  limit += 1
  return x > limit
}

fn first(xs: List[U8, max 4]) -> U8 {
  if xs.len > 0 { return xs[0] }
  return 0
}
`

const tests = `test "larger" {
  expect larger(1, b: 2) == 2
  expect larger(3, b: 2) == 3
}

test "past" {
  expect past(200)
  expect !past(0)
}

test "first" {
  expect first([7]) == 7
  expect first([]) == 0
}
`

func load(t *testing.T) *project.Project {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"project.toml":   "name       = \"m\"\nkind       = \"lib\"\nstack_max  = 262144\n[dependencies]\n",
		"src/m.api.blz":  surface,
		"src/m.blz":      impl,
		"src/m.test.blz": tests,
	}
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var diags diag.List
	p := project.Load(dir, &diags)
	project.Check(p, &diags)
	if diags.Len() > 0 {
		t.Fatalf("project: %d diagnostics", diags.Len())
	}
	return p
}

// Operators and literals of function bodies are mutated; types and tests
// are left alone, and every mutant can be undone.
func TestFind(t *testing.T) {
	p := load(t)
	var got []string
	for _, m := range Find(p) {
		got = append(got, m.String())
	}
	want := []string{
		"src/m.blz:2:6: in larger: > -> >=",
		"src/m.blz:7:31: in past: 100 -> 99",
		"src/m.blz:8:3: in past: += -> -=",
		"src/m.blz:8:12: in past: 1 -> 0",
		"src/m.blz:9:10: in past: > -> >=",
		"src/m.blz:13:6: in first: > -> >=",
		"src/m.blz:13:15: in first: 0 -> 1",
		"src/m.blz:13:29: in first: 0 -> 1",
		"src/m.blz:14:10: in first: 0 -> 1",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("mutants:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	before := p.Modules[0].Impl.AST.Items
	for _, m := range Find(p) {
		m.apply()
		m.undo()
	}
	var after []string
	for _, m := range Find(p) {
		after = append(after, m.String())
	}
	if strings.Join(after, "\n") != strings.Join(want, "\n") || len(before) != len(p.Modules[0].Impl.AST.Items) {
		t.Errorf("undo did not restore the program:\n%s", strings.Join(after, "\n"))
	}
}

// A literal means what it means to the compiler: 010 is ten.
func TestLiterals(t *testing.T) {
	for text, want := range map[string]string{"010": "9", "1_000": "999", "0x10": "15", "0b11": "2", "0": "1"} {
		w := &walker{}
		w.node(&ast.IntLit{Text: text})
		if got := w.out[0].To; got != want {
			t.Errorf("%s became %s, want %s", text, got, want)
		}
	}
}

func TestRun(t *testing.T) {
	if _, err := exec.LookPath("c++"); err != nil {
		t.Skip("no C++ compiler")
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	results, err := Run(load(t), s, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range results {
		got = append(got, string(r.Outcome)+" "+r.From+" -> "+r.To+" in "+r.Func)
	}
	sort.Strings(got)
	want := []string{
		// a > b and a >= b give the same result: an equivalent mutant.
		"survived > -> >= in larger",
		// Nothing tests past(101), so the boundary is not pinned down.
		"survived > -> >= in past",
		"survived 1 -> 0 in past",
		"survived 100 -> 99 in past",
		// limit -= 1 gives 99: past(0) and past(200) do not see it.
		"survived += -> -= in past",
		// The index is no longer proven in range.
		"checker > -> >= in first",
		"checker 0 -> 1 in first",
		// first([7]) and first([]) pin these down.
		"tests 0 -> 1 in first",
		"tests 0 -> 1 in first",
	}
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("outcomes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
