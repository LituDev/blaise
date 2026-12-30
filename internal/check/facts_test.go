package check

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/ast"
)

// deadLines are the lines of correct programs that never run, for a reason the
// solver knows: there the facts contradict each other, and should.
var deadLines = map[string]string{
	"t.append(\"abc\") else |_e| { return }": "proven/contracts: a precondition says that it fits",
	"return xs[9]":                           "proven/joins: x is 1 whenever n is, and that has returned",
	"xs.truncate(n)":                         "run/features: n is 3 and the list has 2",
	"if at > c.low { choices.push(Choice { item: c.item, low: c.low, at }) else return none }": "ports/regex: one was just taken out, so there is room",
}

// Facts that contradict each other prove anything, so where an obligation was proven
// they must be able to hold, all of them at once.
//
// This finds a fact that is false against others that are known, on a path that a
// program here takes: the second arm of a match that was believed always to run, in
// twelve of them. It does not find one that is only out of date (a variable that a
// loop changed and nothing forgot), as nothing speaks against that: the loops look
// for it themselves (turned), and running a program does.
//
// The programs of run/juliet are left out: they test a constant, so the arm that is
// not taken is dead in each.
func TestFactsHold(t *testing.T) {
	answers := NewMemCache(1 << 20) // each project has the library's functions again
	for _, dir := range dirs(t, "../testdata/spec/*", "../../examples/*", "../../bench/ports/*", "../testdata/proven/*", "../testdata/run/*", "../../std") {
		if filepath.Base(dir) == "juliet" {
			continue
		}
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			s := solverOrSkip(t)
			s.UseMemCache(answers)
			asked := 0
			s.proved = func(fc *fnCtx, sp ast.Span) {
				asked++
				a, err := s.Check(fc.decls, fc.facts, "false", fc.limit())
				if err != nil {
					t.Error(err)
				}
				if a != Proven {
					return
				}
				line := strings.TrimSpace(strings.Split(fc.x.f.Src, "\n")[sp.Start.Line-1])
				if deadLines[line] == "" {
					t.Errorf("%s:%d: the facts contradict each other: %s", fc.x.f.Path, sp.Start.Line, line)
				}
			}
			checkDir(t, s, dir)
			t.Logf("%d obligations", asked)
		})
	}
}
