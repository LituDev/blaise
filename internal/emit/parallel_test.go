package emit_test

import (
	"bytes"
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
	"github.com/LituDev/blaise/internal/emit"
)

// The kinds of build that the parts of a parallel for are tried in. A part is
// held back for a time that a seed decides, so that parts end in rare orders.
var partBuilds = []struct {
	name  string
	flags []string
}{
	{"asan", emit.Flags},
	{"tsan", []string{"-std=c++20", "-g", "-O1", "-fno-omit-frame-pointer", emit.NoFiniteLoops, "-fsanitize=thread"}},
	{"release", append(append([]string{}, emit.ReleaseFlags...), emit.HostFlags...)},
}

// buildParts compiles prog, or its tests, with this text of the runtime. It gives
// the command that runs it.
func buildParts(t *testing.T, prog *check.Program, header string, tests bool, flags []string) []string {
	t.Helper()
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skipf("no C++ compiler: %v", err)
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "blaise.hpp"), []byte(header))
	put(t, filepath.Join(dir, "prog.cpp"), []byte(emit.Program(prog)))
	bin := filepath.Join(dir, "prog")
	args := append(append([]string{}, flags...), "-Werror", "-DBZ_PART_DELAY")
	if tests {
		args = append(args, "-DBZ_TEST")
	}
	if b, err := exec.Command(cxx, append(args, filepath.Join(dir, "prog.cpp"), "-o", bin)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if slices.Contains(flags, "-fsanitize=thread") {
		return append(slices.Clone(fixedAddresses()), bin)
	}
	return []string{bin}
}

// runParts gives all that a program writes, and whether it ended well. One that
// the thread sanitizer could not start says nothing of the runtime.
func runParts(t *testing.T, line []string, threads, seed int, most time.Duration) (string, bool) {
	t.Helper()
	cmd := exec.Command(line[0], line[1:]...)
	cmd.Env = append(os.Environ(), fmt.Sprintf("BLAISE_WORKERS=%d", threads), fmt.Sprintf("BLAISE_PART_DELAY=%d", seed))
	var b bytes.Buffer
	cmd.Stdout, cmd.Stderr = &b, &b
	if err := cmd.Start(); err != nil {
		return err.Error(), false
	}
	stop := time.AfterFunc(most, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !stop.Stop() {
		return b.String() + "\nkilled: it did not end", false
	}
	if _, why, not := strings.Cut(b.String(), "FATAL: ThreadSanitizer"); not {
		why, _, _ = strings.Cut(why, "\n")
		t.Fatalf("FATAL: ThreadSanitizer%s", why)
	}
	return b.String(), err == nil
}

// What a parallel for gives is the same, to the byte, with 1, 2 and 8 threads,
// in whatever order its parts end.
func TestPartsOnThreads(t *testing.T) {
	for _, p := range []struct {
		name  string
		tests bool
	}{{"parts", false}, {"parts", true}, {"parallel", true}} {
		prog := loadRun(t, p.name)
		for _, b := range partBuilds {
			t.Run(fmt.Sprintf("%s-%t-%s", p.name, p.tests, b.name), func(t *testing.T) {
				t.Parallel()
				bin := buildParts(t, prog, emit.Runtime, p.tests, b.flags)
				want, ok := runParts(t, bin, 1, 0, time.Minute)
				if !ok {
					t.Fatalf("on one thread:\n%s", want)
				}
				for _, threads := range []int{2, 8} {
					for seed := 1; seed <= 6; seed++ {
						if got, ok := runParts(t, bin, threads, seed, time.Minute); !ok || got != want {
							t.Fatalf("%d threads, seed %d: ended well: %t, and not the same: %s", threads, seed, ok, differs(want, got))
						}
					}
				}
			})
		}
	}
}

// differs is the first line that is not the same in the two.
func differs(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range w {
		if i >= len(g) || w[i] != g[i] {
			return fmt.Sprintf("line %d, %q, is %.60q; %.200s", i+1, w[i], strings.Join(g[min(i, len(g)):min(i+1, len(g))], ""), sign(got))
		}
	}
	return sign(got)
}

// sign is firstSign, or the summary of the thread sanitizer.
func sign(out string) string {
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "SUMMARY: ") {
			return l[:min(len(l), 160)]
		}
	}
	l := firstSign(out)
	return l[:min(len(l), 160)]
}

