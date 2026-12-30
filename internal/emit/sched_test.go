package emit_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/emit"
)

// schedBuilds holds one for each build of sched.cpp under way: a sanitized one takes
// g++ half a gigabyte, and a machine with many cores would start all at once.
var schedBuilds = make(chan struct{}, 6)

// buildSched compiles testdata/sched.cpp against the given runtime.
func buildSched(t *testing.T, header string, flags ...string) string {
	t.Helper()
	if testing.Short() || runtime.GOOS == "windows" {
		t.Skip("builds C++")
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "blaise.hpp"), []byte(header))
	cxx := os.Getenv("CXX")
	if cxx == "" {
		cxx = "c++"
	}
	args := append([]string{"-std=c++20", "-g", "-O1", "-pthread", "-I" + dir}, flags...)
	bin := filepath.Join(dir, "sched")
	schedBuilds <- struct{}{}
	defer func() { <-schedBuilds }()
	if out, err := exec.Command(cxx, append(args, "testdata/sched.cpp", "-o", bin)...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

// fixedAddresses is what runs a program without address space randomization on
// Linux, where g++'s ThreadSanitizer does not start with as much of it as newer
// kernels have.
var fixedAddresses = sync.OnceValue(func() []string {
	if runtime.GOOS != "linux" || exec.Command("setarch", "-R", "true").Run() != nil {
		return nil
	}
	return []string{"setarch", "-R"}
})

func runSched(bin string, workers int, most time.Duration, args ...string) (string, bool) {
	line := append(append([]string{}, fixedAddresses()...), append([]string{bin}, args...)...)
	cmd := exec.Command(line[0], line[1:]...)
	cmd.Env = append(os.Environ(), fmt.Sprintf("BLAISE_WORKERS=%d", workers))
	timer := time.AfterFunc(most, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	start := time.Now()
	out, err := cmd.CombinedOutput()
	if err != nil && time.Since(start) >= most {
		return fmt.Sprintf("killed after %s\n%s", most, out), false
	}
	// The program ends at once, and a sanitizer may have no say in how.
	said := strings.Contains(string(out), "ThreadSanitizer") || strings.Contains(string(out), "ERROR: ")
	return string(out), err == nil && !said
}

func orders(t *testing.T, bin string) []string {
	t.Helper()
	out, ok := runSched(bin, 1, 30*time.Second, "list")
	if !ok {
		t.Fatal(out)
	}
	return strings.Split(strings.TrimSpace(out), "\n")
}

// Each order of two threads that a line of the scheduler's invariants is about
// is forced, and ends well.
func TestForcedOrders(t *testing.T) {
	for name, flags := range map[string][]string{"plain": {"-Wall", "-Werror"}, "address": brokenFlags, "thread": {"-w", "-fsanitize=thread"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin := buildSched(t, emit.Runtime, flags...)
			for _, o := range orders(t, bin) {
				for _, workers := range []int{1, 2, 4} {
					if out, ok := runSched(bin, workers, 30*time.Second, "forced", o); !ok {
						t.Errorf("%s, %d workers: %s", o, workers, out)
					}
				}
			}
		})
	}
}

// Thousands of tasks, with every point delayed at random. A seed that failed is
// likely to fail again.
func TestSchedulerStress(t *testing.T) {
	for name, flags := range map[string][]string{
		"thread": {"-fsanitize=thread"}, "address": {"-fsanitize=address,undefined"}, "release": {"-O2", "-DBZ_TRUST_PROOFS"},
		// A held worker is relieved after a millisecond, though others are free.
		"spares": {"-fsanitize=thread", "-DBZ_HELD=0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin := buildSched(t, emit.Runtime, flags...)
			for seed := 1; seed <= 4; seed++ {
				for _, workers := range []int{1, 2, 8} {
					if out, ok := runSched(bin, workers, time.Minute, "stress", fmt.Sprint(seed), "3"); !ok {
						t.Errorf("seed %d, %d workers: %s", seed, workers, out)
					}
				}
			}
		})
	}
}

// The scheduler with one of its rules broken: a forced order must show each, or all of
// those in by, for a rule that several kinds of wait share.
type brokenRule struct {
	name, old, with string
	by              []string
}

