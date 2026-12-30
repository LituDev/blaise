package emit_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/emit"
)

// buildSock compiles testdata/sock.cpp against the given runtime.
func buildSock(t *testing.T, header string, flags ...string) string {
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
	bin := filepath.Join(dir, "sock")
	args = append(args, "testdata/sock.cpp", "-o", bin)
	if slices.Contains(flags, sockTLS[0]) {
		found, err := exec.Command("pkg-config", "--cflags", "--libs", "openssl").Output()
		if err != nil {
			t.Fatalf("pkg-config openssl: %v", err)
		}
		args = append(args, strings.Fields(string(found))...)
	}
	if out, err := exec.Command(cxx, args...).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return bin
}

// sockTLS has the sockets speak TLS: testdata/sock.cpp then has other orders.
var sockTLS = []string{"-DBZ_TLS=1", "-DBZ_PKI=1"}

func runSock(bin string, workers int, args ...string) (string, bool) {
	line := append(append(append([]string{}, fixedAddresses()...), bin), args...)
	cmd := exec.Command(line[0], line[1:]...)
	// ThreadSanitizer would wait a second at the end, for races still to come. What it
	// is not to tell of, and why, is in sock.supp.
	cmd.Env = append(os.Environ(), fmt.Sprintf("BLAISE_WORKERS=%d", workers), "TSAN_OPTIONS=atexit_sleep_ms=0 suppressions=testdata/sock.supp")
	timer := time.AfterFunc(time.Minute, func() { _ = cmd.Process.Kill() })
	defer timer.Stop()
	out, err := cmd.CombinedOutput()
	// The program ends at once, and a sanitizer may have no say in how.
	said := strings.Contains(string(out), "ThreadSanitizer") || strings.Contains(string(out), "ERROR: ") || strings.Contains(string(out), "runtime error")
	return string(out), err == nil && !said
}

func sockOrders(t *testing.T, bin string) []string {
	t.Helper()
	out, ok := runSock(bin, 1, "list")
	if !ok {
		t.Fatal(out)
	}
	return strings.Split(strings.TrimSpace(out), "\n")
}

// Each race of docs/light-network.md is forced, and ends well; then clients come
// and go while every point is delayed at random. A seed that failed is likely to
// fail again.
func TestSockets(t *testing.T) {
	for name, flags := range map[string][]string{
		"plain":      {"-Wall", "-Wextra", "-Werror"},
		"poll":       {"-Wall", "-Wextra", "-Werror", "-DBZ_NET_POLL"},
		"address":    {"-w", "-fsanitize=address,undefined"},
		"thread":     {"-w", "-fsanitize=thread"},
		"tls":        append([]string{"-Wall", "-Wextra", "-Werror"}, sockTLS...),
		"tlspoll":    append([]string{"-Wall", "-Wextra", "-Werror", "-DBZ_NET_POLL"}, sockTLS...),
		"tlsaddress": append([]string{"-w", "-fsanitize=address,undefined"}, sockTLS...),
		"tlsthread":  append([]string{"-w", "-fsanitize=thread"}, sockTLS...),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bin := buildSock(t, emit.Runtime, flags...)
			for _, workers := range []int{1, 2, 4} {
				for _, o := range sockOrders(t, bin) {
					if out, ok := runSock(bin, workers, "forced", o); !ok {
						t.Errorf("%s, %d workers: %s", o, workers, out)
					}
				}
				// Few: a Mac keeps the port of each for a while.
				if out, ok := runSock(bin, workers, "stress", fmt.Sprint(workers), "10"); !ok {
					t.Errorf("stress, %d workers: %s", workers, out)
				}
			}
		})
	}
}

// Linux keeps a socket open while someone sleeps in poll with it.
func TestPollKeepsNoSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("shows on Linux only")
	}
	old := "  if (source_of(i).taken.load()) rouse(i % sources().n);\n#endif\n"
	if n := strings.Count(emit.Runtime, old); n != 1 {
		t.Fatalf("the runtime has %d times\n%s", n, old)
	}
	bin := buildSock(t, strings.Replace(emit.Runtime, old, "#endif\n", 1), "-w", "-DBZ_NET_POLL")
	for _, o := range []string{"a close while a worker sleeps with the socket", "a closed listener gives its port back"} {
		if out, ok := runSock(bin, 1, "forced", o); ok {
			t.Errorf("%s does not show it: %s", o, out)
		}
	}
}

// The sockets with one of their rules broken: the forced order must show it.
type brokenSock struct{ name, order, old, with string }

