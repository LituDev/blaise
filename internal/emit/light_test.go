package emit_test

import (
	"bytes"
	"crypto/sha256"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

var netRE = regexp.MustCompile(`\bNet\b`)

var goKindRE = regexp.MustCompile(`\bgo (light|heavy) `)

// asKind copies the project in dir with each of its tasks started as kind, and
// checks it. It gives what the checker says instead when it refuses it.
func asKind(t *testing.T, dir, kind string) (prog *check.Program, refused string) {
	t.Helper()
	to := filepath.Join(t.TempDir(), filepath.Base(dir))
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			if d.Name() == "generated" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(filepath.Ext(path), ".blz") {
			b = goKindRE.ReplaceAll(b, []byte("go "+kind+" "))
		}
		return os.WriteFile(filepath.Join(to, rel), b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	var diags diag.List
	p := project.Load(to, &diags)
	project.Check(p, &diags)
	p.MayBlock = true
	if diags.Len() == 0 {
		prog = check.Check(p, s, &diags)
	}
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		return nil, b.String()
	}
	return prog, ""
}

// buildTests compiles the tests of the C++ in src, as blaise test does.
func buildTests(t *testing.T, prog *check.Program, src string, flags ...string) (bin string, err error) {
	t.Helper()
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skipf("no C++ compiler: %v", err)
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "blaise.hpp"), []byte(emit.Runtime))
	cpp := filepath.Join(dir, "prog.cpp")
	put(t, cpp, []byte(src))
	bin = filepath.Join(dir, "prog-test")
	cflags, libs := emit.ForeignFlags(prog, true)
	if len(flags) == 0 {
		flags = emit.Flags
	}
	args := append(append(append([]string{}, flags...), "-Werror", "-DBZ_TEST"), cflags...)
	args = append(args, emit.StackUsageFlag, "-c", cpp, "-o", bin+".o")
	if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, b)
	}
	fr, err := emit.ReadFrames(bin+".su", prog)
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range emit.CheckStack(prog, fr, len(flags) == len(emit.Flags)) {
		t.Error(o)
	}
	args = append(append(append([]string{}, flags...), bin+".o", "-o", bin), libs...)
	if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, b)
	}
	return bin, nil
}

// runTests runs a test program with so many workers, for so long at most.
func runTests(bin string, workers int, most time.Duration) (out string, ok bool) {
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), fmt.Sprintf("BLAISE_WORKERS=%d", workers))
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Start(); err != nil {
		return err.Error(), false
	}
	stop := time.AfterFunc(most, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !stop.Stop() {
		return b.String() + fmt.Sprintf("\nkilled after %s", most), false
	}
	return b.String(), err == nil && strings.Contains(b.String(), " 0 failed")
}

// taskProjects are the fixtures and examples that start tasks of either kind.
func taskProjects(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, pat := range []string{"../testdata/run/*", "../testdata/spec/*", "../testdata/proven/*", "../../examples/*", "../../bench/ports/*"} {
		dirs, _ := filepath.Glob(pat)
		for _, dir := range dirs {
			starts, net := false, false
			_ = filepath.WalkDir(filepath.Join(dir, "src"), func(path string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					b, _ := os.ReadFile(path)
					starts, net = starts || goKindRE.Match(b), net || netRE.Match(b)
				}
				return nil
			})
			// A heavy task uses no sockets, and the groups of ink hold more tasks than
			// there can be threads.
			if starts && !net && filepath.Base(dir) != "ink" {
				out = append(out, dir)
			}
		}
	}
	if len(out) < 5 {
		t.Fatalf("only %v start tasks", out)
	}
	return out
}

// Every fixture and example with tasks runs with all of them light, and with
// all of them heavy, and must say the same.
func TestLightAndHeavy(t *testing.T) {
	for _, dir := range taskProjects(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			said := map[string]string{}
			for _, kind := range []string{"heavy", "light"} {
				prog, refused := asKind(t, dir, kind)
				if refused != "" {
					t.Fatalf("as %s tasks: %s", kind, refused)
				}
				bin, err := buildTests(t, prog, emit.Program(prog))
				if err != nil {
					t.Fatalf("as %s tasks: %v", kind, err)
				}
				for _, workers := range []int{1, 2, 8} {
					out, ok := runTests(bin, workers, 2*time.Minute)
					if !ok && !strings.Contains(out, "no tests") {
						t.Fatalf("as %s tasks, %d workers:\n%s", kind, workers, out)
					}
					if said[kind] != "" && said[kind] != out {
						t.Fatalf("as %s tasks, %d workers:\n%s\nand before:\n%s", kind, workers, out, said[kind])
					}
					said[kind] = out
					if kind == "heavy" {
						break // it has no workers
					}
				}
			}
			if said["light"] != said["heavy"] {
				t.Fatalf("light:\n%s\nheavy:\n%s", said["light"], said["heavy"])
			}
		})
	}
}

