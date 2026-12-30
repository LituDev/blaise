package check

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

func TestSolverValid(t *testing.T) {
	s, err := NewSolver()
	if err != nil {
		t.Skip(err)
	}
	defer s.Close()
	decls := []string{"(declare-const at Int)", "(declare-const len Int)"}
	facts := []string{"(<= 0 len 4096)", "(<= 0 at 4096)", "(not (< (- len at) 3))"}
	ok, err := valid(s, decls, facts, "(<= (+ at 3) len)")
	if err != nil || !ok {
		t.Fatalf("expected proof, got %v %v", ok, err)
	}
	ok, err = valid(s, decls, facts[:2], "(<= (+ at 3) len)")
	if err != nil || ok {
		t.Fatalf("expected no proof, got %v %v", ok, err)
	}
	if _, err := valid(s, nil, nil, "(undeclared_name)"); err == nil {
		t.Fatal("expected an error for an undeclared name")
	}
	ok, err = valid(s, decls, facts, "(<= (+ at 3) len)")
	if err != nil || !ok {
		t.Fatalf("solver desynchronised: %v %v", ok, err)
	}
}

func TestSolverCache(t *testing.T) {
	dir := t.TempDir()
	decls := []string{"(declare-const at Int)", "(declare-const len Int)"}
	facts := []string{"(<= 0 len 4096)", "(<= 0 at 4096)", "(not (< (- len at) 3))"}
	goals := map[string]Answer{"(<= (+ at 3) len)": Proven, "(< (+ at 3) len)": Refuted}
	for round := 0; round < 2; round++ {
		s, err := NewSolver()
		if err != nil {
			t.Skip(err)
		}
		s.UseCache(dir)
		for g, want := range goals {
			got, err := s.Check(decls, facts, g, LinearSteps)
			if err != nil || got != want {
				t.Fatalf("round %d, %s: got %v %v, want %v", round, g, got, err, want)
			}
		}
		// A different timeout is a different query.
		if _, err := s.Check(decls, facts, "(<= (+ at 3) len)", NonlinearSteps); err != nil {
			t.Fatal(err)
		}
		s.Close()
		if want := round * 3; s.Hits != want {
			t.Fatalf("round %d: %d cache hits, want %d", round, s.Hits, want)
		}
	}
	// An error is not cached.
	s, err := NewSolver()
	if err != nil {
		t.Skip(err)
	}
	defer s.Close()
	s.UseCache(dir)
	for i := 0; i < 2; i++ {
		if _, err := s.Check(nil, nil, "(undeclared_name)", LinearSteps); err == nil {
			t.Fatal("expected an error for an undeclared name")
		}
	}
}

// A memory cache answers as the file cache does, across solvers, and keeps
// at most Max answers.
func TestMemCache(t *testing.T) {
	decls := []string{"(declare-const at Int)", "(declare-const len Int)"}
	facts := []string{"(<= 0 at)", "(< (+ at 4) len)"}
	goal := "(<= (+ at 3) len)"
	m := NewMemCache(4)
	for round := 0; round < 2; round++ {
		s, err := NewSolver()
		if err != nil {
			t.Skip(err)
		}
		s.UseMemCache(m)
		if got, err := s.Check(decls, facts, goal, LinearSteps); err != nil || got != Proven {
			t.Fatalf("round %d: got %v %v", round, got, err)
		}
		s.Close()
		if s.Hits != round {
			t.Fatalf("round %d: %d cache hits, want %d", round, s.Hits, round)
		}
	}
	for i := 0; i < 20; i++ {
		m.put(fmt.Sprint(i), Proven)
		if m.Len() > m.Max {
			t.Fatalf("%d answers kept, at most %d", m.Len(), m.Max)
		}
	}
	if _, ok := m.get("19"); !ok {
		t.Fatal("the latest answer was dropped")
	}
}

