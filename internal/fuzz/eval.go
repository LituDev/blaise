package fuzz

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/parser"
	"github.com/LituDev/blaise/internal/project"
)

// Kind is what became of one program.
type Kind string

// Outcomes that are not findings: the program was refused, or it ran and
// its tests passed or failed. A mutated program computes something else, so
// a failing test is expected.
const (
	Refused Kind = "refused" // the parser, the checker or the stack check refused it
	Passed  Kind = "passed"
	Failed  Kind = "failed" // a test failed, as it may
	Timeout Kind = "timeout"
	Skipped Kind = "skipped" // the environment, not the program: a thread that cannot start, a small ulimit
	Stopped Kind = "stopped" // a stop the spec promises, such as a Count past 2^64 (4.1.1)
)

// specStops are the runtime stops the spec describes as the behaviour of a
// program that checks: they share bz::trap with the tests of proofs, but
// stopping there is what the program must do, not a wrong proof.
var specStops = []string{
	"Count passed 2^64", // spec 4.1.1: passing 2^64 stops the program
}

// Findings: a program the checker accepted did something the guarantees
// rule out, or the compiler itself broke.
const (
	CheckerPanic Kind = "checker-panic"    // the checker or the emitter panicked
	CheckerFault Kind = "checker-fault"    // the solver did not take a question, or the checker saw that it left a proof out
	Accepted     Kind = "wrongly-accepted" // the checker took a statement that the language refuses
	CxxRejected  Kind = "cxx-rejected"     // the C++ compiler refused the emitted code
	Trap         Kind = "proof-trap"       // a runtime test of a proven fact failed: a wrong proof
	Sanitizer    Kind = "sanitizer"        // ASan or UBSan stopped the program
	Crash        Kind = "crash"            // killed by a signal with no report
	Diverged     Kind = "release-diverged" // the optimised build behaves differently
	LightDiffers Kind = "light-differs"    // light tasks answer something else than heavy ones, or nothing
	LoopDiffers  Kind = "loop-differs"     // a parallel for gives something else than on one thread, or than an ordinary loop
)

// IsFinding reports whether k is a bug in the compiler or its runtime.
func (k Kind) IsFinding() bool {
	switch k {
	case CheckerPanic, CheckerFault, Accepted, CxxRejected, Trap, Sanitizer, Crash, Diverged, LightDiffers, LoopDiffers:
		return true
	}
	return false
}

// Result is the fate of one program.
type Result struct {
	Kind      Kind
	Signature string // what identifies the bug, for findings: the same bug twice has the same one
	Detail    string // the diagnostic, the compiler's output or the program's
	Stdout    string // the test runner's standard output, when it ran
	Duration  time.Duration
}

// Tree is a project held in memory: its path relative to the root, with
// forward slashes, to its text. generated/ is left out.
type Tree map[string]string

// ReadTree reads the project at dir.
func ReadTree(dir string) (Tree, error) {
	t := Tree{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		r, _ := filepath.Rel(dir, path)
		r = filepath.ToSlash(r)
		if d.IsDir() {
			if path != dir && (strings.HasPrefix(d.Name(), ".") || r == "generated") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		t[r] = string(b)
		return nil
	})
	return t, err
}