var broken = []brokenRule{
	{"a task woken before it was put aside is queued by no one", "  put(w, h);  // woken already, or it gives way\n", "", nil},
	{"a task woken before it was put aside is queued twice", "if (how(was) == How::On) return true;", "", nil},
	{"no second look with the lock held", "      close(t);\n      return;\n", "", nil},
	{"a thread that does not look once more before it sleeps", "if (s.wait.compare_exchange_strong(was, word(t.number, How::Parked))) {", "s.wait.store(word(t.number, How::Parked));\n  {", nil},
	{"a wake that asks for no number", "if (was >> 3U != t.number) return false;", "", nil},
	{"a wake that comes back from a source and is overwritten", "if (w.where != woken) w.where = bed;", "w.where = bed;", nil},
	{"a worker woken before it says where it sleeps", "BZ_POINT(\"nap\");", "BZ_POINT(\"nap\");\n  w.where = bed;", nil},
	{"a worker that sleeps and still counts as one that searches", "  stop_search(w);\n  {\n", "  w.searching = false;\n  {\n", nil},
	{"a worker woken where it does not sleep", "rouse(where - source)", "rouse(0)", nil},
	{"a task that gives way and is put aside", "task::word(h->wait.load() >> 3U, task::How::Done)", "task::word(h->wait.load() >> 3U, task::How::On)", nil},
	{"a task that never gives way at a channel", "  settle(h);\n  if (tired(f)) return false;\n  while (!op.look", "  settle(h);\n  while (!op.look", nil},
	{"a worker sleeps with no last look", "const bool more = anything();", "const bool more = false;", nil},
	{"a thief that does not notice", "if (!from.head.compare_exchange_strong(at, at + take)) continue;", "from.head.store(at + take);", nil},
	{"an owner that does not notice", "if (w.head.compare_exchange_strong(at, at + 1)) return h;", "w.head.store(at + 1);\n    return h;", nil},
	{"a waiter woken twice", "if (how(was) != How::On && how(was) != How::Parked) return false;", "", nil},
	{"a select that keeps what woke it", "  if (c->len > 0) wake_one_l(*c, items, wk);\n", "", nil},
	{"tasks abandoned after their end", "    if (len != 0) abandoned = true;\n    return len != 0;", "    abandoned = true;\n    return true;", []string{"ended before abandoned", "group ended before abandoned", "heavy: answered at the deadline"}},
	{"a second join that no one notices", "    if (!trust_proofs && (!used || gen != number || abandoned)) trap(\"a task is joined twice\");\n", "", []string{"joined twice"}},
	{"an abandoned slot never freed", "  if (s.left()) tasks().give(slot);\n", "  s.left();\n", nil},
	{"an abandoned group never given back", "  if (g.left()) pool<Group>().give(g);\n", "  g.left();\n", nil},
	{"a last task that wakes no one", "    if (closed) wake_all_l(*this, wk);\n", "", []string{"group left while joined"}},
	{"a group with no end to it", "  if (g.len == g.cap) return false;\n", "", nil},
	{"a task that leaves its group before its memory is given back", "    roots<R, N>().give(q->root);  // before the task's slot and its group's room\n", "", nil},
	{"a group's task that keeps its slot", "  s.abandoned = group != nullptr;", "  s.abandoned = false;", nil},
	{"a group that is not closed when it is joined", "    closed = true;\n    if (len == 0) used", "    if (len == 0) used", nil},
	{"a worker whose part of the shared queue gets smaller with each spare thread", "all / s.posts", "all / s.n", nil},
	{"a watcher that starts no other thread", "relieve(*longest);", "{}", nil},
	{"a relieved worker that stays", "    if (w.relieved.load(std::memory_order_relaxed)) {", "    if (false) {", nil},
	{"a relieved worker that keeps its queue", "  hand_on(w);\n  stop_search(w);", "  stop_search(w);", nil},
	{"a relieved worker that wakes no one", "  if (!kept || anything()) rouse(nullptr);", "  (void)kept;", nil},
	{"a relieved worker that still counts as one that searches", "  stop_search(w);  // it was woken, and", "  w.searching = false;  //", nil},
	{"a watcher that relieves with no thread to spare for it", "to->relieved.store(false);", "", nil},
	{"heavy: an answer that wakes no one", "  s.len = 0;\n  wake_all_l(s, wk);\n  return true;", "  s.len = 0;\n  return true;", nil},
	{"heavy: an answer for a caller that has gone on", "  if (s.abandoned) return false;\n  pool<Hand>().give(me);", "  pool<Hand>().give(me);", nil},
	{"heavy: a thread that comes free and wakes no one", "    while (lines[0].first != nullptr)\n      if (wake_l(*lines[0].first, wk)) return;\n", "", nil},
	{"heavy: a thread given to one and to who comes later", "      if (wake_l(*lines[0].first, wk)) return;", "      if (wake_l(*lines[0].first, wk)) break;", nil},
	{"heavy: a thread given to one whose deadline has passed", "      if (wake_l(*lines[0].first, wk)) return;", "      {\n        wake_l(*lines[0].first, wk);\n        return;\n      }", nil},
	{"heavy: a thread that was given and is asked for again", "    by = w.by;\n", "", nil},
	{"heavy: a light task that asks again for the thread it was given", "op.look(h->by)", "op.look(nullptr)", nil},
	{"heavy: a thread that is not kept", "  if (s.abandoned) return false;\n  pool<Hand>().give(me);", "  if (s.abandoned) return false;", nil},
	{"heavy: a call that keeps what it was given", "  fn.reset();", "  ", nil},
	{"a keeper that does not look again", "if (soonest() < t) continue;", "", nil},
	{"a keeper not told", "  signal(*s.keeper, s.keeper->where);\n", "", nil},
	{"a watcher that leaves the queue of a held worker", "if (was.held != 0) hand_on(w);", "", nil},
	{"a watcher that looks at no deadline", "if (soonest() + 1 < in_ms(task::clock::now())) deadlines(nullptr);", "", nil},
	{"a watcher that looks at no source", "e->left_alone();", "{}", nil},
	{"a watcher that is not told", "  s.rested.notify_one();\n", "", nil},
	{"one who empties a queue and does not notice who took from it", "if (n == 0 || w.head.compare_exchange_strong(at, at + n)) return;", "w.head.store(at + n);\n    return;", []string{"handed on and taken", "sent back and taken"}},
	{"much work that wakes no other", "< s.wake_after;", "< s.wake_after * 1000000;", nil},
	{"a worker that takes one task of the shared queue at a time", "const std::size_t most = std::min({all / s.posts, room, w.queue.size() / 2});", "const std::size_t most = 0;", nil},
	{"a busy worker that leaves the shared queue", "Head* h = batch(w);  // before what comes now", "Head* h = nullptr;", nil},
	{"a queue with no room for a batch", "(sched().waiting.load() == 0 || newer(w) < 48)", "true", nil},
	{"a group that is never full", "newer(w) < 48", "newer(w) < 64", nil},
	{"the oldest sent back", "const std::uint32_t kept = n - std::min({n, t - w.batched, 128U});", "const std::uint32_t kept = 0;", nil},
	{"a timer that is put back for no later deadline", "due > at) {", "due > at && false) {", []string{"waits again as the timer comes out"}},
	{"a timer that says too late that it is out", "      one.when.store(never);\n      BZ_POINT(\"out\");\n      const std::uint64_t number = one.number.load();\n      if (const std::uint64_t due = one.due.load(); due > at) {\n", "      const std::uint64_t number = one.number.load();\n      const std::uint64_t due = one.due.load();\n      BZ_POINT(\"out\");\n      one.when.store(never);\n      if (due > at) {\n", []string{"waits again as the timer comes out"}},
	{"a timer that takes an old deadline for that of a new wait", "      one.when.store(never);\n      BZ_POINT(\"out\");\n      const std::uint64_t number = one.number.load();\n      if (const std::uint64_t due = one.due.load(); due > at) {\n", "      one.when.store(never);\n      const std::uint64_t due = one.due.load();\n      BZ_POINT(\"out\");\n      const std::uint64_t number = one.number.load();\n      if (due > at) {\n", []string{"waits again as the timer comes out"}},
	{"a wait that looks at the wheel before it says its deadline", "  h->timer.due.store(due);\n  h->timer.number.store(t.number);\n  BZ_POINT(\"due\");\n  if (h->timer.when.load() <= due) return;\n", "  const bool there = h->timer.when.load() <= due;\n  BZ_POINT(\"due\");\n  h->timer.due.store(due);\n  h->timer.number.store(t.number);\n  if (there) return;\n", []string{"the timer comes out as it waits again"}},
	{"a wait that says its number before its deadline", "  h->timer.due.store(due);\n  h->timer.number.store(t.number);\n  BZ_POINT(\"due\");\n  if (h->timer.when.load() <= due) return;\n", "  h->timer.number.store(t.number);\n  BZ_POINT(\"due\");\n  h->timer.due.store(due);\n  if (h->timer.when.load() <= due) return;\n", []string{"the timer comes out as it waits again"}},
	{"a timer left for a later time", "if (h->timer.when.load() <= due) return;", "if (h->timer.when.load() != never) return;", []string{"a shorter wait after a long one"}},
}