// TestImpliedFails wants the error on one goal asked alone, and not a no for it, and the
// solver ready for the next question. A script stands for a solver that gives up on
// all goals together, answers the first and fails on the second.
func TestImpliedFails(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip(err)
	}
	path := filepath.Join(t.TempDir(), "solver")
	if err := os.WriteFile(path, []byte("#!"+sh+`
n=0
while read -r line; do
  case $line in
  '(check-sat)')
    n=$((n + 1))
    case $n in
    1) echo unknown ;;
    3) echo '(error "out of memory")' ;;
    *) echo unsat ;;
    esac ;;
  '(echo "'*) line=${line#*\"}; echo "${line%%\"*}" ;;
  esac
done
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BLAISE_Z3", path)
	s, err := NewSolver()
	if err != nil {
		t.Skip(err)
	}
	defer s.Close()
	yes, err := s.Implied(nil, nil, []string{"true", "true", "true"}, LinearSteps)
	if err == nil || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("got %v and the error %v, want the one of the second goal", yes, err)
	}
	if !yes[0] || yes[1] || yes[2] {
		t.Errorf("got %v, want only the first proven", yes)
	}
	if a, err := s.Check(nil, nil, "true", LinearSteps); a != Proven || err != nil {
		t.Errorf("the next question: got %v %v", a, err)
	}
}

func valid(s *Solver, decls, facts []string, goal string) (bool, error) {
	a, err := s.Check(decls, facts, goal, LinearSteps)
	return a == Proven, err
}

// dying is the way to a solver that ends at one of the things it is sent, or, when it
// has no process to end, that does not understand that one.
type dying struct {
	io.WriteCloser
	solver     *os.Process
	sent, last int // last is 0 for one that does not end
}

func (d *dying) Write(b []byte) (int, error) {
	d.sent++
	if d.sent == d.last && d.solver == nil {
		b = append([]byte("(assert nonsense)\n"), b...)
	} else if d.sent == d.last {
		_ = d.solver.Kill()
		return 0, errors.New("killed by the test")
	}
	return d.WriteCloser.Write(b)
}

// TestSolverFails wants a program that is accepted refused when the solver ends in the
// middle, and for that alone (V007): nothing else may be said of it, as no proof of it
// was tried and failed. Which message would be depends on the question it ends at.
func TestSolverFails(t *testing.T) {
	for _, dir := range []string{"internal/testdata/proven/contracts", "internal/testdata/spec/rtp", "internal/testdata/run/generics2", "examples/seek"} {
		t.Run(dir, func(t *testing.T) {
			t.Parallel()
			ending := func(last int, ends bool) (*diag.List, int) {
				s := solverOrSkip(t)
				d := &dying{WriteCloser: s.in, last: last}
				if ends {
					d.solver = s.cmd.Process
				}
				s.in = d
				return checkDir(t, s, "../../"+dir), d.sent
			}
			_, all := ending(0, true)
			for _, last := range []int{1, 2, all / 4, all / 2, all * 3 / 4, all} {
				for _, ends := range []bool{true, false} {
					d, _ := ending(last, ends)
					if !ends && d.Len() == 0 {
						continue // it was no question, and its answer is not looked at
					}
					if d.Len() != 1 || d.Items[0].Code != diag.ProveSolver {
						var b strings.Builder
						d.WriteText(&b)
						t.Errorf("the solver fails at %d of %d (and ends: %v): want V007 alone, got\n%s", last, all, ends, b.String())
					}
				}
			}
		})
	}
}

// TestUnansweredIsReportedLast wants V007 after what every other check reports, on
// each way out, so that a question asked by any of them would be in time for it: the
// answer taken for it is yes.
func TestUnansweredIsReportedLast(t *testing.T) {
	for dir, last := range map[string]string{
		"mayblock":    diag.CheckMayBlock, // found when all bodies are checked
		"selfcontain": diag.CheckDecl,     // which ends it before the bodies
	} {
		var d diag.List
		p := project.Load("../testdata/unproven/"+dir, &d)
		project.Check(p, &d)
		c := newChecker(p, solverOrSkip(t), &d, Options{})
		c.unanswered = func() { d.Errorf(diag.ProveSolver, "", diag.Range{}, "no answer") }
		c.program()
		n := d.Len()
		if n < 2 || d.Items[n-1].Code != diag.ProveSolver {
			t.Fatalf("%s: V007 is not the last of %d", dir, n)
		}
		if !slices.ContainsFunc(d.Items, func(i diag.Diagnostic) bool { return i.Code == last }) {
			t.Errorf("%s: %s is not reported, so this shows nothing", dir, last)
		}
		if c.solver != nil {
			t.Errorf("%s: the solver can still be asked", dir)
		}
	}
}