// partMistakes are mistakes that can be made in what runs the parts, as a change
// to the text of the runtime.
var partMistakes = []struct{ name, right, wrong string }{
	{"the turn is not awaited", "if (wait && !s.full) {", "if (wait) return std::addressof(s.v);\n    if (wait && !s.full) {"},
	{"one place too few", "std::array<Slot, Ahead> slots_;", "std::array<Slot, Ahead - 1> slots_;"},
	{"a part is worked on twice", "if (next.compare_exchange_weak(n, n + 1)) return Did::One;", "if (n % 7 == 5) { next = n + 1; return Did::One; }\n      if (next.compare_exchange_weak(n, n + 1)) return Did::One;"},
	{"a part is never worked on", "    on(n);\n    in_part = false;", "    if (second || n % 7 != 5) on(n);\n    in_part = false;"},
	{"the first failure in time", "if (fault_ && failed_ < n) return;", "if (fault_) return;"},
	{"no wait for the parts that others have", "all.left.wait(g, [&p] { return p.inside == 0; });", ""},
	{"a part runs before there is room", "if (n - h >= most) return", "if (n - h >= most + 1) return"},
	{"a part counts its depth from its thread", "what_(what), before_(what) { what = to; }", "what_(what), before_(what) { (void)to; }"},
	{"a value is said to be there too soon", "s.full.store(true);", "s.full.store(true, std::memory_order_relaxed);"},
	{"who sleeps is not woken for its turn", "if (!asleep_ || n != o_.had) return;", "return;"},
}

// Each mistake is caught by the same comparison, in one of the builds.
func TestPartMistakes(t *testing.T) {
	prog := loadRun(t, "parts")
	for _, m := range partMistakes {
		t.Run(m.name, func(t *testing.T) {
			t.Parallel()
			if n := strings.Count(emit.Runtime, m.right); n != 1 {
				t.Fatalf("the runtime has %q %d times", m.right, n)
			}
			header := strings.Replace(emit.Runtime, m.right, m.wrong, 1)
			for _, b := range partBuilds {
				bin := buildParts(t, prog, header, false, append(append([]string{}, b.flags...), "-Wno-unused-variable", "-Wno-unused-parameter", "-Wno-unused-lambda-capture"))
				want, ok := runParts(t, bin, 1, 0, 20*time.Second)
				if !ok {
					t.Fatalf("on one thread:\n%s", want)
				}
				for seed := 1; seed <= 6; seed++ {
					if got, ok := runParts(t, bin, 8, seed, 10*time.Second); !ok || got != want {
						t.Logf("%s, seed %d: %s", b.name, seed, differs(want, got))
						return
					}
				}
			}
			t.Error("not caught")
		})
	}
}

// A program without a parallel for asks for no thread, and says nothing of one.
func TestNoPartsNoThreads(t *testing.T) {
	const asks = "BZ_PARALLEL"
	if src := emit.Program(loadRun(t, "taskstack")); strings.Contains(src, asks) || strings.Contains(src, "bz::parallel") {
		t.Error("a program without parallel for has code for it")
	}
	if src := emit.Program(loadRun(t, "parts")); !strings.Contains(src, "#define "+asks) {
		t.Error("a program with parallel for has no threads for it")
	}
	// What the runtime has for it is all behind that name.
	var left strings.Builder
	depth := 0 // of what is behind the name
	for l := range strings.Lines(emit.Runtime) {
		word := strings.TrimSpace(l)
		switch {
		case depth > 0 && strings.HasPrefix(word, "#if"), word == "#ifdef "+asks:
			depth++
		case depth > 0 && strings.HasPrefix(word, "#endif"):
			depth--
		case depth == 0:
			left.WriteString(l)
		}
	}
	for _, word := range []string{"namespace parts", "loops()", "summon", "in_part = "} {
		if !strings.Contains(emit.Runtime, word) || strings.Contains(left.String(), word) {
			t.Errorf("%q of the runtime is not behind %s", word, asks)
		}
	}
}

// buildPartSched compiles testdata/partsched.cpp, the loops and the light tasks
// on the same workers, against this text of the runtime.
func buildPartSched(t *testing.T, header string, flags ...string) string {
	t.Helper()
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	if _, err := exec.LookPath(cxx); err != nil {
		t.Skipf("no C++ compiler: %v", err)
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "blaise.hpp"), []byte(header))
	bin := filepath.Join(dir, "partsched")
	args := append([]string{"-std=c++20", "-O1", "-g", "-pthread", "-I", dir}, flags...)
	if b, err := exec.Command(cxx, append(args, "testdata/partsched.cpp", "-o", bin)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return bin
}

