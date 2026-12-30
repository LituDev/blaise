package emit_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

// A library with os = "none" (spec 14.2) needs nothing but the hooks its
// header names and the four memory functions, runs nothing before its first
// call, and works when a C program drives it.
func TestBare(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	for _, tool := range []string{cxx, "cc", "nm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no compiler: %v", err)
		}
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	dir := "../../examples/uart"
	var diags diag.List
	p := project.Load(dir, &diags)
	project.Check(p, &diags)
	prog := check.Check(p, s, &diags)
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		t.Fatalf("diagnostics:\n%s", b.String())
	}
	out := t.TempDir()
	for name, text := range map[string]string{"blaise.hpp": emit.Runtime, "uart.cpp": emit.Program(prog), "uart.h": emit.CHeader(prog)} {
		if err := os.WriteFile(filepath.Join(out, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) string {
		t.Helper()
		b, err := exec.Command(name, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, b)
		}
		return string(b)
	}
	obj, bin := filepath.Join(out, "uart.o"), filepath.Join(out, "use")
	flags := append(append([]string{}, emit.ReleaseFlags...), emit.BareFlags(runtime.GOOS, runtime.GOARCH)...)
	run(cxx, append(flags, "-Werror", "-c", filepath.Join(out, "uart.cpp"), "-o", obj)...)

	may := map[string]bool{"blaise_trap": true, "blaise_realloc": true, "blaise_free": true,
		"memcpy": true, "memmove": true, "memset": true, "memcmp": true, "bzero": true}
	for _, line := range strings.Split(run("nm", "-u", obj), "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		name := f[len(f)-1]
		if runtime.GOOS == "darwin" {
			name = strings.TrimPrefix(name, "_")
		}
		if !may[name] {
			t.Errorf("the object needs %s, which a kernel does not have", name)
		}
	}
	if _, err := exec.LookPath("objdump"); err == nil {
		heads := run("objdump", "-h", obj)
		for _, sec := range []string{".init_array", ".ctors", "__mod_init_func"} {
			if strings.Contains(heads, sec) {
				t.Errorf("the object has code to run before the first call, in %s", sec)
			}
		}
	}
	// Linked by the C compiler, with no C++ library to be found.
	run("cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I", out, filepath.Join(dir, "use.c"), obj, "-o", bin)
	if got := run(bin); got != "ok\n" {
		t.Errorf("use.c printed %q", got)
	}
}
