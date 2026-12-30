package fuzz

import (
	"math/big"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/lexer"
	"github.com/LituDev/blaise/internal/token"
)

func readSeed(t *testing.T, dir string) Tree {
	t.Helper()
	tr, err := ReadTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestMutateOnce(t *testing.T) {
	tr := readSeed(t, "../../examples/tlv")
	file := "src/wire/tlv.blz"
	src := tr[file]
	if src == "" {
		t.Fatalf("%s is missing from the seed", file)
	}
	run := func() []string {
		r := rand.New(rand.NewPCG(7, 7))
		var out []string
		for range 200 {
			got, ed, ok := mutateOnce(r, file, src, allKinds)
			if !ok {
				t.Fatal("no mutation applied")
			}
			if got == src {
				t.Fatalf("%s left the text as it was", ed)
			}
			if ed.File != file || ed.Line < 1 {
				t.Fatalf("bad edit %+v", ed)
			}
			out = append(out, ed.String())
		}
		return out
	}
	a, b := run(), run()
	if strings.Join(a, "\n") != strings.Join(b, "\n") {
		t.Fatal("the same random seed gave different mutations")
	}
}

func TestSwarmKeepsToItsKinds(t *testing.T) {
	tr := readSeed(t, "../../examples/tlv")
	file := "src/wire/tlv.blz"
	src := tr[file]
	r := rand.New(rand.NewPCG(3, 3))
	sw := swarm(1 << mIdent)
	for range 100 {
		_, ed, ok := mutateOnce(r, file, src, sw)
		if !ok {
			t.Fatal("no variable operand to replace in the seed")
		}
		if _, isInt := new(big.Int).SetString(ed.To, 10); !isInt {
			t.Fatalf("%s: a variable became %q, not an integer", ed, ed.To)
		}
		if _, wasInt := new(big.Int).SetString(ed.From, 0); wasInt {
			t.Fatalf("%s: a literal was replaced, not a variable", ed)
		}
	}
	for range 100 {
		if s := newSwarm(r); s == 0 || s&^allKinds != 0 {
			t.Fatalf("newSwarm gave %b", s)
		}
	}
}

func TestOperandOf(t *testing.T) {
	var d diag.List
	toks := lexer.Lex("a.blz", "x = a + b.len + f(c) - d[0] + e\ng += h\n", &d)
	got := map[string]bool{}
	for i, tk := range toks {
		if tk.Kind == token.Ident && operandOf(toks, i) {
			got[tk.Text] = true
		}
	}
	for _, name := range []string{"a", "e", "h"} {
		if !got[name] {
			t.Errorf("%s is a plain operand", name)
		}
	}
	for _, name := range []string{"x", "b", "len", "f", "c", "d", "g"} {
		if got[name] {
			t.Errorf("%s is not a plain operand", name)
		}
	}
}

func TestNewIntStaysAnInteger(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 500 {
		v := newInt(r, "0x1F")
		if v == "" || strings.HasPrefix(v, "-") {
			t.Fatalf("newInt gave %q", v)
		}
	}
}

func TestItemUnitsPairTheSurface(t *testing.T) {
	tr := readSeed(t, "../testdata/unproven/ranges")
	var wide unit
	for _, u := range itemUnits(tr) {
		for f, ls := range u {
			if f == "src/r.blz" && strings.Contains(strings.Split(tr[f], "\n")[ls[0]], "fn wide") {
				wide = u
			}
		}
	}
	if wide == nil || len(wide["src/r.api.blz"]) == 0 {
		t.Fatalf("the unit of wide does not take its surface line: %v", wide)
	}
	after := remove(tr, []unit{wide})
	for _, f := range []string{"src/r.blz", "src/r.api.blz"} {
		if strings.Contains(after[f], "wide") {
			t.Errorf("%s still names wide:\n%s", f, after[f])
		}
	}
	if !strings.Contains(after["src/r.blz"], "fn count") {
		t.Error("removing wide removed count too")
	}
}

func TestFirstFrame(t *testing.T) {
	asan := `==1==ERROR: AddressSanitizer: stack-buffer-overflow on address 0x16
    #0 0x100 in __asan_memcpy+0x1 (libclang_rt.asan_osx_dynamic.dylib:arm64e+0x1)
    #1 0x101 in bz::trap(char const*) blaise.hpp:139
    #2 0x102 in m::decode(bz::Bytes<64ul> const&) prog.cpp:80
    #3 0x103 in main prog.cpp:200
SUMMARY: AddressSanitizer: stack-buffer-overflow prog.cpp:80 in m::decode`
	if got := firstFrame(asan); got != "m::decode(bz::Bytes<64ul>" {
		t.Errorf("firstFrame = %q", got)
	}
	if m := reSummary.FindStringSubmatch(asan); m == nil || m[1] != "stack-buffer-overflow" {
		t.Errorf("summary = %v", m)
	}
	if got := cxxError("prog.cpp:260:41: error: integer literal 12 is too large\n1 error generated."); got != "integer literal N is too large" {
		t.Errorf("cxxError = %q", got)
	}
	if a, b := cxxError("x.cpp:1:2: error: duplicate member 'req_'"), cxxError("x.cpp:9:9: error: duplicate member 'calls_'"); a != b {
		t.Errorf("two duplicate members give two signatures: %q, %q", a, b)
	}
}

// TestEval builds and runs a seed, then a broken mutant of it. It needs
// the solver and a C++ compiler with the sanitizers.
func TestEval(t *testing.T) {
	if testing.Short() {
		t.Skip("builds C++")
	}
	if _, err := exec.LookPath(check.SolverPath()); err != nil {
		t.Skip("no solver")
	}
	cxx := os.Getenv("CXX")
	ev, err := NewEvaluator(t.TempDir(), cxx, 20*time.Second, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ev.Close()
	tr := readSeed(t, "../../examples/hello")
	if res := ev.Eval(tr); res.Kind != Passed {
		t.Fatalf("the seed gives %s: %s", res.Kind, res.Detail)
	}
	files := tr.Mutable()
	broken := tr.clone()
	broken[files[0]] += "\nfn {\n"
	if res := ev.Eval(broken); res.Kind != Refused {
		t.Fatalf("a mutant that does not parse gives %s", res.Kind)
	}

	stats, err := Run(Options{Seeds: []string{"../../examples/hello"}, Out: t.TempDir(), Jobs: 2, Max: 6, Timeout: 20 * time.Second, CXX: cxx, Rand: 3}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Tried != 6 {
		t.Errorf("tried %d programs, want 6", stats.Tried)
	}
	for _, fd := range stats.Findings {
		t.Errorf("finding on hello: %s\n%s", fd.Signature, fd.Detail)
	}
}

// A mutant that looks for a device where there is none is no fault of the compiler.
func TestNoDevice(t *testing.T) {
	segv := Result{Kind: Sanitizer, Signature: "sanitizer SEGV in f_has_room"}
	if !noDevice(segv, "x = bz::mmio_load<std::uint32_t>(at);") {
		t.Error("a register that is not there is a finding")
	}
	if noDevice(segv, "x = y[3];") {
		t.Error("a bad address without a device is none")
	}
	if noDevice(Result{Kind: Sanitizer, Signature: "sanitizer heap-buffer-overflow in f"}, "bz::mmio_load<") {
		t.Error("an overflow beside a device is none")
	}
}

// A compiler that fails for want of disk or memory is not a finding; one
// that rejects the program is.
func TestStarved(t *testing.T) {
	for out, want := range map[string]bool{
		"prog.cpp:3:1: error: expected ';' after expression":                                     false,
		"clang++: error: clang frontend command failed due to signal (use -v to see invocation)": false,
		"": true,
		"/usr/bin/ld: final link failed: No space left on device\nerror: ld returned 1":       true,
		"c++: fatal error: Killed signal terminated program cc1plus\ncompilation terminated.": true,
		"cc1plus: out of memory allocating 65536 bytes\nerror: x":                             true,
	} {
		if got := starved(out); got != want {
			t.Errorf("starved(%q) = %v, want %v", out, got, want)
		}
	}
}

// An evaluator replaces its solver after solverLife programs and still
// checks with the new one.
func TestSolverRecycled(t *testing.T) {
	ev, err := NewEvaluator(t.TempDir(), "", time.Second, false)
	if err != nil {
		t.Skip(err)
	}
	defer ev.Close()
	first := ev.solver
	for i := 0; i < solverLife; i++ {
		ev.fresh()
	}
	if ev.solver == first || ev.checked != 0 {
		t.Fatalf("solver not replaced after %d programs", solverLife)
	}
	if _, err := ev.solver.Check(nil, nil, "(= 1 1)", check.LinearSteps); err != nil {
		t.Fatal(err)
	}
}

// What the solver does not take is a fault of the checker, whatever the program. A
// solver that ended says nothing of it, and the next program has another.
func TestSolverFault(t *testing.T) {
	prog := program("", "fn main(sys: System) -> Exit {\n  return if least(1, b: 2) == 1 { Exit.Success } else { Exit.Failure }\n}\n\nfn least(a: U32, b: U32) -> U32\n  ensures result <= b\n{\n  return min(a, b)\n}")
	for does, want := range map[string]Kind{"echo '(assert what)'": CheckerFault, "exit": Skipped} {
		z3 := filepath.Join(t.TempDir(), "z3")
		script := "#!/bin/sh\nwhile IFS= read -r l; do\n  case $l in\n    '(check-sat)') " + does + " ;;\n    *) printf '%s\\n' \"$l\" ;;\n  esac\ndone | " + check.SolverPath() + " \"$@\"\n"
		if err := os.WriteFile(z3, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Run(string(want), func(t *testing.T) {
			t.Setenv("BLAISE_Z3", z3)
			ev, err := NewEvaluator(t.TempDir(), "", time.Second, false)
			if err != nil {
				t.Skip(err)
			}
			defer ev.Close()
			first := ev.solver
			if _, _, res := ev.diagnose(prog); res.Kind != want {
				t.Errorf("got %q (%s), want %q", res.Kind, res.Detail, want)
			}
			if ev.fresh(); (ev.solver != first) != (want == Skipped) {
				t.Error("a solver that ended is replaced, and no other")
			}
		})
	}
}
