package check

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
)

// Solver talks to one persistent `z3 -in` process. Every query runs between
// (push) and (pop), so the process keeps no state between queries.
type Solver struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *bufio.Reader
	seq     int
	steps   int // the limit set in the process
	version string
	cache   *proofCache
	Queries int // queries asked, cached or not
	Hits    int // queries answered by the cache
	// proved, when set, is called for each obligation that was proven at sp. A test
	// asks there whether the facts can be so at all.
	proved func(fc *fnCtx, sp ast.Span)
}

// SolverPath is the z3 binary; BLAISE_Z3 overrides it.
func SolverPath() string {
	if p := os.Getenv("BLAISE_Z3"); p != "" {
		return p
	}
	return "z3"
}

func NewSolver() (*Solver, error) {
	cmd := exec.Command(SolverPath(), "-in", "-smt2")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("cannot start the solver %q, which has to be installed (docs/install.md): %w", SolverPath(), err)
	}
	s := &Solver{cmd: cmd, in: in, out: bufio.NewReader(out), steps: LinearSteps}
	if _, err := s.run(fmt.Sprintf("(set-option :timeout %d)\n(set-option :rlimit %d)", hang, LinearSteps)); err != nil {
		s.Close()
		return nil, err
	}
	lines, err := s.run("(get-info :version)")
	if err != nil {
		s.Close()
		return nil, err
	}
	s.version = strings.Join(lines, " ")
	return s, nil
}

func (s *Solver) Close() {
	if s == nil || s.cmd == nil {
		return
	}
	_ = s.in.Close()
	_ = s.cmd.Wait()
	s.cmd = nil
}

// run sends script and returns the lines it printed.
func (s *Solver) run(script string) ([]string, error) {
	s.seq++
	marker := fmt.Sprintf("blaise-done-%d", s.seq)
	if _, err := io.WriteString(s.in, script+"\n(echo \""+marker+"\")\n"); err != nil {
		return nil, err
	}
	var lines []string
	for {
		l, err := s.out.ReadString('\n')
		if err != nil {
			return lines, fmt.Errorf("solver stopped: %w", err)
		}
		l = strings.TrimSpace(l)
		if l == marker {
			return lines, nil
		}
		lines = append(lines, l)
	}
}

// Answer is the outcome of one query.
type Answer int

const (
	Refuted Answer = iota // the goal does not follow: the solver found a counterexample
	Proven                // the goal follows from the facts
	Unknown               // the solver gave up, usually on nonlinear arithmetic
)

// What a query may cost, in the solver's own steps (rlimit), some 4 million a
// second. Steps and not time, so that a program is not refused on a slow or a busy
// machine and accepted on another. A linear query takes a few thousand. One with
// products or quotients of two variables may not finish at all, so it gets less, and
// an unproven result says the solver gave up.
//
// In std, the examples and the test programs, the costliest query that proves
// something takes 1.2 million steps, or 1.0 with products, and the costliest that is
// refuted 4.3 million.
const (
	LinearSteps    = 20_000_000
	NonlinearSteps = 4_000_000

	// hang is the milliseconds after which a query is stopped whatever its steps,
	// so that a fault of the solver does not hold a build for ever.
	hang = 60_000
)

// Check asks whether the facts imply goal, in at most so many steps. decls are
// declare-const commands; facts and goal are SMT-LIB Bool terms.
func (s *Solver) Check(decls, facts []string, goal string, steps int) (Answer, error) {
	known := script(decls, facts)
	key, a, hit := s.cached(known+goal, steps)
	if hit {
		return a, nil
	}
	a, err := s.ask(s.limited(steps) + "(push)\n" + known + "(assert (not " + goal + "))\n(check-sat)\n(pop)")
	if err == nil {
		s.settle(key, a)
	}
	return a, err
}

// cached looks a query up, and gives the key to settle it with when it is not there.
func (s *Solver) cached(query string, steps int) (key string, a Answer, hit bool) {
	s.Queries++
	if s.cache == nil {
		return "", Unknown, false
	}
	key = s.cacheKey(query, steps)
	if a, hit = s.cache.get(key); hit {
		s.Hits++
	}
	return key, a, hit
}

