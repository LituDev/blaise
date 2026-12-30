package emit_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

// Each project is checked, emitted, compiled with the sanitizers and its
// test runner is run; every example and test must pass.
func TestRunProjects(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skipf("no C++ compiler: %v", err)
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	t.Setenv("BLAISE_CABI_SET", "a=b é") // read back by internal/testdata/run/cabi through getenv

	var dirs []string
	for _, pat := range []string{"../testdata/spec/*", "../../examples/*", "../../bench/ports/*", "../../bench/http/bare", "../testdata/run/*", "../testdata/proven/*", "../../std"} {
		m, _ := filepath.Glob(pat)
		for _, d := range m {
			if _, err := os.Stat(filepath.Join(d, "project.toml")); err == nil {
				dirs = append(dirs, d)
			}
		}
	}
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			// The games need SDL3, which CI does not install.
			if slices.Contains([]string{"drift", "ink", "skim"}, filepath.Base(dir)) && exec.Command("pkg-config", "--exists", "sdl3").Run() != nil {
				t.Skip("SDL3 not installed")
			}
			var diags diag.List
			p := project.Load(dir, &diags)
			project.Check(p, &diags)
			var prog *check.Program
			if diags.Len() == 0 {
				prog = check.Check(p, s, &diags)
			}
			if diags.Len() > 0 {
				var b bytes.Buffer
				diags.WriteText(&b)
				t.Fatalf("diagnostics:\n%s", b.String())
			}
			out := t.TempDir()
			if err := os.WriteFile(filepath.Join(out, "blaise.hpp"), []byte(emit.Runtime), 0o644); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(out, "prog.cpp")
			if err := os.WriteFile(src, []byte(emit.Program(prog)), 0o644); err != nil {
				t.Fatal(err)
			}
			bin := filepath.Join(out, "prog-test")
			cflags, libs := emit.ForeignFlags(prog, true)
			// build compiles, checks the stack as compiled, and links, as
			// blaise test and blaise build do.
			build := func(what string, flags, tune []string, sanitized bool) {
				t.Helper()
				obj := bin + ".o"
				args := append(append(append(append([]string{}, flags...), tune...), cflags...), emit.StackUsageFlag, "-c", src, "-o", obj)
				if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
					t.Fatalf("c++ (%s) failed: %v\n%s", what, err, b)
				}
				fr, err := emit.ReadFrames(bin+".su", prog)
				if err != nil {
					t.Fatal(err)
				}
				for _, o := range emit.CheckStack(prog, fr, sanitized) {
					t.Errorf("%s: %s", what, o)
				}
				args = append(append(append([]string{}, flags...), obj, "-o", bin), libs...)
				if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
					t.Fatalf("c++ link (%s) failed: %v\n%s", what, err, b)
				}
			}
			build("sanitized", append(append([]string{}, emit.Flags...), "-Werror", "-DBZ_TEST"), nil, true)
			b, err := exec.Command(bin).CombinedOutput()
			if err != nil {
				t.Fatalf("tests failed: %v\n%s", err, b)
			}
			// What has no test, a server or notes, is run by a test of its own.
			tested := slices.ContainsFunc(prog.Mods, func(m *check.Mod) bool { return len(m.Tests) > 0 })
			if said := map[bool]string{false: "no tests", true: " 0 failed"}[tested]; !strings.Contains(string(b), said) {
				t.Fatalf("unexpected runner output:\n%s", b)
			}
			if !trusted[filepath.Base(dir)] {
				return
			}
			// The release path, where proven accesses have no test, must
			// compile cleanly and behave the same.
			build("trusted release", append(append(append([]string{}, emit.ReleaseFlags...), emit.HostFlags...), "-Werror", emit.TrustProofs, "-DBZ_TEST"), emit.TuneFlags(cxx), false)
			if b, err := exec.Command(bin).CombinedOutput(); err != nil || !strings.Contains(string(b), " 0 failed") {
				t.Fatalf("tests (trusted release) failed: %v\n%s", err, b)
			}
		})
	}
}

// trusted names the projects also built as a release that trusts the
// checker's proofs: those that index and read bytes the most.
var trusted = map[string]bool{"features": true, "inputwire": true, "rtpunwrap": true, "rtp": true, "lz4": true, "qoi": true, "aes": true}