// Each mistake that can be made in the light version of a function is caught
// by the tests of internal/testdata/run/light: a report, a wrong answer or no answer.
func TestSeededMistakes(t *testing.T) {
	prog, refused := asKind(t, "../testdata/run/light", "light")
	if refused != "" {
		t.Fatal(refused)
	}
	right := emit.Program(prog)
	for _, mistake := range emit.Mistakes {
		src := emit.Mistaken(prog, mistake)
		if src == right {
			t.Errorf("%s changes nothing", mistake)
			continue
		}
		t.Run(mistake, func(t *testing.T) {
			t.Parallel()
			bin, err := buildTests(t, prog, src)
			if err != nil {
				t.Fatal(err) // it is to be caught when it runs
			}
			for _, workers := range []int{1, 8} {
				out, ok := runTests(bin, workers, 15*time.Second) // a loop may never end
				if ok {
					t.Errorf("not caught with %d workers:\n%s", workers, out)
				}
				t.Logf("%d workers: %s", workers, firstSign(out))
			}
		})
	}
}

// firstSign is the first line of out that says what is wrong.
func firstSign(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if slices.ContainsFunc([]string{"FAIL", "ERROR", "error", "light task", "killed", "blaise:"}, func(s string) bool { return strings.Contains(l, s) }) {
			return strings.TrimSpace(l)
		}
	}
	return strings.TrimSpace(out)
}

// The version for light tasks adds to a program and changes nothing else in
// it: with it taken away, the program is the one with heavy tasks.
func TestLightOnlyAdds(t *testing.T) {
	for _, dir := range taskProjects(t) {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			onlyAdds(t, dir)
		})
	}
}

func onlyAdds(t *testing.T, dir string) {
	{
		light, refused := asKind(t, dir, "light")
		heavy, more := asKind(t, dir, "heavy")
		if refused+more != "" {
			t.Fatal(refused + more)
		}
		want := functions(emit.Program(heavy))
		got := functions(emit.Program(light))
		for name, body := range want {
			if name == "" {
				continue
			}
			if goCall.MatchString(body) {
				continue // it starts a task
			}
			if got[name] != body {
				t.Errorf("%s: %s is not the same:\n%s\nand with heavy tasks:\n%s", dir, name, got[name], body)
			}
		}
	}
}

var goCall = regexp.MustCompile(`bz::task::go\(`)

// functions splits generated C++ into what stands at its left margin.
func functions(src string) map[string]string {
	out := map[string]string{}
	name := ""
	for _, l := range strings.Split(src, "\n") {
		switch {
		case strings.HasPrefix(l, "namespace "), strings.HasPrefix(l, "#"):
			name = "" // the same line stands before many functions
			continue
		case l != "" && l[0] != ' ' && l[0] != '}':
			name = l
		}
		out[name] += l + "\n"
	}
	return out
}

var updateSums = flag.Bool("update", false, "rewrite testdata/ordinary.sum")

// A scalar that is given a new value before it is read again is not kept: the
// assignment names it, and does not need it.
func TestReassignedIsNotKept(t *testing.T) {
	prog, refused := asKind(t, "../testdata/run/light", "light")
	if refused != "" {
		t.Fatal(refused)
	}
	src := emit.Program(prog)
	_, frame, ok := strings.Cut(src, "struct L_f_lender_of : bz::light::Frame {")
	frame, _, _ = strings.Cut(frame, "explicit ")
	if !ok || !strings.Contains(frame, " n_") {
		t.Fatalf("no frame of lender_of with n in it:\n%s", frame)
	}
	if strings.Contains(frame, " last_") {
		t.Errorf("last is in the frame:\n%s", frame)
	}
}

// The C++ of ordinary functions is what it was before there were light tasks,
// byte for byte: the sums were made with the compiler of that day. A change to
// the emitter that means to change them says so with -update.
func TestOrdinaryOutput(t *testing.T) {
	const file = "testdata/ordinary.sum"
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var now strings.Builder
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		want, name, _ := strings.Cut(l, "  ")
		prog, refused := asKind(t, "../testdata/"+name, "heavy")
		if refused != "" {
			t.Fatalf("%s: %s", name, refused)
		}
		got := fmt.Sprintf("%x", sha256.Sum256([]byte(emit.Program(prog))))
		fmt.Fprintf(&now, "%s  %s\n", got, name)
		if got != want && !*updateSums {
			t.Errorf("%s: the C++ is not what it was", name)
		}
	}
	if *updateSums {
		put(t, file, []byte(now.String()))
	}
}