func (s *Solver) settle(key string, a Answer) {
	if s.cache != nil {
		s.cache.put(key, a)
	}
}

// script declares and asserts what is known.
func script(decls, facts []string) string {
	var b strings.Builder
	for _, d := range decls {
		b.WriteString(d)
		b.WriteByte('\n')
	}
	for _, f := range facts {
		b.WriteString("(assert ")
		b.WriteString(f)
		b.WriteString(")\n")
	}
	return b.String()
}

// limited is the command that sets the limit, when it changes.
func (s *Solver) limited(steps int) string {
	if steps == s.steps {
		return ""
	}
	s.steps = steps
	return fmt.Sprintf("(set-option :rlimit %d)\n", steps)
}

// Implied reports which of the goals the facts imply. It asks for all at once:
// when they do not follow, the solver's counterexample breaks some, those are
// dropped, and it asks for the rest. So the work goes with the number of
// examples, not of goals. The goals name only what decls declares.
func (s *Solver) Implied(decls, facts, goals []string, steps int) ([]bool, error) {
	out := make([]bool, len(goals))
	known := script(decls, facts)
	keys := make([]string, len(goals))
	var left []int
	for i, g := range goals {
		key, a, hit := s.cached(known+g, steps)
		keys[i], out[i] = key, hit && a == Proven
		if !hit {
			left = append(left, i)
		}
	}
	if len(left) == 0 {
		return out, nil
	}
	settle := func(i int, a Answer) {
		out[i] = a == Proven
		s.settle(keys[i], a)
	}
	var b strings.Builder
	b.WriteString(s.limited(steps) + "(push)\n" + known)
	for _, i := range left {
		fmt.Fprintf(&b, "(define-fun goal!%d () Bool %s)\n", i, goals[i])
	}
	if lines, err := s.run(b.String()); err != nil {
		return out, err
	} else if err := firstError(lines); err != nil {
		_, _ = s.run("(pop)")
		return out, err
	}
	for len(left) > 0 {
		var names strings.Builder
		for _, i := range left {
			fmt.Fprintf(&names, " goal!%d", i)
		}
		// If the solver stopped, the next command says so. After another error each
		// goal is asked alone.
		all, _ := s.ask("(push)\n(assert (not (and true" + names.String() + ")))\n(check-sat)")
		broken := map[int]bool{}
		if all == Refuted {
			lines, err := s.run("(get-value (" + names.String() + "))")
			if err != nil {
				return out, err
			}
			for _, m := range goalFalse.FindAllStringSubmatch(strings.Join(lines, " "), -1) {
				n, _ := strconv.Atoi(m[1])
				broken[n] = true
			}
		}
		if _, err := s.run("(pop)"); err != nil {
			return out, err
		}
		var next []int
		for _, i := range left {
			switch {
			case all == Proven:
				settle(i, Proven)
			case broken[i]:
				settle(i, Refuted)
			default:
				next = append(next, i)
			}
		}
		if len(next) == len(left) {
			// It gave up on all together, or its example is not a whole one.
			for _, i := range left {
				a, err := s.ask(fmt.Sprintf("(push)\n(assert (not goal!%d))\n(check-sat)\n(pop)", i))
				if err != nil {
					_, _ = s.run("(pop)")
					return out, err
				}
				settle(i, a)
			}
			next = nil
		}
		left = next
	}
	_, err := s.run("(pop)")
	return out, err
}

var goalFalse = regexp.MustCompile(`goal!(\d+)\|? false`)

func firstError(lines []string) error {
	for _, l := range lines {
		if strings.HasPrefix(l, "(error") {
			return fmt.Errorf("solver: %s", l)
		}
	}
	return nil
}

func (s *Solver) ask(query string) (Answer, error) {
	lines, err := s.run(query)
	if err != nil {
		return Unknown, err
	}
	for _, l := range lines {
		switch {
		case l == "unsat":
			return Proven, nil
		case l == "sat":
			return Refuted, nil
		case l == "unknown":
			return Unknown, nil
		case strings.HasPrefix(l, "(error"):
			return Unknown, fmt.Errorf("solver: %s", l)
		}
	}
	return Unknown, fmt.Errorf("solver gave no answer")
}