// buildMain checks, emits and compiles the project in dir as a program
// with the sanitizers, and returns the executable.
func buildMain(t *testing.T, dir string, extra ...string) string {
	t.Helper()
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skipf("no C++ compiler: %v", err)
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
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
	if err := os.WriteFile(filepath.Join(out, "blaise.hpp"), []byte(emit.Runtime), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(out, "prog.cpp")
	if err := os.WriteFile(src, []byte(emit.Program(prog)), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(out, "prog")
	cflags, libs := emit.ForeignFlags(prog, true)
	args := append(append(append([]string{}, emit.Flags...), extra...), "-Werror", src, "-o", bin)
	args = append(args, append(cflags, libs...)...)
	if b, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
		t.Fatalf("c++ failed: %v\n%s", err, b)
	}
	return bin
}

// The crunch example's main splits its sum between two tasks and checks the
// total itself.
func TestRunCrunch(t *testing.T) {
	bin := buildMain(t, "../../examples/crunch")
	out, err := exec.Command(bin).CombinedOutput()
	if err != nil || string(out) != "sums ok\n" {
		t.Fatalf("crunch: %v\n%s", err, out)
	}
}

// stdio calls every function of std.os and std.net.udp in an empty directory.
func TestStdIO(t *testing.T) {
	bin := buildMain(t, "../testdata/net/stdio")
	cmd := exec.Command(bin)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	want := "missing: NotFound\nzero byte: HasNul\nagain: Exists\n3\nTooLong\n0\n4\n6\nrest: End\n" +
		"renamed: NotFound\nremoved: NotFound\n5\nInUse\nTimeout\nlogs ok\n"
	if err != nil || string(out) != want {
		t.Fatalf("stdio: %v\n%s\nwant\n%s", err, out, want)
	}
	if left, _ := os.ReadDir(cmd.Dir); len(left) != 0 {
		t.Errorf("%d files left", len(left))
	}
}

// system calls std.os, std.os.exec, std.net.dns, std.fmt and std.time against
// the real system, in an empty directory.
func TestStdSystem(t *testing.T) {
	bin := buildMain(t, "../testdata/net/system")
	cmd := exec.Command(bin)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	want := "Exists\nNotFound\n2\n8\n7\n127.0.0.1\n0.667\n0000beef\n   -42\nslept\nthis year\n"
	if err != nil || string(out) != want {
		t.Fatalf("system: %v\n%s\nwant\n%s", err, out, want)
	}
	if left, _ := os.ReadDir(cmd.Dir); len(left) != 0 {
		t.Errorf("%d files left", len(left))
	}
}

// formats reads lines with std.encoding.json, std.unicode.utf8, std.strconv and std.crypto.sha256;
// Go's library must take the same ones for JSON, with the same value.
func TestStdFormats(t *testing.T) {
	bin := buildMain(t, "../testdata/net/formats")
	seeds := []string{
		`{"a": [1, -2.5e+3, "x", true, false, null], "b": {}, "": [[], [{}]]}`,
		`["\u00e9\n\t\"\\\/", "\ud83d\ude00", "é😀", 0.1, 1e-7, 123456789012]`,
		` [ -0 , 0.0 , 1E400 , 5e-324 , 0.30000000000000004 ] `, `"\b\f\r"`, `[[[[[[[[]]]]]]]]`, `-`, ``,
	}
	const signs = "{}[],:\"\\ 0123456789.eE+-truefalsn\x01\x7f\xc3\xa9\xed\xa0"
	r := rand.New(rand.NewPCG(1, 2))
	lines := slices.Clone(seeds)
	for len(lines) < 20000 {
		b := []byte(seeds[r.IntN(len(seeds))])
		for range r.IntN(4) {
			at, c := r.IntN(len(b)+1), signs[r.IntN(len(signs))]
			switch {
			case at == len(b) || r.IntN(3) == 0:
				b = slices.Insert(b, at, c)
			case r.IntN(2) == 0:
				b = slices.Delete(b, at, at+1)
			default:
				b[at] = c
			}
		}
		lines = append(lines, string(b))
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in.txt"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("formats: %v\n%s", err, out)
	}
	out, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(got) != len(lines) {
		t.Fatalf("%d lines, want %d", len(got), len(lines))
	}
	good := 0
	for i, line := range lines {
		sum, doc, _ := strings.Cut(got[i], " ")
		if want := fmt.Sprintf("%x", sha256.Sum256([]byte(line))); sum != want {
			t.Fatalf("sha256 of %q is %s, want %s", line, sum, want)
		}
		want, ok := goJSON(line)
		if ok == strings.HasPrefix(doc, "Json(") {
			t.Fatalf("%q gives %s; Go takes it: %v", line, doc, ok)
		}
		if !ok {
			continue
		}
		good++
		if again, ok := goJSON(doc); !ok || !reflect.DeepEqual(again, want) {
			t.Fatalf("%q gives %s", line, doc)
		}
	}
	if good < 2000 || good > 18000 {
		t.Errorf("%d of %d lines are JSON: too one-sided to say much", good, len(lines))
	}
}

// The unpack program takes and refuses the gzip files Go's library does, whole
// and damaged, and gives the same bytes. Go reads what it packs again.
func TestStdInflate(t *testing.T) {
	bin := buildMain(t, "../testdata/net/unpack")
	text, err := os.ReadFile("emit_test.go")
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(3, 4))
	var in []byte
	var files [][]byte
	for range 20000 {
		n := r.IntN(3000)
		at := r.IntN(len(text) - n)
		part := slices.Clone(text[at : at+n])
		if r.IntN(4) == 0 {
			few := 1 + r.IntN(256)
			for i := range part {
				part[i] = byte(r.IntN(few))
			}
		}
		var b bytes.Buffer
		w, err := gzip.NewWriterLevel(&b, r.IntN(12)-2) // -2 is Huffman codes alone
		if err != nil {
			t.Fatal(err)
		}
		if r.IntN(4) == 0 {
			w.Name, w.Comment, w.Extra = "name", "a comment", []byte{1, 2, 3}
		}
		if _, err := w.Write(part); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		f := b.Bytes()
		for range r.IntN(3) {
			// Not the flags: Go takes some that RFC 1952 reserves.
			if i := r.IntN(len(f)); i != 3 {
				f[i] ^= 1 << r.IntN(8)
			}
		}
		if r.IntN(8) == 0 {
			f = f[:len(f)-1-r.IntN(9)]
		}
		files = append(files, f)
		in = binary.LittleEndian.AppendUint32(in, uint32(len(f)))
		in = append(in, f...)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "in.bin"), in, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unpack: %v\n%s", err, out)
	}
	out, err := os.ReadFile(filepath.Join(dir, "out.bin"))
	if err != nil {
		t.Fatal(err)
	}
	good := 0
	for i, f := range files {
		var want []byte
		z, err := gzip.NewReader(bytes.NewReader(f))
		if err == nil {
			want, err = io.ReadAll(z)
		}
		if len(out) < 4 {
			t.Fatalf("the output ends at file %d", i)
		}
		n := int(binary.LittleEndian.Uint32(out))
		out = out[4:]
		if (n > 0) != (err == nil) {
			t.Fatalf("file %d, %x: gives %d; Go says %v", i, f, n, err)
		}
		if n > 0 {
			good++
			if !bytes.Equal(out[:n-1], want) {
				t.Fatalf("file %d, %x: other bytes than Go", i, f)
			}
			out = out[n-1:]
			size := binary.LittleEndian.Uint32(out)
			z, err := gzip.NewReader(bytes.NewReader(out[4 : 4+size]))
			if err != nil {
				t.Fatalf("file %d, packed again: %v", i, err)
			}
			if again, err := io.ReadAll(z); err != nil || !bytes.Equal(again, want) {
				t.Fatalf("file %d, packed again, gives other bytes: %v", i, err)
			}
			out = out[4+size:]
		}
	}
	if good < 5000 || good > 15000 {
		t.Errorf("%d of %d files are whole: too one-sided to say much", good, len(files))
	}
}