// brokenFlags are those of TestBrokenRules. TestForcedOrders shows that the
// runtime as it is passes with them.
var brokenFlags = []string{"-w", "-fsanitize=address"}

func TestBrokenRules(t *testing.T) {
	for _, b := range broken {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			if strings.Count(emit.Runtime, b.old) != 1 {
				t.Fatalf("the runtime has %d times\n%s", strings.Count(emit.Runtime, b.old), b.old)
			}
			bin := buildSched(t, strings.Replace(emit.Runtime, b.old, b.with, 1), brokenFlags...)
			shown := func(o string) bool {
				for _, workers := range []int{1, 2} {
					if out, ok := runSched(bin, workers, 10*time.Second, "forced", o); !ok {
						t.Logf("%s: shown by %q: %s", b.name, o, strings.SplitN(strings.TrimSpace(out), "\n", 2)[0])
						return true
					}
				}
				return false
			}
			if b.by != nil {
				for _, o := range b.by {
					if !shown(o) {
						t.Errorf("%s: %q does not show it", b.name, o)
					}
				}
				return
			}
			for _, o := range orders(t, bin) {
				if strings.HasPrefix(b.name, "heavy: ") && !strings.HasPrefix(o, "heavy: ") {
					continue
				}
				if shown(o) {
					return
				}
			}
			t.Errorf("%s: no forced order shows it", b.name)
		})
	}
}
