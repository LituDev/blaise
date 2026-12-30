package parser

import (
	"fmt"
	"testing"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
)

// TestWrong gives the parser one wrong line at a time, and wants its first message. What
// is in internal/testdata/unproven is not said again here.
func TestWrong(t *testing.T) {
	// of is a contract with d, a declaration, and fn one with a function that has clause.
	of := func(d string) string { return "import cpp \"x.h\" {\n" + d + "\n}\n" }
	fn := func(clause string) string { return of("fn f(a: I32) -> I32\n= \"f($a)\"\n" + clause) }
	body := func(s string) string { return "fn f() {\n" + s + "\n}\n" }
	for _, c := range []struct {
		parse     func(path, src string, diags *diag.List) *ast.File
		src, want string
	}{
		// NAME: T = value
		{ParseFile, "const 1: U8 = 1", "1:7: P001 unexpected '1' (expected constant name)"},
		{ParseFile, "const A = 1", "1:9: P001 unexpected '=' (expected ':' and the constant's type)"},
		{ParseFile, "const A: U8 1", "1:13: P001 unexpected '1' (expected '=' and the constant's value)"},
		{ParseFile, "state 1: U8 = 1", "1:7: P001 unexpected '1' (expected state name)"},
		{ParseFile, "state a = 1", "1:9: P001 unexpected '=' (expected ':' and the state's type)"},
		{ParseFile, "state a: U8 1", "1:13: P001 unexpected '1' (expected '=' and the initial value)"},
		{ParseFile, "const table: U8 = 1", `1:7: P001 "table" is a keyword and cannot be a name (expected another name, such as tables or my_table)`},
		{ParseFile, "import cpp \"x.h\" {\n  fn f()\n}\nconst 1: U8 = 1", "1:1: P001 unexpected 'import' (expected an item: a foreign import is written in imports/<lib>.contract)"},
		{ParseFile, body("for x in xs where x > 1 {\nf()\n}"), "2:13: P001 unexpected 'where' (expected '{', and an if in the body)"},
		// words that are keywords only in their place
		{ParseFile, "table t: Row[min 4]", "1:14: P001 unexpected 'min' (expected 'max')"},
		{ParseFile, "fn f() recurses min 4 else E {\n}", "1:17: P001 unexpected 'min' (expected 'max' and a depth)"},
		{ParseFile, body("select until: 5 {\n}"), "2:8: P001 unexpected 'until' (expected 'within:' and the longest wait in milliseconds)"},
		{ParseContract, of("type T = own \"t*\" release \"free\""), "2:10: P001 unexpected 'own' (expected 'owned' or 'struct' and the C type)"},
		{ParseContract, of("type T = owned \"t*\" free \"free\""), "2:21: P001 unexpected 'free' (expected 'release' and the release function)"},
		{ParseContract, of("type T = owned \"t*\" release \"free\" never waits"), "2:42: P001 unexpected 'waits' (expected never blocks)"},
		{ParseContract, fn("never waits"), "4:7: P001 unexpected 'waits' (expected never blocks)"},
		{ParseContract, fn("no callbacks"), "4:4: P001 unexpected 'callbacks' (expected no library callbacks)"},
		{ParseContract, fn("no library calls"), "4:12: P001 unexpected 'calls' (expected no library callbacks)"},
		{ParseContract, fn("sets a.cap = result"), "4:8: P001 unexpected 'cap' (expected 'len')"},
		{ParseContract, fn("timeout 5 s -> E.V"), "4:11: P001 unexpected 's' (expected 'ms')"},
		// the end of a clause
		{ParseFile, "fn f() reads a b {\n}", "1:16: P001 unexpected 'b' (expected end of line after the clause)"},
		{ParseContract, fn("nothrow throws V"), "4:9: P001 unexpected 'throws' (expected end of line after the clause)"},
		{ParseContract, of("callback C(a: I32) = \"c\"\nduring call on thread"), "3:13: P001 unexpected 'on' (expected end of line after the clause)"},
		// the other clauses of C and C++
		{ParseContract, "import rust \"x.h\" {\n}\n", "1:8: P001 unknown import mode rust (expected cpp or process)"},
		{ParseContract, of("let a = 1"), "2:1: P001 unexpected 'let' (expected a contract item: const, type, enum, error, callback or fn)"},
		{ParseContract, of("") + "fn f()\n", "4:1: P001 unexpected 'fn' (expected end of file: a contract holds one import)"},
		{ParseContract, of("fn f() -> I32"), "3:1: P001 unexpected '}' (expected '=' and the C++ expression on the next line)"},
		{ParseContract, fn("result positive -> E"), "4:8: P001 unexpected 'positive' (expected a result test: negative, zero, nonzero, null or false)"},
		{ParseContract, fn("result null E"), "4:13: P001 unexpected 'E' (expected '->' and an error)"},
		{ParseContract, fn("sets a.len = 4"), "4:14: P001 unexpected '4' (expected 'result')"},
		{ParseContract, fn("timeout 0 ms -> E.V"), "4:9: P001 unexpected '0' (expected a time limit of 1 to 86400000 milliseconds)"},
		{ParseContract, fn("nul -> E"), "4:9: P001 unexpected end of line (expected '.' and the variant)"},
		{ParseContract, of("callback C(a: I32) = \"c\"\nduring lunch"), "3:8: P001 unexpected 'lunch' (expected during call, during library or on thread)"},
	} {
		var ds diag.List
		c.parse("a.blz", c.src, &ds)
		got := "nothing"
		if len(ds.Items) > 0 {
			d := ds.Items[0]
			got = fmt.Sprintf("%d:%d: %s %s (expected %s)", d.Range.Start.Line, d.Range.Start.Col, d.Code, d.Message, d.Expected)
		}
		if got != c.want {
			t.Errorf("%s\ngives %s\nnot   %s", c.src, got, c.want)
		}
	}
}
