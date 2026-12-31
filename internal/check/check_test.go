package check

import (
	"bytes"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LituDev/blaise/docs"
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

var update = flag.Bool("update", false, "rewrite expected.txt files of the unproven projects")

func checkDir(t *testing.T, s *Solver, dir string) *diag.List {
	t.Helper()
	return checkDirWith(t, s, dir, func(*project.Project) {})
}

// checkDirWith is checkDir of the project as change leaves it.
func checkDirWith(t *testing.T, s *Solver, dir string, change func(*project.Project)) *diag.List {
	t.Helper()
	var diags diag.List
	p := project.Load(dir, &diags)
	project.Check(p, &diags)
	if diags.Len() == 0 {
		change(p)
		Check(p, s, &diags)
	}
	diags.Sort()
	return &diags
}

func solverOrSkip(t *testing.T) *Solver {
	t.Helper()
	s, err := NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func dirs(t *testing.T, patterns ...string) []string {
	t.Helper()
	var out []string
	for _, p := range patterns {
		m, _ := filepath.Glob(p)
		for _, d := range m {
			if st, err := os.Stat(d); err == nil && st.IsDir() {
				out = append(out, d)
			}
		}
	}
	if len(out) == 0 {
		t.Fatalf("no projects match %v", patterns)
	}
	return out
}

// Every spec program, example and proven corpus must check without a
// diagnostic.
func TestCheckClean(t *testing.T) {
	s := solverOrSkip(t)
	for _, dir := range dirs(t, "../testdata/spec/*", "../../examples/*", "../../bench/ports/*", "../testdata/proven/*", "../../std") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			d := checkDir(t, s, dir)
			var b bytes.Buffer
			d.WriteText(&b)
			for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
				if line != "" {
					t.Errorf("unexpected diagnostic: %s", line)
				}
			}
		})
	}
}

// The config example uses nothing from later stages: it must be fully clean.
func TestCheckConfigFullyClean(t *testing.T) {
	s := solverOrSkip(t)
	for _, dir := range []string{"../testdata/spec/config", "../../examples/tlv"} {
		var b bytes.Buffer
		checkDir(t, s, dir).WriteText(&b)
		if b.Len() > 0 {
			t.Errorf("%s:\n%s", dir, b.String())
		}
	}
}

// Each unproven project holds programs that are well formed but wrong: they
// must be rejected with exactly the diagnostics in expected.txt.
func TestCheckUnproven(t *testing.T) {
	s := solverOrSkip(t)
	for _, dir := range dirs(t, "../testdata/unproven/*") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			var b bytes.Buffer
			checkDir(t, s, dir).WriteText(&b)
			path := filepath.Join(dir, "expected.txt")
			if *update {
				if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/check -update)", err)
			}
			if b.String() != string(want) {
				t.Errorf("diagnostics differ from %s\n--- got\n%s--- want\n%s", path, b.String(), want)
			}
		})
	}
}

// Every module of the library checks when a program uses it, not only in the
// library's own project, where its examples and tests are checked too.
func TestStdFromOutside(t *testing.T) {
	s := solverOrSkip(t)
	dir := t.TempDir()
	var uses []string
	err := filepath.WalkDir("../../std/src", func(f string, _ fs.DirEntry, err error) error {
		if strings.HasSuffix(f, ".api.blz") {
			name, _ := filepath.Rel("../../std/src", strings.TrimSuffix(f, ".api.blz"))
			uses = append(uses, strings.ReplaceAll(filepath.ToSlash(name), "/", "."))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	contracts, _ := filepath.Glob("../../std/imports/*.contract")
	for _, f := range contracts {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if name, _, ok := strings.Cut(string(b), ":"); ok && strings.HasPrefix(name, "// std.") {
			uses = append(uses, strings.TrimPrefix(name, "// "))
		}
	}
	if len(uses) < 30 {
		t.Fatalf("only %d modules found", len(uses))
	}
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Each in a file of its own: math.rand and crypto.rand are both rand.
	for i, use := range uses {
		text := "use " + use + "\n\nfn one() -> U8 {\n  return 1\n}\n"
		if err := os.WriteFile(filepath.Join(dir, "src", fmt.Sprintf("m%d.blz", i)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "src", fmt.Sprintf("m%d.api.blz", i)), []byte("fn one() -> U8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	name, text := "project.toml", "name = \"all\"\nkind = \"lib\"\nstack_max = 262144\n[dependencies]\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	checkDir(t, s, dir).WriteText(&b)
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, "<std>") || l != "" && !strings.Contains(l, " C031 ") && !strings.Contains(l, " F001 ") {
			t.Error(l)
		}
	}
}

// The module that docs/context.md writes out whole is one that checks.
func TestContextExample(t *testing.T) {
	s := solverOrSkip(t)
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"project.toml": "name = \"tally\"\nkind = \"lib\"\nstack_max = 262144\n",
	}
	for _, ext := range []string{".api.blz", ".blz", ".test.blz"} {
		_, code, ok := strings.Cut(docs.Context, "```\n// src/tally"+ext+"\n")
		if !ok {
			t.Fatalf("no src/tally%s in docs/context.md", ext)
		}
		files["src/tally"+ext], _, _ = strings.Cut(code, "```")
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	if checkDir(t, s, dir).WriteText(&b); b.Len() > 0 {
		t.Error(b.String())
	}
}

// What a private function touches is found when it does not say it (spec 7.3): without
// their reads and writes, the programs give what they give with them. A module used only
// to name what one touches is then used for nothing (C031).
func TestEffectsFound(t *testing.T) {
	for _, dir := range dirs(t, "../testdata/spec/*", "../../examples/*", "../../bench/ports/*", "../testdata/proven/*", "../testdata/unproven/*", "../testdata/run/*", "../../std") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			want, _ := os.ReadFile(filepath.Join(dir, "expected.txt"))
			var got strings.Builder
			checkDirWith(t, solverOrSkip(t), dir, unsay).WriteText(&got)
			more := slices.DeleteFunc(strings.SplitAfter(got.String(), "\n"), func(line string) bool {
				return strings.Contains(line, " C031 ") && !strings.Contains(string(want), line)
			})
			if g := strings.Join(more, ""); g != string(want) {
				t.Errorf("without the clauses:\n%s--- with them:\n%s", g, want)
			}
		})
	}
}

// unsay takes the reads and writes of the private functions away.
func unsay(p *project.Project) {
	files := []*project.SourceFile{p.Main, p.MainTests}
	for _, m := range p.Modules {
		files = append(files, m.ImplFiles()...)
	}
	for _, f := range files {
		if f == nil || f.AST == nil {
			continue
		}
		for _, it := range f.AST.Items {
			if d, ok := it.(*ast.FnDecl); ok {
				d.Clauses = slices.DeleteFunc(d.Clauses, func(c ast.Clause) bool { return c.Kind == ast.ClauseReads || c.Kind == ast.ClauseWrites })
			}
		}
	}
}