// goJSON is the value of line, by Go's library; false when it is not JSON,
// or has half a surrogate pair, which std.encoding.json refuses.
func goJSON(line string) (any, bool) {
	if !utf8.ValidString(line) || !json.Valid([]byte(line)) {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(line))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, false
	}
	whole := true
	var walk func(v any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case json.Number:
			f, err := strconv.ParseFloat(x.String(), 64)
			if err != nil {
				return "too large"
			}
			return f
		case string:
			whole = whole && !strings.Contains(x, "\uFFFD")
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		case map[string]any:
			for k := range x {
				whole = whole && !strings.Contains(k, "\uFFFD")
				x[k] = walk(x[k])
			}
		}
		return v
	}
	v = walk(v)
	return v, whole
}

// logscan reads a file a line at a time, and reports the lines it cannot
// read.
func TestRunLogscan(t *testing.T) {
	bin := buildMain(t, "../../examples/logscan")
	dir := t.TempDir()
	long := strings.Repeat("9", 5000)
	log := "200 10\r\n404 5\n" + // a CRLF line and a plain one
		"oops\n" + // malformed
		"\xff\xfe 1\n" + // not UTF-8: skipped
		long + "\n" + // longer than 4096: skipped
		"\n" + // an empty line is malformed
		"503 7" // a last line without a line ending
	if err := os.WriteFile(filepath.Join(dir, "access.log"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func() (string, string, error) {
		cmd := exec.Command(bin)
		cmd.Dir = dir
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
	stdout, stderr, err := run()
	// ok, client, server, malformed, bytes; the unreadable lines fail main.
	if want := "1\n1\n1\n2\n22\n"; stdout != want {
		t.Errorf("stdout %q, want %q", stdout, want)
	}
	if err == nil || !strings.Contains(stderr, "Invalid\nTooLong\n") {
		t.Errorf("want a failure after Invalid and TooLong, got %v:\n%s", err, stderr)
	}
	if err := os.Remove(filepath.Join(dir, "access.log")); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = run()
	if err == nil || stdout != "0\n0\n0\n0\n0\n" || !strings.Contains(stderr, "NotFound\n") {
		t.Errorf("a missing file: %v, stdout %q, stderr:\n%s", err, stdout, stderr)
	}
}

// udpcount takes three datagrams of at most 8 bytes; longer ones are
// counted apart. The test cannot tell when the socket is bound, so each tick
// sends a datagram too long to count and then "ab", until the program
// exits: whichever datagrams are lost before the bind, it takes three "ab"
// (6 bytes) and sees at least two long ones in between.
func TestRunUDPCount(t *testing.T) {
	bin := buildMain(t, "../../examples/udpcount")
	cmd := exec.Command(bin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	conn, err := net.Dial("udp", "127.0.0.1:47123")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("udpcount failed: %v\n%s%s", err, stdout.String(), stderr.String())
			}
			lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
			if len(lines) != 3 || lines[0] != "3" || lines[1] != "6" || lines[2] == "0" || lines[2] == "1" {
				t.Errorf("stdout %q: want 3 packets, 6 bytes and at least 2 too long", stdout.String())
			}
			return
		case <-deadline:
			_ = cmd.Process.Kill()
			t.Fatal("udpcount did not finish")
		case <-tick.C:
			// Errors are ignored: nothing may be listening yet.
			_, _ = conn.Write([]byte("too long!"))
			_, _ = conn.Write([]byte("ab"))
		}
	}
}

// TestTrusted: a release build trusts the proofs of a program whose
// contracts claim no ensures, and not of one that does.
// A library is built to an object file and a C header; use.c, compiled as
// C against the header, calls every function and returns 0 (spec 14.1).
func TestCAPI(t *testing.T) {
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	for _, tool := range []string{cxx, "cc"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no compiler: %v", err)
		}
	}
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	dir := "../testdata/run/capi"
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
	files := map[string]string{"blaise.hpp": emit.Runtime, "capi.cpp": emit.Program(prog), "capi.h": emit.CHeader(prog)}
	for _, want := range []string{
		"stock.longer: the length of xs and xs_len would share the C name xs_len",
		"shop_stock.bump: the C name of shop_stock.bump, capi_shop_stock_bump, is that of shop.stock.bump",
		"shop_stock.odd: the C name of what fails with OddError, capi_shop_stock_OddError, is that of shop_stock.OddError",
	} {
		if !strings.Contains(files["capi.h"], want) {
			t.Errorf("the header does not leave out a function with %q", want)
		}
	}
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(out, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name string, args ...string) {
		t.Helper()
		if b, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v: %v\n%s", name, args, err, b)
		}
	}
	obj, use, bin := filepath.Join(out, "capi.o"), filepath.Join(out, "use.o"), filepath.Join(out, "use")
	run(cxx, append(append([]string{}, emit.Flags...), "-c", filepath.Join(out, "capi.cpp"), "-o", obj)...)
	run("cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I", out, "-c", filepath.Join(dir, "use.c"), "-o", use)
	run(cxx, "-fsanitize=address,undefined", use, obj, "-o", bin)
	if b, err := exec.Command(bin).CombinedOutput(); err != nil {
		t.Fatalf("use.c failed at the line of its exit status: %v\n%s", err, b)
	}
}

