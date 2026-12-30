package emit_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

// What a program is said to need for its light tasks is about what the compiler
// makes of them, and a group that main makes sizes the memory of its function: as
// many tasks as it holds run at once, and not one more.
func TestLightSizes(t *testing.T) {
	const src = `fn keeps(gate: Chan[U32, max 1], ends: Chan[U32, max 8]) {
  let more: Array[U32, 300] = filled(7)
  let n = gate.recv(within: 30000) else |e| code(e)
  ends.send(more[n % 300] / 7, within: 30000) else { ends.close() }
}

fn code(e: ChanError) -> U32 {
  return if e == Closed { 1 } else { 1000000 }
}

fn calls(gate: Chan[U32, max 1], ends: Chan[U32, max 8]) {
  keeps(gate, ends: ends)
}

fn main(sys: System) -> Exit {
  let gate: Chan[U32, max 1] = chan() else |e| return refused(sys.stderr, e)
  let ends: Chan[U32, max 8] = chan() else |e| return refused(sys.stderr, e)
  var g: Tasks[max 3000] = tasks()
  var full: U32 = 0
  for _ in 0..3005 {
    go light calls(gate, ends: ends) in g else |e| {
      if e == Full && full < 1000 { full = full + 1 }
    }
  }
  gate.close()
  var sum: U32 = 0
  for _ in 0..3000 {
    let n = ends.recv(within: 30000) else |e| code(e)
    sum = (sum + n % 10) % 100000
  }
  g.join(within: 30000) else |e| return refused(sys.stderr, e)
  sys.stdout.write_line(describe(full))
  sys.stdout.write_line(describe(sum))
  return Exit.Success
}

fn refused(to: Out, e: TaskError) -> Exit {
  to.write_line(describe(e))
  return Exit.Failure
}
`
	prog := program(t, src, "light_max = 5000\n")
	said := emit.LightSizes(prog)
	m := regexp.MustCompile(`^// light tasks: at most (\d+) bytes; the largest is main\.calls, (\d+) bytes each, 3000 at once, of which 1208 for more: Array\[U32, 300\] in keeps\n$`).FindStringSubmatch(said)
	if m == nil {
		t.Fatalf("it says %q", said)
	}
	total, _ := strconv.Atoi(m[1])
	each, _ := strconv.Atoi(m[2])
	if total != 3000*each {
		t.Errorf("3000 of %d bytes are not %d", each, total)
	}

	out := emit.Program(prog)
	root := regexp.MustCompile(`light::go_in<([^,]+), (\d+), 3000, ([^(]*)>\(`).FindStringSubmatch(out)
	if root == nil || root[2] != "3000" {
		t.Fatalf("the memory of the tasks is not as large as their group: %q", root)
	}
	out += fmt.Sprintf("\nstatic_assert(sizeof(bz::light::Root<%s, %s>) * 10 <= %d * 11 && %d * 10 <= sizeof(bz::light::Root<%[1]s, %[2]s>) * 11, \"wrong size\");\n", root[1], root[3], each, each)
	if got := runProgram(t, out); got != "5\n3000\n" {
		t.Error(got)
	}
}

