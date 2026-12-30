package gbnf

import (
	"errors"
	"testing"
)

func TestRecognize(t *testing.T) {
	g, err := Parse(`
# arithmetic, with a left-recursive rule and every quantifier
root ::= expr
expr ::= expr ws [+-] ws term | term
term ::= num | "(" ws expr ws ")"
num  ::= "-"? [0-9]+ ("." [0-9]+)?
ws   ::= [ \t\n]*
`, "root")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"1", "1 + 2", "(1 +\n 2) - -3.5", "((4))"} {
		if err := g.Recognize(s); err != nil {
			t.Errorf("%q: %v", s, err)
		}
	}
	for s, col := range map[string]int{"1 +": 4, "(1": 3, "1.": 3, "": 1, "1 * 2": 3} {
		err := g.Recognize(s)
		var e *Error
		if !errors.As(err, &e) || e.Col != col {
			t.Errorf("%q: got %v, want an error at column %d", s, err, col)
		}
	}
}

func TestClasses(t *testing.T) {
	g, err := Parse(`root ::= "\"" ([^"\\\n] | "\\" [nt\\"])* "\""`, "root")
	if err != nil {
		t.Fatal(err)
	}
	for s, ok := range map[string]bool{`"a\"b"`: true, `"é"`: true, `"a\qb"`: false, "\"a\nb\"": false} {
		if got := g.Recognize(s) == nil; got != ok {
			t.Errorf("%q: accepted %v, want %v", s, got, ok)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for src, want := range map[string]string{
		`root ::= missing`:               "1:10: rule missing is used but never defined",
		"root ::= \"a\"\nroot ::= \"b\"": "2:5: rule root is defined twice",
		`root ::= ("a"`:                  "1:14: expected ')'",
		`root ::= "a`:                    "1:12: literal not closed",
	} {
		if _, err := Parse(src, "root"); err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}
