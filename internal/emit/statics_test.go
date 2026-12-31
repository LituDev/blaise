package emit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/project"
)

// TestFarFlags: a program is told to be compiled again when its memory is out of
// reach, links then and runs; and what no flag helps is said in words.
func TestFarFlags(t *testing.T) {
	cxx := Compiler()
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skip("no C++ compiler")
	}
	dir := t.TempDir()
	src, obj, bin := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a.o"), filepath.Join(dir, "a")
	write := func(s string) {
		if err := os.WriteFile(src, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) (string, error) {
		out, err := exec.Command(name, args...).CombinedOutput()
		return string(out), err
	}
	for _, big := range []bool{false, true} {
		size := "1000"
		if big {
			size = "5000000000"
		}
		write("char* more() { static thread_local char t[100000]{*new char}; return t; }\nstatic char xs[" + size + "];\nint after = 0;\nint main(int n, char**) { xs[sizeof(xs) - n] = 1; return xs[sizeof(xs) - 1] - 1 + after + (more() == nullptr); }\n")
		if out, err := run(cxx, "-O1", "-c", src, "-o", obj); err != nil {
			t.Fatal(out)
		}
		far := FarFlags(obj)
		if want := big && runtime.GOOS == "linux" && runtime.GOARCH == "amd64"; (far != nil) != want {
			t.Fatalf("%s bytes: %q", size, far)
		}
		if far == nil {
			continue
		}
		if out, err := run(cxx, append(far, "-O1", "-c", src, "-o", obj)...); err != nil {
			t.Fatal(out)
		}
		if out, err := run(cxx, obj, "-o", bin); err != nil {
			t.Fatal(out)
		}
		if out, err := run(bin); err != nil {
			t.Fatal(out, err)
		}
	}
	e := &emitter{}
	e.statics([]string{"a", "b"})
	write("namespace bz { constexpr unsigned long long statics_max = 100; }\nstatic char a[60], b[60];\n" + e.b.String())
	out, err := run(cxx, "-std=c++20", "-c", src, "-o", obj)
	if _, much := TooMuch(out); err == nil || !much {
		t.Errorf("too much memory gives %v\n%s", err, out)
	}
}

// TestCommittedStack: a program that takes its memory at the start writes no more
// of the first thread's stack than there is, whatever its tasks may use.
func TestCommittedStack(t *testing.T) {
	for most, want := range map[int64]string{262144: "commit_stack(262144)", MainStack: "commit_stack(7340032)"} {
		e := &emitter{prog: &check.Program{Proj: &project.Project{Manifest: &project.Manifest{StackMax: most, Commit: "startup"}}}}
		if e.commitAll(); !strings.Contains(e.b.String(), want) {
			t.Errorf("stack_max %d gives %q, not %s", most, e.b.String(), want)
		}
	}
}
