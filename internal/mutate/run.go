package mutate

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

// Outcome is what noticed a mutant.
type Outcome string

const (
	Checker  Outcome = "checker"  // the program no longer checks
	Tests    Outcome = "tests"    // a test failed, or the runner crashed or hung
	Survived Outcome = "survived" // nothing noticed
)

// Result is the fate of one mutant.
type Result struct {
	*Mutant
	Outcome Outcome
	Detail  string // the diagnostic or the failing test, when one noticed
}

// Options configure a run.
type Options struct {
	CXX     string        // the C++ compiler; c++ when empty
	Jobs    int           // compilers run at once; the number of CPUs when 0
	Timeout time.Duration // per test run; 10s when 0
	Max     int           // stop after this many mutants; all when 0
	// Progress, when set, is called after each mutant is decided.
	Progress func(done, total int)
}

// Run checks the project, runs its tests once to see that they pass, then
// tries every mutant. The checker runs one mutant at a time (it edits the
// shared syntax tree); compiling and running the tests is parallel.
func Run(p *project.Project, solver *check.Solver, o Options) ([]Result, error) {
	if o.CXX == "" {
		o.CXX = "c++"
	}
	if o.Jobs <= 0 {
		o.Jobs = runtime.NumCPU()
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	dir, err := os.MkdirTemp("", "blaise-mutate-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "blaise.hpp"), []byte(emit.Runtime), 0o644); err != nil {
		return nil, err
	}

	var diags diag.List
	prog := check.Check(p, solver, &diags)
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		return nil, fmt.Errorf("the project does not check; fix it before mutating it:\n%s", b.String())
	}
	cflags, libs := emit.ForeignFlags(prog, true)
	r := &runner{o: o, dir: dir, cflags: cflags, libs: libs}
	if out, ok := r.test("base", emit.Program(prog)); !ok {
		return nil, fmt.Errorf("the tests fail before any change:\n%s", out)
	}

	ms := Find(p)
	if o.Max > 0 && len(ms) > o.Max {
		ms = ms[:o.Max]
	}
	results := make([]Result, len(ms))
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	finish := func() {
		mu.Lock()
		done++
		if o.Progress != nil {
			o.Progress(done, len(ms))
		}
		mu.Unlock()
	}
	sem := make(chan struct{}, o.Jobs)
	for i, m := range ms {
		results[i].Mutant = m
		m.apply()
		var d diag.List
		mp := check.Check(p, solver, &d)
		src := ""
		if d.Len() == 0 {
			src = emit.Program(mp)
		}
		m.undo()
		if d.Len() > 0 {
			d.Sort()
			results[i].Outcome, results[i].Detail = Checker, firstLine(&d)
			finish()
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, src string) {
			defer wg.Done()
			defer func() { <-sem }()
			out, ok := r.test(fmt.Sprintf("m%d", i), src)
			if ok {
				results[i].Outcome = Survived
			} else {
				results[i].Outcome, results[i].Detail = Tests, failedTest(out)
			}
			finish()
		}(i, src)
	}
	wg.Wait()
	return results, nil
}

type runner struct {
	o            Options
	dir          string
	cflags, libs []string
}

// test compiles src with its test runner and runs it. It reports whether
// every test passed, with the runner's output.
func (r *runner) test(name, src string) (string, bool) {
	cpp := filepath.Join(r.dir, name+".cpp")
	bin := filepath.Join(r.dir, name)
	if err := os.WriteFile(cpp, []byte(src), 0o644); err != nil {
		return err.Error(), false
	}
	defer os.Remove(cpp)
	defer os.Remove(bin)
	args := append([]string{"-std=c++20", "-O0", "-w", "-DBZ_TEST"}, r.cflags...)
	args = append(append(args, cpp, "-o", bin), r.libs...)
	if out, err := exec.Command(r.o.CXX, args...).CombinedOutput(); err != nil {
		return "the C++ compiler failed: " + string(out), false
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.o.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "the tests did not finish within " + r.o.Timeout.String(), false
	}
	return out.String(), err == nil
}

func firstLine(d *diag.List) string {
	var b bytes.Buffer
	d.WriteText(&b)
	l, _, _ := strings.Cut(b.String(), "\n")
	return l
}

// failedTest is the first FAIL line of a runner's output, or its last line.
func failedTest(out string) string {
	ls := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for _, l := range ls {
		if strings.HasPrefix(l, "FAIL ") {
			return strings.TrimSpace(strings.TrimPrefix(l, "FAIL "))
		}
	}
	return ls[len(ls)-1]
}