var brokenSocks = []brokenSock{
	{"an event during the call is wiped", "R1 the event comes during", "    if (got.did == Did::Nothing && (side.mark != Mark::Dry || sl.gen != op.gen)) continue;\n", "    side.mark = Mark::Dry;\n    if (got.did == Did::Nothing && sl.gen != op.gen) continue;\n"},
	{"no look at the mark before the ticket", "R1 the event comes after", "if (sl.gen != op.gen || told.mark != Mark::Dry) return Did::Again;", "if (sl.gen != op.gen) return Did::Again;"},
	{"the end is not kept", "R3", "if (was == Mark::Over)\n        side.mark", "if (false)\n        side.mark"},
	{"an event that asks for no generation", "R4", "if (sl.gen != static_cast<std::uint32_t>(e.tag >> 32U)) return false;", ""},
	{"no last try when the time is up", "R5 the time is up and", "    disarm(op);\n  }", "    disarm(op);\n    if (late) return Did::Nothing;\n  }"},
	{"no last try for a light task", "R5 the time is up and the wait", "if (!last && tired(f)) return false;", "if (last) return true;\n  if (tired(f)) return false;"},
	{"a close that wakes nobody", "R7", "  wake(up.data(), up.size());\n  if (!busy)", "  if (!busy)"},
	{"a close that does not wait for a call", "R8", "if (!busy) finish(id.slot);", "finish(id.slot);"},
	{"a close that leaves the generation", "R9", "    sl.expire();\n    sl.kind = Kind::Shut;\n", ""},
	{"no watcher", "R11", "asked.load(std::memory_order_relaxed) + 1000) ask(k);", "asked.load(std::memory_order_relaxed) + 1000000000) ask(k);"},
	{"Full forgets the connection that waits", "R12 no slot", "if (op.why == NetError_::Full_) side.mark = Mark::Try;", ""},
	{"a free slot told to nobody", "R12 no slot", "    if (who.w != nullptr) wake(who);\n    return;", "    return;"},
	{"a closed connection that does not give way", "R12 a closed", "if (at(j - 1).quiet && !at(j - 1).served) i = j - 1;", "{\n      }"},
	{"one that just ends is not waited for", "R12 one that", "    if (i == none && served) continue;\n", ""},
	{"what comes while another reads is forgotten", "a closed connection is read", "if (found != Spill::More && sl.in.mark != Mark::Try) return;", "if (found != Spill::More) return;"},
	{"a wake that one who only asks takes", "R15 one who only asks", "if (s.desk.roused && s.taken.load()) rouse(k);", ""},
	{"a select that takes its channel for what woke it", "S1", "h->n == 1 && !h->sockets &&", "h->n == 1 &&"},
	{"a select that leaves its ticket", "S1", "++i) disarm(r[i].op);", "++i) r[i].op.armed = false;"},
	{"a listener that is ready with no slot free", "S5", "if (Place(listener).i == none) return {.did = Did::Nothing, .why = NetError_::Full_};\n", ""},
	{"what is left after a pause is not told again", "more comes to a closed", "    enlist(i, sl, false);  // registering again tells of what is there\n", ""},
	{"a signal taken for the end of a connect", "a signal while", "    if (got < 0) return failed();  // a signal: SO_ERROR would say that all is well\n", ""},
	{"a connection closed at once", "what was written last", "  if (sl.conn) {\n    unsigned left", "  if (false) {\n    unsigned left"},
}

// The same with TLS.
var brokenTLS = []brokenSock{
	{"a read that looks at the socket only", "T1", "    BZ_POINT(\"call\");\n    Got got;", "    if (!op.out && sl.in.on && sl.in.mark == Mark::Dry) {\n      op.what = For::In;\n      op.pulls = sl.pulls;\n      return Did::Nothing;\n    }\n    Got got;"},
	{"no count of what a session got", "T2 another", "if (op.what == For::In && sl.pulls != op.pulls) return Did::Again;", ""},
	{"what is owed is sent by nobody", "T3 what a write left", "if (owed) send_owed(i);", "(void)owed;"},
	{"one who sends and does not look again", "T3 a write leaves more", "if (sl.owed && sl.out.mark != Mark::Dry) continue;\n      sl.sending", "if (!all && sl.out.mark != Mark::Dry) continue;\n      sl.sending"},
	{"who sent all and leaves no mark", "T4 the source", "  sl.out.may_find();\n", ""},
	{"who sent all and wakes nobody", "T4 a read", "if (sl.out.what == For::Out) x.up[1] = std::exchange(sl.out.who, {});", ""},
	{"a close that does not wait for who sends", "T5 a close while the source", "return in.busy || out.busy || users != 0;", "return in.busy || out.busy;"},
	{"a close that does not wait for a call", "T5 a close while a handshake", "if (!busy) finish(id.slot);", "finish(id.slot);"},
	{"a close that sends no more", "T7 a close while the other side takes nothing, which", "if (!done && linger(", "if (false && linger("},
	{"an hour to say goodbye", "T7 a close while the other side takes nothing, and", "linger(i, true, 10000,", "linger(i, true, 3600000,"},
	{"both sides busy together", "T8", "  if (side.busy) {\n", "  if (of.sl->in.busy || of.sl->out.busy) {\n"},
	{"an event that wakes its own side only", "T9 a write", "(w->what == own || (w == &a && w->what == For::Own))", "w == &a"},
	{"no end to the answers that are kept", "T9 a read waits until", "if (x.out.size() - x.sent > most_out) return {.what = For::Out};", ""},
	{"no goodbye", "what was written last", "if (SSL_is_init_finished(x.session.get()) == 1) SSL_shutdown(x.session.get());", ""},
}

func TestBrokenSockets(t *testing.T) { breakSocks(t, brokenSocks, "-w") }

func TestBrokenTLS(t *testing.T) { breakSocks(t, brokenTLS, append([]string{"-w"}, sockTLS...)...) }

func breakSocks(t *testing.T, rules []brokenSock, flags ...string) {
	for _, b := range rules {
		t.Run(b.name, func(t *testing.T) {
			t.Parallel()
			if n := strings.Count(emit.Runtime, b.old); n != 1 {
				t.Fatalf("the runtime has %d times\n%s", n, b.old)
			}
			bin := buildSock(t, strings.Replace(emit.Runtime, b.old, b.with, 1), flags...)
			for _, o := range sockOrders(t, bin) {
				if !strings.HasPrefix(o, b.order) {
					continue
				}
				for _, workers := range []int{1, 2} {
					if out, ok := runSock(bin, workers, "forced", o); !ok {
						t.Logf("shown: %s", strings.SplitN(strings.TrimSpace(out), "\n", 2)[0])
						return
					}
				}
			}
			t.Errorf("%s does not show it", b.order)
		})
	}
}
