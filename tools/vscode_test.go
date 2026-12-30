package tools_test

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/token"
)

// rule is a rule of a TextMate grammar.
type rule struct {
	Name          string
	Include       string
	Match         string
	Begin         string
	End           string
	Captures      map[string]rule
	BeginCaptures map[string]rule
	EndCaptures   map[string]rule
	Patterns      []rule
}

type grammar struct {
	ScopeName  string
	Patterns   []rule
	Repository map[string]rule
}

func readJSON(t *testing.T, path string, into any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func readGrammar(t *testing.T) *grammar {
	t.Helper()
	g := &grammar{}
	readJSON(t, "vscode/syntaxes/blaise.tmLanguage.json", g)
	return g
}

func walk(r rule, visit func(rule)) {
	visit(r)
	for _, p := range r.Patterns {
		walk(p, visit)
	}
	for _, m := range []map[string]rule{r.Captures, r.BeginCaptures, r.EndCaptures} {
		for _, c := range m {
			walk(c, visit)
		}
	}
}

func (g *grammar) walk(visit func(rule)) {
	for _, r := range g.Patterns {
		walk(r, visit)
	}
	for _, r := range g.Repository {
		walk(r, visit)
	}
}

var (
	escape  = regexp.MustCompile(`\\.`)
	class   = regexp.MustCompile(`\[[^\]]*\]`)
	longish = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]+`)
)

// wordsOf are the words a regular expression spells out.
func wordsOf(re string) []string {
	return longish.FindAllString(class.ReplaceAllString(escape.ReplaceAllString(re, " "), " "), -1)
}

func (g *grammar) words() map[string]bool {
	ws := map[string]bool{}
	g.walk(func(r rule) {
		for _, re := range []string{r.Match, r.Begin, r.End} {
			for _, w := range wordsOf(re) {
				ws[w] = true
			}
		}
	})
	return ws
}

// parseDir parses the Go files of a package of the compiler, but for its tests.
func parseDir(t *testing.T, dir string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no Go files in %s", dir)
	}
	var fs []*ast.File
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(gotoken.NewFileSet(), p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		fs = append(fs, f)
	}
	return fs
}

// quoted adds to ws the words that stand alone between quotes in n.
func quoted(n ast.Node, ws map[string]bool) {
	ast.Inspect(n, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.ImportSpec:
			return false
		case *ast.BasicLit:
			if s, err := strconv.Unquote(x.Value); err == nil && longish.FindString(s) == s && s != "" {
				ws[s] = true
			}
		}
		return true
	})
}

func TestVSCodeFiles(t *testing.T) {
	var pkg struct {
		Contributes struct {
			Languages []struct {
				ID, Configuration string
				Extensions        []string
				Icon              struct{ Light, Dark string }
			}
			Grammars []struct{ Language, ScopeName, Path string }
		}
	}
	readJSON(t, "vscode/package.json", &pkg)
	langs, grammars := pkg.Contributes.Languages, pkg.Contributes.Grammars
	if len(langs) != 1 || len(grammars) != 1 {
		t.Fatalf("%d languages and %d grammars, want one of each", len(langs), len(grammars))
	}
	l := langs[0]
	for _, ext := range []string{".blz", ".contract"} {
		if !slices.Contains(l.Extensions, ext) {
			t.Errorf("%s files have no colours", ext)
		}
	}
	for _, p := range []string{l.Configuration, l.Icon.Light, l.Icon.Dark, grammars[0].Path} {
		if _, err := os.Stat(filepath.Join("vscode", p)); err != nil {
			t.Error(err)
		}
	}
	var conf map[string]any
	readJSON(t, filepath.Join("vscode", l.Configuration), &conf)

	g := readGrammar(t)
	if grammars[0].Language != l.ID || grammars[0].ScopeName != g.ScopeName {
		t.Errorf("package.json and the grammar disagree on %s, %s", l.ID, g.ScopeName)
	}
	icon, err := os.ReadFile("vscode/icon.svg")
	if err != nil {
		t.Fatal(err)
	}
	if logo, err := os.ReadFile("../docs/logo/icon.svg"); err != nil || !bytes.Equal(icon, logo) {
		t.Errorf("vscode/icon.svg is not a copy of docs/logo/icon.svg (%v)", err)
	}
}

// Every rule that is included exists, and the regular expressions keep to what
// Oniguruma and JavaScript read alike: what Go's take too, and lookaheads.
func TestGrammarRules(t *testing.T) {
	g := readGrammar(t)
	ahead := strings.NewReplacer("(?=", "(?:", "(?!", "(?:")
	g.walk(func(r rule) {
		if name, ok := strings.CutPrefix(r.Include, "#"); ok {
			if _, ok := g.Repository[name]; !ok {
				t.Errorf("no rule is named %s", name)
			}
		}
		if (r.Begin == "") != (r.End == "") {
			t.Errorf("begin %q but end %q", r.Begin, r.End)
		}
		for _, re := range []string{r.Match, r.Begin, r.End} {
			if _, err := regexp.Compile(ahead.Replace(re)); err != nil || strings.Contains(re, "(?<") {
				t.Errorf("%s: not a plain regular expression (%v)", re, err)
			}
		}
	})
}

// The rule named keywords has the keywords of the lexer, each once, and nothing else.
func TestKeywords(t *testing.T) {
	seen := map[string]int{}
	for _, r := range readGrammar(t).Repository["keywords"].Patterns {
		re, err := regexp.Compile(r.Match)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wordsOf(r.Match) {
			if _, ok := token.Keywords[w]; !ok {
				t.Errorf("%s is not a keyword", w)
			}
			if re.FindString(w) == w {
				seen[w]++
			}
		}
	}
	for w := range token.Keywords {
		if seen[w] != 1 {
			t.Errorf("the keyword %s is there %d times", w, seen[w])
		}
	}
}

// The words that are no keywords of the lexer, such as light, nothrow or List,
// are compared with the text of the compiler.
func TestOtherWords(t *testing.T) {
	inGrammar := readGrammar(t).words()

	known := map[string]bool{}
	for w := range token.Keywords {
		known[w] = true
	}
	for _, dir := range []string{"parser", "check", "types"} {
		for _, f := range parseDir(t, "../internal/"+dir) {
			quoted(f, known)
		}
	}
	for _, w := range []string{"cstr", "ptr", "cap"} { // of $x.cstr, in a contract
		known[w] = true
	}
	for w := range inGrammar {
		if !known[w] {
			t.Errorf("the grammar has %s, and the language does not", w)
		}
	}

	parsed := map[string]bool{}
	for _, f := range parseDir(t, "../internal/parser") {
		quoted(f, parsed)
	}
	delete(parsed, "size")     // a label of split
	delete(parsed, "constant") // what a message calls a const
	delete(parsed, "where")    // of other languages, which it only refuses
	for w := range parsed {
		if !inGrammar[w] {
			t.Errorf("the parser knows the word %s, and the grammar does not", w)
		}
	}

	given := map[string]bool{}
	for _, f := range parseDir(t, "../internal/check") {
		ast.Inspect(f, func(n ast.Node) bool {
			if v, ok := n.(*ast.ValueSpec); ok && (v.Names[0].Name == "builtinTypes" || v.Names[0].Name == "builtinFuncs") {
				quoted(v, given)
			}
			return true
		})
	}
	if !given["List"] || !given["narrow"] {
		t.Fatal("internal/check has no builtinTypes or no builtinFuncs")
	}
	delete(given, "Secret") // only there to say that there is none
	delete(given, "Stack")
	for w := range given {
		if !inGrammar[w] {
			t.Errorf("%s is built in, and the grammar does not have it", w)
		}
	}
}