var partOrders = []string{
	"a task before the next part", "a task in the queue of a held worker", "a task queued before one helps",
	"offered before the last look", "back after there was no room", "a loop in a light task", "a deadline behind parts",
	"no loop after its end", "in a held queue with a spare", "relieved in a part", "no spare for a loop",
}

// Each order of a loop and a light task that a rule is about is forced.
func TestForcedPartOrders(t *testing.T) {
	for name, flags := range map[string][]string{"plain": {"-Wall", "-Werror"}, "address": {"-w", "-fsanitize=address,undefined"}, "thread": {"-w", "-fsanitize=thread"}, "spares": {"-w", "-fsanitize=thread", "-DBZ_HELD=0"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			line := []string{buildPartSched(t, emit.Runtime, flags...)}
			if name == "thread" || name == "spares" {
				line = append(slices.Clone(fixedAddresses()), line...)
			}
			for _, o := range partOrders {
				if name == "spares" {
					break // the orders say themselves who is relieved
				}
				for _, workers := range []int{2, 4, 8} {
					if out, ok := runParts(t, append(slices.Clone(line), "forced", o), workers, 0, 30*time.Second); !ok {
						t.Errorf("%s, %d workers: %s", o, workers, out)
					}
				}
			}
			for seed := 1; seed <= 4; seed++ {
				for _, workers := range []int{1, 2, 8} {
					if out, ok := runParts(t, append(slices.Clone(line), "stress", fmt.Sprint(seed)), workers, 0, time.Minute); !ok {
						t.Errorf("stress, seed %d, %d workers: %s", seed, workers, out)
					}
				}
			}
		})
	}
}

// What the workers do for loops, with one rule broken: a forced order shows each.
func TestBrokenPartRules(t *testing.T) {
	for _, b := range []struct{ name, right, wrong string }{
		{"a worker that stays until no part is left", "if (!task && did == Parts::Did::One) continue;", "if (did == Parts::Did::One) continue;"},
		{"a worker that is not told of a task", "if (loops().helping.load() != 0) loops().called.store(true);", ""},
		{"a worker that takes a part before a task", "if (queued()) h = find(w);", ""},
		{"a worker that sleeps with no look at the loops", "if (loops().wanted.load() != 0) return true;", ""},
		{"no worker asked back once there is room", "if (const unsigned n = order_.back(); n != 0) light::ask(*this, n);", ""},
		{"a worker that leaves for a task and is not wanted back", "    ++p.wanted;\n    all.wanted.fetch_add(1);", ""},
		{"a thread in reserve that counts as idle", "    s.spare = &w;\n    s.spares.fetch_add(1);", "    s.spare = &w;\n    s.idle.fetch_add(1);"},
		{"a relieved worker that goes on with the loop", "w.relieved.load() || !w.empty()", "!w.empty()"},
		{"a watcher that starts threads for parts", "longest != nullptr && queued()", "longest != nullptr"},
		{"a loop that ends before its helpers left", "all.left.wait(g, [&p] { return p.inside == 0; });", ""},
	} {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			if n := strings.Count(emit.Runtime, b.right); n != 1 {
				t.Fatalf("the runtime has %q %d times", b.right, n)
			}
			bin := buildPartSched(t, strings.Replace(emit.Runtime, b.right, b.wrong, 1), "-w", "-fsanitize=address")
			for _, o := range partOrders {
				if out, ok := runParts(t, []string{bin, "forced", o}, 2, 0, 15*time.Second); !ok {
					t.Logf("shown by %q: %s", o, sign(out))
					return
				}
			}
			t.Error("no forced order shows it")
		})
	}
}

// As many values may wait as fit in 4 KiB, with 8 bytes for each beside it: 256
// at most, and 32 of those that are large.
func TestPartsAhead(t *testing.T) {
	src := emit.Program(loadRun(t, "parts"))
	for fn, want := range map[string]int{
		"f_digest(": 256, // a U64: 16 bytes
		"f_change(": 240, // a U32, or an error with one: 17
		"f_hits(":   32,  // a list of 16 records
	} {
		at := 0 // where it is defined
		for _, m := range regexp.MustCompile(`(?m)^\S.*\b`+regexp.QuoteMeta(fn)+`.*\{$`).FindAllStringIndex(src, -1) {
			at = m[0]
		}
		_, after, _ := strings.Cut(src[at:], "bz::parallel<")
		if got, _, _ := strings.Cut(after, "("); !strings.HasSuffix(got, fmt.Sprintf(", %d>", want)) {
			t.Errorf("%s: bz::parallel<%s, want %d places", fn, got, want)
		}
	}
}