// A frame holds the address of what an inout parameter names, whatever its size: only
// the variable itself makes a task with a U64 larger than one with a U8.
func TestLightSizesInout(t *testing.T) {
	each := func(typ string) int {
		said := emit.LightSizes(program(t, `fn waits(n: inout `+typ+`, gate: Chan[U8, max 1]) {
  n = gate.recv(within: 1000) else |e| code(e)
}

fn code(e: ChanError) -> U8 {
  return if e == Closed { 1 } else { 2 }
}

fn starts(gate: Chan[U8, max 1]) {
  var n: `+typ+` = 0
  waits(n, gate: gate)
  if n == 9 { gate.close() }
}

fn main(sys: System) -> Exit {
  let gate: Chan[U8, max 1] = chan() else |e| return refused(sys.stderr, e)
  var g: Tasks[max 1] = tasks()
  go light starts(gate) in g else { gate.close() }
  g.join(within: 5000) else |e| return refused(sys.stderr, e)
  return Exit.Success
}

fn refused(to: Out, e: TaskError) -> Exit {
  to.write_line(describe(e))
  return Exit.Failure
}
`, ""))
		m := regexp.MustCompile(`main\.starts, (\d+) bytes each`).FindStringSubmatch(said)
		if m == nil {
			t.Fatalf("it says %q", said)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if small, large := each("U8"), each("U64"); large-small != 7 {
		t.Errorf("%d bytes with a U8 and %d with a U64", small, large)
	}
}

// runProgram builds the C++ in src and gives what it prints, with env.
func runProgram(t *testing.T, src string, env ...string) string {
	t.Helper()
	cxx := emit.Compiler()
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skip("no C++ compiler")
	}
	dir := t.TempDir()
	cpp, bin := filepath.Join(dir, "a.cpp"), filepath.Join(dir, "a")
	for name, text := range map[string]string{"a.cpp": src, "blaise.hpp": emit.Runtime} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if b, err := exec.Command(cxx, "-std=c++20", "-O1", "-pthread", cpp, "-o", bin).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), env...)
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return string(b)
}

// program checks a program of one file. It is built and run by runProgram.
func program(t *testing.T, src, manifest string) *check.Program {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"src/main.blz": src, "project.toml": "name = \"made\"\nkind = \"bin\"\nstack_max = 262144\n" + manifest,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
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
		diags.WriteText(os.Stderr)
		t.Fatal("refused")
	}
	return prog
}

// A light task that sleeps holds no worker: fifty sleep at the same time on one, and
// none wakes early.
func TestLightSleeps(t *testing.T) {
	const src = `use std.time

fn naps(clock: Clock, ends: Chan[Bool, max 50]) {
  let from = clock.millis()
  time.sleep(clock, ms: 100)
  time.sleep(clock, ms: 0)
  time.sleep(clock, ms: 200)
  let to = clock.millis()
  ends.send(to >= from && to - from >= 300, within: 30000) else { ends.close() }
}

fn main(sys: System) -> Exit {
  let from = sys.clock.millis()
  let good = run(sys.clock) else |e| {
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
  let to = sys.clock.millis()
  sys.stdout.write_line(describe(good))
  sys.stdout.write_line(describe(to >= from && to - from < 5000))
  return Exit.Success
}

fn run(clock: Clock) -> U32 or TaskError {
  let ends: Chan[Bool, max 50] = chan()?
  var g: Tasks[max 50] = tasks()
  for _ in 0..50 {
    go light naps(clock, ends: ends) in g else { ends.close() }
  }
  g.join(within: 30000)?
  var good: U32 = 0
  while ends.take() is some(ok) {
    if ok && good < 50 { good = good + 1 }
  }
  return good
}
`
	out := emit.Program(program(t, src, ""))
	if got := runProgram(t, out, "BLAISE_WORKERS=1"); got != "50\ntrue\n" {
		t.Error(got)
	}
}

// When every thread of heavy tasks is held by calls that no one waits for any more, the
// program says so once, and a later call fails with Full.
func TestHeavyOverdue(t *testing.T) {
	const src = `fn hangs(silent: Chan[U8, max 1]) -> Bool {
  let _ = silent.recv(within: 60000) else |e| return e == Closed
  return true
}

fn main(sys: System) -> Exit {
  let n = run() else |e| {
    sys.stdout.write_line(describe(e))
    return Exit.Failure
  }
  sys.stdout.write_line(describe(n))
  return Exit.Success
}

fn run() -> U32 or TaskError {
  let silent: Chan[U8, max 1] = chan()?
  var full: U32 = 0
  for _ in 0..5 {
    let _ = heavy hangs(silent) within: 10 else |e| {
      if e == Full && full < 5 { full = full + 1 }
      continue
    }
  }
  silent.close()
  return full
}
`
	got := runProgram(t, emit.Program(program(t, src, "task_max = 2\n")))
	const want = "blaise: all 2 threads of heavy tasks (task_max) are held by calls whose deadline has passed: hangs\n3\n"
	if got != want {
		t.Errorf("got %q", got)
	}
}