func TestTrusted(t *testing.T) {
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	load := func(dir string) *check.Program {
		var diags diag.List
		p := project.Load(dir, &diags)
		project.Check(p, &diags)
		prog := check.Check(p, s, &diags)
		if diags.Len() > 0 {
			var b bytes.Buffer
			diags.WriteText(&b)
			t.Fatalf("%s: diagnostics:\n%s", dir, b.String())
		}
		return prog
	}
	if ok, why := emit.Trusted(load("../testdata/run/callback")); !ok {
		t.Errorf("callback: not trusted (%s), but its contract has no ensures", why)
	}
	// liar's clauses use old(), .len, min, max, abs, Bool and arithmetic:
	// every one is tested.
	if ok, why := emit.Trusted(load("../testdata/contract/liar")); !ok {
		t.Errorf("liar: not trusted (%s), but every clause is tested", why)
	}
	dir := t.TempDir()
	for _, f := range []string{"project.toml", "src/series.blz", "src/series.api.blz", "imports/calc.contract"} {
		b, err := os.ReadFile(filepath.Join("../testdata/run/callback", f))
		if err != nil {
			t.Fatal(err)
		}
		if f == "imports/calc.contract" {
			b = bytes.Replace(b, []byte("($n, $keep)\"\n    nothrow from annotation\n"), []byte("($n, $keep)\"\n    nothrow from annotation\n    ensures result <= n from docs\n"), 1)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A clause the wrapper tests after the call keeps the program trusted.
	if ok, why := emit.Trusted(load(dir)); !ok {
		t.Errorf("with a tested ensures on count: not trusted (%s)", why)
	}
	// One it cannot test (a call to a program function) does not.
	b, err := os.ReadFile(filepath.Join(dir, "imports/calc.contract"))
	if err != nil {
		t.Fatal(err)
	}
	b = bytes.Replace(b, []byte("ensures result <= n from docs"), []byte("ensures result <= squares(n) from docs"), 1)
	if err := os.WriteFile(filepath.Join(dir, "imports/calc.contract"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, why := emit.Trusted(load(dir)); ok || !strings.HasSuffix(why, ".count") {
		t.Errorf("with an untested ensures on count: trusted %v (%q), want false naming count", ok, why)
	}
}

// When C calls a function it was given is what the contract says, or the program
// stops: what the function touches was checked by that.
func TestCallbackWhen(t *testing.T) {
	bin := buildMain(t, "../testdata/contract/caller")
	for what, want := range map[string]string{
		"fine":   "",
		"now":    "late.Now was called after the call it was given to had returned",
		"silent": "late.Later was called outside any call into its library",
		"thread": "late.Later was called outside any call into its library, or on another thread",
		"crowd":  "late.Beside was called on two threads at once",
		"range":  "late.Later received an argument outside its declared range",
	} {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command(bin, what)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if (err == nil) != (want == "") || !strings.Contains(stderr.String(), want) {
			t.Errorf("%s: %v, stderr %q; want %q", what, err, stderr.String(), want)
		}
		if what == "fine" && stdout.String() != "3\n" {
			t.Errorf("stdout %q, want 3", stdout.String())
		}
	}
}

// A foreign contract's ensures is tested after each call: the honest
// function returns, the one whose code breaks its clause stops the program
// with the clause in the message.
func TestForeignEnsuresChecked(t *testing.T) {
	bin := buildMain(t, "../testdata/contract/liar")
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("liar ran to the end:\n%s", stdout.String())
	}
	if got := stdout.String(); got != "5\n" {
		t.Errorf("stdout %q, want the honest result only", got)
	}
	if !strings.Contains(stderr.String(), "calc.half broke its contract: ensures result * 2 <= n + 1") {
		t.Errorf("stderr does not name the broken clause:\n%s", stderr.String())
	}
}
