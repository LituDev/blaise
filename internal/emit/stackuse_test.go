package emit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

func loadTaskstack(t *testing.T) *check.Program { return loadRun(t, "taskstack") }

func loadRun(t *testing.T, name string) *check.Program {
	t.Helper()
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	var diags diag.List
	p := project.Load("../testdata/run/"+name, &diags)
	project.Check(p, &diags)
	prog := check.Check(p, s, &diags)
	if diags.Len() > 0 || prog == nil {
		t.Fatalf("%s: %d diagnostics", name, diags.Len())
	}
	return prog
}

func funcNamed(t *testing.T, prog *check.Program, name string) *check.Func {
	t.Helper()
	for _, m := range prog.Mods {
		for _, f := range m.Funcs {
			if f.Name == name {
				return f
			}
		}
	}
	t.Fatalf("no function %s", name)
	return nil
}

// The frames are read from what Clang writes (mangled, no column) and what
// GCC writes (demangled, with a column); the runtime's are left out.
func TestReadFrames(t *testing.T) {
	prog := loadTaskstack(t)
	su := strings.Join([]string{
		"g/taskstack.cpp:24:_ZN6m_jobs5f_runEN2bz4ChanIyLm1EEE\t1081824\tstatic",
		"g/taskstack.cpp:210:_ZN6m_jobsL7f_job11Eh\t180416\tstatic",
		"g/taskstack.cpp:30:7:m_jobs::f_all()\t96\tstatic",
		"g/taskstack.cpp:300:12:bool m_jobs::test_0()\t512\tstatic",
		"g/taskstack.cpp:400:int main()\t2048\tdynamic",
		"g/blaise.hpp:2477:_ZN2bz4task4recvIyLm1EEENS_3ResIyNS_10ChanError_EEENS_4ChanIT_XT0_EEEj\t400\tstatic",
		"g/taskstack.cpp:26:_ZZN6m_jobs5f_runEN2bz4ChanIyLm1EEEENK3$_0clEv\t64\tstatic",
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "p.su")
	if err := os.WriteFile(path, []byte(su), 0o644); err != nil {
		t.Fatal(err)
	}
	fr, err := emit.ReadFrames(path, prog)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int64{"run": 1081824, "job11": 180416, "all": 96, "job0": 0} {
		if got := fr.Func[funcNamed(t, prog, name)]; got != want {
			t.Errorf("%s: frame %d, want %d", name, got, want)
		}
	}
	if fr.Main != 2048 {
		t.Errorf("main: frame %d, want 2048", fr.Main)
	}
	var test int64
	for _, m := range prog.Mods {
		for _, tt := range m.Tests {
			test = fr.Test[tt]
		}
	}
	if test != 512 {
		t.Errorf("the test: frame %d, want 512", test)
	}
}

// The blocks of a parallel for, and what runs its parts, are functions in C++:
// their frames are part of the function that the loop is written in.
func TestLoopFrames(t *testing.T) {
	prog := loadRun(t, "parallel")
	su := strings.Join([]string{
		"g/p.cpp:561:_ZN7m_loops6f_stepEv\t1000\tstatic",
		"g/p.cpp:565:_ZZN7m_loops6f_stepEvENKUlvE_clEv\t144\tstatic",
		"g/p.cpp:571:_ZZZN7m_loops6f_stepEvENKUlvE_clEvENKUlnnnE_clEnnn\t64\tstatic",
		"g/p.cpp:681:_ZN7m_loops6f_lateEN2bz4SpanIjEEj\t2000\tstatic",
		"g/blaise.hpp:7558:_ZN2bz8parallelIN7m_loops4Odd_EZZNS1_6f_lateENS_4SpanIjEEjENKUlvE_clEvEUlnnnE_ZZNS1_6f_lateES4_jENKS5_clEvEUlRjE_EENSt3__18optionalIT_EEnnnT0_T1_\t240\tstatic",
		"g/blaise.hpp:7558:_ZN2bz8parallelINS_4UnitEZZN7m_loops7f_totalENS_5SliceIdEEjENKUlvE_clEvEUlnnnE_ZZNS2_7f_totalES4_jENKS5_clEvEUlRdE_EENSt3__18optionalIT_EEnnnT0_T1_\t176\tstatic",
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "p.su")
	if err := os.WriteFile(path, []byte(su), 0o644); err != nil {
		t.Fatal(err)
	}
	fr, err := emit.ReadFrames(path, prog)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int64{"step": 1000 + 144 + 64, "late": 2000 + 240, "total": 176} {
		if got := fr.Func[funcNamed(t, prog, name)]; got != want {
			t.Errorf("%s: frame %d, want %d", name, got, want)
		}
	}
	// A part has a thread of its own, and is held to stack_max there.
	late := funcNamed(t, prog, "late")
	fr.Func[late] = prog.Proj.Manifest.StackMax + 1
	if said := strings.Join(emit.CheckStack(prog, fr, false), "\n"); !strings.Contains(said, "a part of the parallel for in late uses") {
		t.Errorf("a part over stack_max is not refused: %q", said)
	}
}

// A light task is checked with the frames of its own version of what waits, and
// the largest loop moved out of each. The names are as Clang and GCC write them.
func TestLightFrames(t *testing.T) {
	prog, refused := asKind(t, "../testdata/run/taskstack", "light")
	if refused != "" {
		t.Fatal(refused)
	}
	su := strings.Join([]string{
		"g/taskstack.cpp:24:_ZN6m_jobs5f_runEN2bz4ChanIyLm1EEE\t100\tstatic",
		"g/taskstack.cpp:40:_ZN6m_jobsL11L_f_run_RunEPN2bz5light5FrameE\t2000000\tstatic",
		"g/taskstack.cpp:50:13:void m_jobs::L_f_run_Loop1(bz::Arr<unsigned char, 4>&)\t300\tstatic",
		"g/taskstack.cpp:60:_ZN6m_jobsL13L_f_run_Loop2ERi\t5000\tstatic",
	}, "\n") + "\n"
	path := filepath.Join(t.TempDir(), "p.su")
	put(t, path, []byte(su))
	fr, err := emit.ReadFrames(path, prog)
	if err != nil {
		t.Fatal(err)
	}
	if got := fr.Light[funcNamed(t, prog, "run")]; got != 2005000 {
		t.Errorf("run as a light task: frame %d, want 2005000", got)
	}
	over := emit.CheckStack(prog, fr, true)
	if len(over) != 1 || !strings.Contains(over[0], "the light task run uses 2005000 bytes") {
		t.Fatalf("got %q", over)
	}
}

// A task whose jobs the compiler inlined side by side (as it did before
// emit.BigFrame) is reported, with the path; with each job in a frame of
// its own it fits.
func TestCheckStack(t *testing.T) {
	prog := loadTaskstack(t)
	fr := &emit.Frames{Func: map[*check.Func]int64{}, Test: map[*check.Test]int64{}}
	fr.Func[funcNamed(t, prog, "run")] = 2163648
	fr.Func[funcNamed(t, prog, "job10")] = 180416
	over := emit.CheckStack(prog, fr, true)
	if len(over) != 1 || !strings.Contains(over[0], "the task run uses 2344064 bytes") || !strings.Contains(over[0], "run 2163648 -> all 0 -> job10 180416") {
		t.Fatalf("got %q", over)
	}
	fr.Func[funcNamed(t, prog, "run")] = 200
	fr.Func[funcNamed(t, prog, "all")] = 300
	if over := emit.CheckStack(prog, fr, true); len(over) != 0 {
		t.Fatalf("got %q", over)
	}
	// Optimised, the limit is stack_max itself.
	if over := emit.CheckStack(prog, fr, false); len(over) != 0 {
		t.Fatalf("got %q", over)
	}
	fr.Func[funcNamed(t, prog, "all")] = 30000
	if over := emit.CheckStack(prog, fr, false); len(over) != 1 || !strings.Contains(over[0], "more than 200000 (stack_max 200000)") {
		t.Fatalf("got %q", over)
	}
}
