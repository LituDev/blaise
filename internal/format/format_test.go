package format_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/parser"
	"github.com/LituDev/blaise/internal/token"
)

func sources(t *testing.T) []string {
	t.Helper()
	var files []string
	for _, root := range []string{"../../examples", "../../bench/ports", "../testdata/spec", "../../std"} {
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && strings.HasSuffix(p, ".blz") && !strings.HasSuffix(p, ".test.blz") {
				files = append(files, p)
			}
			return nil
		})
	}
	if len(files) == 0 {
		t.Fatal("no sources found")
	}
	return files
}

func mustFormat(t *testing.T, name, src string) string {
	t.Helper()
	var d diag.List
	f := parser.ParseFile(name, src, &d)
	if d.Len() > 0 {
		var b strings.Builder
		d.WriteText(&b)
		t.Fatalf("%s does not parse:\n%s", name, b.String())
	}
	return format.Format(f)
}

// scramble keeps every token and line break but drops indentation and puts
// three spaces between tokens, plus tabs and trailing spaces.
func scramble(name, src string) string {
	var d diag.List
	f := parser.ParseFile(name, src, &d)
	var b strings.Builder
	atLineStart := true
	for _, tok := range f.Tokens {
		switch tok.Kind {
		case token.EOF:
		case token.Newline:
			b.WriteString(" \t\n")
			atLineStart = true
		default:
			if atLineStart {
				b.WriteString("\t")
			} else {
				b.WriteString("   ")
			}
			b.WriteString(tok.Text)
			atLineStart = false
		}
	}
	return b.String()
}

// Formatting a formatted file changes nothing, and formatting a scrambled
// copy gives back the formatted file: the output depends only on the tokens
// and line breaks.
func TestFormatIsCanonical(t *testing.T) {
	for _, path := range sources(t) {
		t.Run(path, func(t *testing.T) {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			once := mustFormat(t, path, src)
			if once != src {
				t.Errorf("source is not formatted")
			}
			if twice := mustFormat(t, path, once); twice != once {
				t.Errorf("formatting is not idempotent")
			}
			if got := mustFormat(t, path, scramble(path, src)); got != once {
				t.Errorf("scrambled copy formats differently:\n%s", got)
			}
		})
	}
}

func TestFormatRules(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"blank lines collapse and trim", "\n\nconst A: U8 = 1\n\n\n\nconst B: U8 = 2\n\n", "const A: U8 = 1\n\nconst B: U8 = 2\n"},
		{"no blank line inside braces", "fn f() {\n\n  let x = 1\n\n}\n", "fn f() {\n  let x = 1\n}\n"},
		{"unary and binary minus", "fn f(a: I8) -> I8 {\n  return - a -  -1\n}\n", "fn f(a: I8) -> I8 {\n  return -a - -1\n}\n"},
		{"columns, binder, ranges", "test \"t\" {\n  let x = t.find( .a == 1 && ! .b ) else | e | { return }\n  let y = buf[ 1 .. n ]\n}\n",
			"test \"t\" {\n  let x = t.find(.a == 1 && !.b) else |e| { return }\n  let y = buf[1..n]\n}\n"},
		{"clauses indent, brace on its own line", "fn f() -> or E\nwrites t\n{\nreturn\n}\n", "fn f() -> or E\n  writes t\n{\n  return\n}\n"},
		{"else continuation", "fn f() -> U8 or E {\nreturn g()\nelse fail X\n}\n", "fn f() -> U8 or E {\n  return g()\n    else fail X\n}\n"},
		{"field alignment", "type P {\n  x: U8\n  longer: U8 // c\n}\n", "type P {\n  x:      U8\n  longer: U8 // c\n}\n"},
		{"arm alignment", "fn f(x: U8) -> U8 {\n  return match x {\n    0 -> 1\n    _ -> 2\n    1..=9 -> 3\n  }\n}\n",
			"fn f(x: U8) -> U8 {\n  return match x {\n    0     -> 1\n    _     -> 2\n    1..=9 -> 3\n  }\n}\n"},
		{"go and its kind", "fn f() {\n  let a = go   heavy  g( x )?\n  let b = go  light\tlight(x) ?\n}\n",
			"fn f() {\n  let a = go heavy g(x)?\n  let b = go light light(x)?\n}\n"},
		{"no record literal in a condition", "fn f(e: E) {\n  if e == Short { fail Short }\n}\n", "fn f(e: E) {\n  if e == Short { fail Short }\n}\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := mustFormat(t, "x.blz", c.in); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}