// Write puts the tree under dir, which it empties first.
func (t Tree) Write(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	for r, s := range t {
		p := filepath.Join(dir, filepath.FromSlash(r))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (t Tree) clone() Tree {
	c := make(Tree, len(t))
	for k, v := range t {
		c[k] = v
	}
	return c
}

// Mutable lists the files a mutation may change: the implementation of
// each module and its tests. Surfaces must match the implementation, and
// contracts are trusted facts about foreign code, not the checker's.
func (t Tree) Mutable() []string {
	var out []string
	for r := range t {
		if strings.HasPrefix(r, "src/") && strings.HasSuffix(r, ".blz") && !strings.HasSuffix(r, ".api.blz") {
			out = append(out, r)
		}
	}
	sort.Strings(out)
	return out
}

// formatSources rewrites each source in canonical form, as blaise fmt
// would, so that the layout rules do not refuse a mutated program for its
// spacing. A file that does not parse is left as it is: the checker
// reports it.
func (t Tree) formatSources() {
	for r, s := range t {
		if !strings.HasPrefix(r, "src/") {
			continue
		}
		var d diag.List
		f := parser.ParseFile(r, s, &d)
		if d.Len() == 0 {
			t[r] = format.Format(f)
		}
	}
}

// Evaluator builds and runs programs in a directory of its own. It is not
// safe for concurrent use: each worker has one.
type Evaluator struct {
	Dir     string
	CXX     string
	Timeout time.Duration
	Diff    bool // also build the release runner and compare
	Made    Made // what the programs are, when they are not mutants
	solver  *check.Solver
	mistake string            // one for the emitter to make, in a test
	checked int               // programs checked by this solver
	tune    []string          // more flags of a release build with CXX
	runtime string            // another for made programs, in a test
	built   map[string]string // what evalTasks has built, and of which program
}

// solverLife is how many programs one z3 process checks before it is
// replaced. z3 keeps memory across push and pop: one process per worker
// grew to 700 MB in four hours and 24 of them filled the fuzzing machine.
const solverLife = 200

// proofs is the proof cache of every evaluator in the process. It is in
// memory: a campaign asks millions of queries, and a file for each filled
// the inodes of the fuzzing machine's disk in one night. 1<<20 answers are
// a few hundred megabytes at most.
var proofs = check.NewMemCache(1 << 20)

// NewEvaluator starts a solver for a worker whose files go under dir.
func NewEvaluator(dir, cxx string, timeout time.Duration, diff bool) (*Evaluator, error) {
	s, err := check.NewSolver()
	if err != nil {
		return nil, err
	}
	s.UseMemCache(proofs)
	if cxx == "" {
		cxx = "c++"
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &Evaluator{Dir: dir, CXX: cxx, Timeout: timeout, Diff: diff, solver: s, tune: emit.TuneFlags(cxx)}, nil
}

// Close stops the solver.
func (e *Evaluator) Close() { e.solver.Close() }

// fresh replaces the solver once it has checked solverLife programs. When a
// new one cannot start, the old one goes on.
func (e *Evaluator) fresh() {
	e.checked++
	if e.checked < solverLife {
		return
	}
	s, err := check.NewSolver()
	if err != nil {
		return
	}
	s.UseMemCache(proofs)
	e.solver.Close()
	e.solver, e.checked = s, 0
}

// Eval checks, builds and runs the tests of t as blaise test does, with the
// sanitizers, and classifies what happened.
func (e *Evaluator) Eval(t Tree) (res Result) {
	start := time.Now()
	defer func() { res.Duration = time.Since(start) }()
	e.fresh()
	switch e.Made {
	case Tasks:
		return e.evalTasks(t)
	case Loops:
		return e.evalLoops(t)
	case Proofs:
		return e.evalProofs(t)
	}
	prog, res, ok := e.load(t)
	if !ok {
		return res
	}
	bin, res, ok := e.build(prog, "out", slices.Concat(emit.Flags, []string{"-DBZ_TEST"}), true)
	if !ok {
		return res
	}
	res = e.run(bin)
	if src, _ := os.ReadFile(bin + ".cpp"); noDevice(res, string(src)) {
		res.Kind = Stopped
	}
	if !e.Diff || (res.Kind != Passed && res.Kind != Failed) || !deterministic(prog) {
		return res
	}
	relFlags := slices.Concat(emit.ReleaseFlags, emit.HostFlags, []string{"-DBZ_TEST"})
	if trusted, _ := emit.Trusted(prog); trusted {
		relFlags = append(relFlags, emit.TrustProofs)
	}
	rbin, rres, ok := e.build(prog, "release", relFlags, false)
	if !ok {
		if rres.Kind == Refused {
			return res // the release frames are over the limit: refused, not a bug
		}
		return rres
	}
	rel := e.run(rbin)
	switch {
	case rel.Kind.IsFinding():
		rel.Signature = "release " + rel.Signature
		rel.Detail = "the release build only:\n" + rel.Detail
		return rel
	case rel.Kind == Timeout || rel.Kind == Skipped:
		return res
	case rel.Stdout != res.Stdout:
		// Run the debug build again: a program whose output changes from
		// run to run says nothing by differing.
		if again := e.run(bin); again.Stdout != res.Stdout {
			return res
		}
		return Result{Kind: Diverged, Signature: "release-diverged " + firstDiff(res.Stdout, rel.Stdout),
			Detail: "debug:\n" + res.Stdout + "\nrelease:\n" + rel.Stdout, Stdout: res.Stdout}
	}
	return res
}

// noDevice reports a program that was stopped at a register of a device: that is
// where the program says it is, and a mutant may say so of any address.
func noDevice(res Result, src string) bool {
	return res.Kind == Sanitizer && strings.Contains(res.Signature, " SEGV ") && strings.Contains(src, "bz::mmio_")
}

// deterministic reports whether the tests of prog should print the same
// thing on every run: no tasks or sockets.
func deterministic(prog *check.Program) bool {
	return len(prog.Tasks) == 0 && !prog.Net
}

// load checks t, in the layout of blaise fmt.
func (e *Evaluator) load(t Tree) (*check.Program, Result, bool) {
	t = t.clone()
	t.formatSources()
	d, prog, res := e.diagnose(t)
	if res.Kind == "" && prog == nil {
		res = Result{Kind: Refused, Detail: firstDiag(d)}
	}
	return prog, res, prog != nil
}

// diagnose gives all that the checker says of t, and its program when that is
// nothing. The result is of a checker that did not come to an end.
func (e *Evaluator) diagnose(t Tree) (d *diag.List, prog *check.Program, res Result) {
	d = &diag.List{}
	root := filepath.Join(e.Dir, "proj")
	if err := t.Write(root); err != nil {
		return d, nil, Result{Kind: Skipped, Detail: err.Error()}
	}
	defer func() {
		if r := recover(); r != nil {
			prog, res = nil, panicResult("checker", r)
		}
	}()
	p := project.Load(root, d)
	project.Check(p, d)
	if d.Len() == 0 {
		prog = check.Check(p, e.solver, d)
	}
	if d.Len() > 0 {
		prog = nil
	}
	for _, it := range d.Items {
		if it.Code == diag.ProveSolver { // no program is at fault for this one
			if strings.HasPrefix(it.Message, "the solver failed") && !strings.Contains(it.Message, "(error") {
				e.checked = solverLife // it is gone, and the next program has another
				return d, nil, Result{Kind: Skipped, Detail: it.Message}
			}
			return d, nil, Result{Kind: CheckerFault, Signature: reNumbers.ReplaceAllString(it.Message, "N"), Detail: it.Code + " " + it.Message}
		}
	}
	return d, prog, Result{}
}

func (e *Evaluator) emit(prog *check.Program) (src string, res Result, ok bool) {
	defer func() {
		if r := recover(); r != nil {
			src, res, ok = "", panicResult("emitter", r), false
		}
	}()
	if e.mistake != "" {
		return emit.Mistaken(prog, e.mistake), Result{}, true
	}
	return emit.Program(prog), Result{}, true
}

func panicResult(where string, r any) Result {
	stack := string(debug.Stack())
	return Result{Kind: CheckerPanic, Signature: fmt.Sprintf("%s panic: %v at %s", where, r, panicSite(stack)),
		Detail: fmt.Sprintf("%v\n%s", r, stack)}
}

// panicSite is the first frame of the stack inside the compiler that is not
// the panic machinery or this package.
func panicSite(stack string) string {
	for _, l := range strings.Split(stack, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "github.com/LituDev/blaise/internal/") && !strings.Contains(l, "/internal/fuzz.") {
			if i := strings.IndexByte(l, '('); i > 0 {
				l = l[:i]
			}
			return l
		}
	}
	return "?"
}

func firstDiag(d *diag.List) string {
	d.Sort()
	var b bytes.Buffer
	d.WriteText(&b)
	l, _, _ := strings.Cut(b.String(), "\n")
	return l
}

// build compiles prog in the directory name, checks its frames against the stack
// limits as blaise test does, and links it.
func (e *Evaluator) build(prog *check.Program, name string, flags []string, sanitized bool) (string, Result, bool) {
	src, res, ok := e.emit(prog)
	if !ok {
		return "", res, false
	}
	runtime := cmp.Or(e.runtime, emit.Runtime)
	if err := (Tree{"blaise.hpp": runtime, "prog.cpp": src}).Write(filepath.Join(e.Dir, name)); err != nil {
		return "", Result{Kind: Skipped, Detail: err.Error()}, false
	}
	cflags, libs := emit.ForeignFlags(prog, true)
	flags = slices.Concat(flags, cflags)
	var tune []string // not for the link
	if !sanitized {
		tune = e.tune
	}
	bin := filepath.Join(e.Dir, name, "prog")
	obj := bin + ".o"
	cxx := func(args ...string) (string, bool) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		b, err := exec.CommandContext(ctx, e.CXX, args...).CombinedOutput()
		return string(b), err == nil
	}
	compile := func(far ...string) (string, bool) {
		return cxx(slices.Concat(far, flags, tune, []string{emit.StackUsageFlag, "-c", bin + ".cpp", "-o", obj})...)
	}
	msg, ok := compile()
	if far := emit.FarFlags(obj); ok && far != nil {
		msg, ok = compile(far...)
	}
	if !ok {
		if why, much := emit.TooMuch(msg); much {
			return "", Result{Kind: Refused, Detail: why}, false
		}
		if starved(msg) {
			return "", Result{Kind: Skipped, Detail: msg}, false
		}
		return "", Result{Kind: CxxRejected, Signature: "cxx-rejected " + cxxError(msg), Detail: msg}, false
	}
	fr, err := emit.ReadFrames(bin+".su", prog)
	if err != nil {
		return "", Result{Kind: Skipped, Detail: err.Error()}, false
	}
	if over := emit.CheckStack(prog, fr, sanitized); len(over) > 0 {
		return "", Result{Kind: Refused, Detail: over[0]}, false
	}
	if msg, ok := cxx(slices.Concat(flags, []string{obj, "-o", bin}, libs)...); !ok {
		if starved(msg) {
			return "", Result{Kind: Skipped, Detail: msg}, false
		}
		return "", Result{Kind: CxxRejected, Signature: "cxx-rejected link " + cxxError(msg), Detail: msg}, false
	}
	return bin, Result{}, true
}

// starved reports a compiler that failed for want of the machine's
// resources, not over the program: no error of its own, a full disk, no
// memory, killed. A night on a full disk gave 187 of them as findings.
func starved(out string) bool {
	if !reError.MatchString(out) {
		return true // killed or timed out before it said anything
	}
	for _, s := range []string{"No space left on device", "Cannot allocate memory", "out of memory", "Killed", "signal terminated program", "Too many open files", "Disk quota exceeded"} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
}

var (
	reError   = regexp.MustCompile(`error: (.*)`)
	reNumbers = regexp.MustCompile(`0x[0-9a-fA-F]+|\b\d+\b`)
	// reQuoted is a name in a compiler message: 'req_' and 'calls_' in
	// "duplicate member" are one bug.
	reQuoted  = regexp.MustCompile(`'[^']*'`)
	reFrame   = regexp.MustCompile(`#\d+ 0x[0-9a-f]+ in (\S+)`)
	reSummary = regexp.MustCompile(`SUMMARY: \w+Sanitizer: (\S+)`)
	reUB      = regexp.MustCompile(`runtime error: (.*)`)
)

// cxxError is the first error of a C++ compiler's output, without the
// numbers that change from one program to the next.
func cxxError(out string) string {
	if m := reError.FindStringSubmatch(out); m != nil {
		return norm(m[1])
	}
	l, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return norm(l)
}

func norm(s string) string {
	s = reNumbers.ReplaceAllString(s, "N")
	s = reQuoted.ReplaceAllString(s, "'X'")
	if len(s) > 160 {
		s = s[:160]
	}
	return s
}

// run starts the test runner and classifies its end.
func (e *Evaluator) run(bin string, env ...string) Result {
	ctx, cancel := context.WithTimeout(context.Background(), e.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin)
	cmd.Dir = filepath.Dir(bin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// handle_abort makes ASan print the stack of an abort: the frame where a
	// runtime check of a proof failed is what tells two such bugs apart.
	asan := "abort_on_error=0:handle_abort=1:detect_leaks=0:symbolize=1"
	cmd.Env = append(os.Environ(), "ASAN_OPTIONS="+asan, "UBSAN_OPTIONS=print_stacktrace=1:halt_on_error=1")
	cmd.Env = append(cmd.Env, env...)
	err := cmd.Run()
	both := stdout.String() + stderr.String()
	res := Result{Stdout: stdout.String(), Detail: tail(both, 12000)}
	if ctx.Err() != nil {
		res.Kind = Timeout
		return res
	}
	errOut := stderr.String()
	switch {
	case strings.Contains(errOut, "blaise: internal check failed: "):
		msg := between(errOut, "blaise: internal check failed: ", "\n")
		if slices.Contains(specStops, msg) {
			res.Kind = Stopped
			return res
		}
		res.Kind = Trap
		res.Signature = "proof-trap " + msg + " in " + firstFrame(errOut)
	case strings.Contains(errOut, "Sanitizer") || strings.Contains(errOut, "runtime error: "):
		res.Kind = Sanitizer
		what := ""
		if m := reSummary.FindStringSubmatch(errOut); m != nil {
			what = m[1]
		} else if m := reUB.FindStringSubmatch(errOut); m != nil {
			what = norm(m[1])
		}
		res.Signature = "sanitizer " + what + " in " + firstFrame(errOut)
	case strings.Contains(errOut, "blaise: cannot start a thread") || strings.Contains(errOut, "raise it with ulimit -s"):
		res.Kind = Skipped
	case err == nil:
		res.Kind = Passed
	default:
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			res.Kind = Skipped
			res.Detail = err.Error()
			return res
		}
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			res.Kind = Crash
			res.Signature = "crash " + ws.Signal().String() + " in " + firstFrame(errOut)
			return res
		}
		res.Kind = Failed
	}
	return res
}

// firstFrame is the first frame of a sanitizer's stack that is in the
// generated program or the runtime, not in the sanitizer or the C library.
func firstFrame(s string) string {
	for _, m := range reFrame.FindAllStringSubmatch(s, -1) {
		f := m[1]
		if strings.HasPrefix(f, "__") || strings.HasPrefix(f, "_") && !strings.HasPrefix(f, "_Z") ||
			strings.Contains(f, "abort") || strings.Contains(f, "bz::trap") || f == "main" ||
			strings.HasPrefix(f, "std::") || strings.HasPrefix(f, "pthread") {
			continue
		}
		return f
	}
	return "?"
}

func between(s, from, to string) string {
	_, after, _ := strings.Cut(s, from)
	v, _, _ := strings.Cut(after, to)
	return v
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "...\n" + s[len(s)-n:]
}

// firstDiff is the first line where two outputs differ.
func firstDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			return norm(al[i]) + " / " + norm(bl[i])
		}
	}
	return "length"
}

// Cores is the default number of workers: every core but one, so that the
// solver processes and the machine keep up.
func Cores() int { return max(1, runtime.NumCPU()-1) }
