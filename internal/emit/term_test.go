//go:build darwin || linux

package emit_test

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"
)

// The numbers of the system calls for terminals, which package syscall lacks.
var ttyCalls = map[string]struct{ unlock, name, resize, get uintptr }{
	"darwin": {0x20007452, 0x40807453, 0x80087467, 0x40487413},
	"linux":  {0x40045431, 0x80045430, 0x5414, 0x5401},
}[runtime.GOOS]

func ioctl(f *os.File, call uintptr, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), call, uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// tty is a terminal with a program in it.
type tty struct {
	t         *testing.T
	ours, its *os.File
	cmd       *exec.Cmd
	before    [128]byte
	mu        sync.Mutex
	out       []byte
}

// It is 40 across and 10 down.
func openTTY(t *testing.T, bin string, args ...string) *tty {
	t.Helper()
	ours, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skip(err)
	}
	var zero int32
	var name [128]byte
	if runtime.GOOS == "darwin" {
		err = ioctl(ours, 0x20007454, unsafe.Pointer(&zero)) // TIOCPTYGRANT
	}
	if err == nil {
		err = ioctl(ours, ttyCalls.unlock, unsafe.Pointer(&zero))
	}
	if err == nil {
		err = ioctl(ours, ttyCalls.name, unsafe.Pointer(&name))
	}
	if err != nil {
		t.Fatal(err)
	}
	path := string(name[:max(0, bytes.IndexByte(name[:], 0))])
	if runtime.GOOS == "linux" {
		path = fmt.Sprintf("/dev/pts/%d", *(*uint32)(unsafe.Pointer(&name)))
	}
	its, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	y := &tty{t: t, ours: ours, its: its}
	y.resize(40, 10)
	y.before = y.mode()
	y.cmd = exec.Command(bin, args...)
	y.cmd.Stdin, y.cmd.Stdout, y.cmd.Stderr = its, its, its
	// Not as its controlling terminal, which macOS takes from us when it ends.
	y.cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := y.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 65536)
		for {
			n, err := ours.Read(buf)
			y.mu.Lock()
			y.out = append(y.out, buf[:n]...)
			y.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		_ = y.cmd.Process.Kill()
		_ = its.Close()
		_ = ours.Close()
	})
	return y
}

func (y *tty) resize(width, height uint16) {
	if err := ioctl(y.ours, ttyCalls.resize, unsafe.Pointer(&[4]uint16{height, width})); err != nil {
		y.t.Fatal(err)
	}
}

func (y *tty) mode() (m [128]byte) {
	if err := ioctl(y.its, ttyCalls.get, unsafe.Pointer(&m)); err != nil {
		y.t.Fatal(err)
	}
	return m
}

func (y *tty) sent() []byte {
	y.mu.Lock()
	defer y.mu.Unlock()
	return bytes.Clone(y.out)
}

// until waits for what the terminal shows to satisfy ok.
func (y *tty) until(what string, ok func(*shown) bool) {
	y.t.Helper()
	var s *shown
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if s = show(y.t, y.sent()); ok(s) {
			return
		}
	}
	y.t.Fatalf("no %s:\n%s\n%q", what, s, y.sent())
}

func (y *tty) typed(keys string) {
	if _, err := y.ours.WriteString(keys); err != nil {
		y.t.Fatal(err)
	}
}

// ended waits for the end and checks that the terminal is as it was.
func (y *tty) ended() *os.ProcessState {
	y.t.Helper()
	_ = y.cmd.Wait()
	if y.mode() != y.before {
		y.t.Error("the terminal is not as it was")
	}
	// Before anything has come it looks the same: all of these programs open a screen.
	y.until("end of its screen", func(s *shown) bool {
		return !s.other && s.cursor && bytes.Contains(y.sent(), []byte("\x1b[?1049l"))
	})
	return y.cmd.ProcessState
}

// shown is what a terminal shows: enough of one for what std.term.screen sends. A
// place holds a character and how it looks.
type shown struct {
	at            map[[2]int]string
	x, y          int
	look          string
	other, cursor bool // the program's own screen, and whether the cursor is seen
}

var escapes = regexp.MustCompile(`^\x1b\[(\??)([0-9;]*)([A-Za-z])`)

func show(t *testing.T, out []byte) *shown {
	s := &shown{at: map[[2]int]string{}, cursor: true, look: "0"}
	for len(out) > 0 {
		if m := escapes.FindSubmatch(out); m != nil {
			s.escape(t, string(m[1]), string(m[2]), m[3][0])
			out = out[len(m[0]):]
			continue
		}
		if out[0] == 0x1b {
			break // the rest has not come yet
		}
		r, n := utf8.DecodeRune(out)
		out = out[n:]
		s.put(r)
	}
	return s
}

func (s *shown) escape(t *testing.T, private, args string, last byte) {
	switch {
	case private != "" && args == "1049":
		s.other, s.at = last == 'h', map[[2]int]string{}
	case private != "" && args == "25":
		s.cursor = last == 'h'
	case private != "" && args == "2026":
	case last == 'H':
		row, column, _ := strings.Cut(args, ";")
		s.y, _ = strconv.Atoi(row)
		s.x, _ = strconv.Atoi(column)
		s.x, s.y = s.x-1, s.y-1
	case last == 'J' && args == "2":
		s.at = map[[2]int]string{}
	case last == 'm':
		s.look = args
	default:
		t.Fatalf("unknown: %s%s%c", private, args, last)
	}
}

// put draws a character. As in a real terminal, one that takes half of a wide one
// blanks the other half.
func (s *shown) put(r rune) {
	wide := r >= 0x1100 && r != utf8.RuneError
	set := func(x int, what string) {
		if strings.HasPrefix(s.at[[2]int{x, s.y}], "half ") {
			s.at[[2]int{x - 1, s.y}] = " |" + s.look
		}
		if strings.HasPrefix(s.at[[2]int{x + 1, s.y}], "half ") {
			s.at[[2]int{x + 1, s.y}] = " |" + s.look
		}
		s.at[[2]int{x, s.y}] = what
	}
	set(s.x, string(r)+"|"+s.look)
	s.x++
	if wide {
		set(s.x, "half "+s.look)
		s.at[[2]int{s.x - 1, s.y}] = string(r) + "|" + s.look
		s.x++
	}
}

func (s *shown) line(y int) string {
	var b strings.Builder
	for x := range 60 {
		c, _, _ := strings.Cut(s.at[[2]int{x, y}], "|")
		if c == "" {
			c = " "
		}
		if !strings.HasPrefix(c, "half ") {
			b.WriteString(c)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

func (s *shown) String() string {
	var b strings.Builder
	for y := range 14 {
		b.WriteString(s.line(y) + "\n")
	}
	return b.String()
}

func TestRunTerm(t *testing.T) {
	bin := buildMain(t, "../testdata/net/term")
	for name, f := range map[string]func(*testing.T, string){"keys": termKeys, "ends": termEnds, "draws": termDraws, "pipe": termPipe} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, bin)
		})
	}
}

func says(line string) func(*shown) bool {
	return func(s *shown) bool { return s.other && s.line(1) == line }
}

func termKeys(t *testing.T, bin string) {
	y := openTTY(t, bin, "keys")
	y.until("start", says("ready"))
	for _, k := range [][2]string{
		{"a", "97"},
		{"é", "233"},
		{"\r", "enter"},
		{"\x1b[A", "up"},
		{"\x1b", "escape"},
		{"\x1bOQ", "F2"},
		{"\x03", "ctrl 99"},
		{"\x1a", "ctrl 122"},
		{"\x1b[1;4A", "alt shift up"},
		{"\x1bx", "alt 120"},
	} {
		y.typed(k[0])
		y.until(k[1], says(k[1]))
	}
	y.resize(33, 7)
	y.until("the new size", func(s *shown) bool { return s.line(0) == "33   7" && s.line(1) == "resized" })
	y.typed("q")
	if code := y.ended().ExitCode(); code != 0 {
		t.Errorf("it ended with %d", code)
	}
}

// However it ends, the terminal is as it was, and it ends as it would have.
func termEnds(t *testing.T, bin string) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGABRT} {
		y := openTTY(t, bin, "keys")
		y.until("start", says("ready"))
		if err := y.cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		if w := y.ended().Sys().(syscall.WaitStatus); !w.Signaled() || w.Signal() != sig {
			t.Errorf("%v ended it as %v", sig, w)
		}
	}
	// By itself, while the terminal is open.
	y := openTTY(t, bin, "draw", "1", "1", "0")
	if code := y.ended().ExitCode(); code != 0 {
		t.Errorf("it ended with %d", code)
	}
}

func termPipe(t *testing.T, bin string) {
	same(t, "a pipe", runIn(t, t.TempDir(), bin, "keys"), "Term(NoTerminal)\n")
}

// What many pictures leave on the terminal, each sent as what changed, is what the
// last alone does.
func termDraws(t *testing.T, bin string) {
	end := func(seed, frames int, each string) string {
		y := openTTY(t, bin, "draw", strconv.Itoa(seed), strconv.Itoa(frames), each)
		y.ended()
		out := y.sent()
		s := show(t, out[:bytes.LastIndex(out, []byte("\x1b[?2026l\x1b[0m"))])
		var b strings.Builder
		for row := range 12 {
			for x := range 42 {
				c := s.at[[2]int{x, row}]
				if c == "" || c == " |" || c == " |0" {
					c = "."
				}
				b.WriteString(c + " ")
			}
			b.WriteString("\n")
		}
		if s.cursor {
			fmt.Fprintln(&b, "cursor", s.x, s.y)
		}
		return b.String()
	}
	for seed := range 60 {
		frames := 1 + seed
		a, b := end(seed, frames, "1"), end(seed, frames, "0")
		if a != b {
			t.Fatalf("seed %d: one by one\n%s\nat once\n%s", seed, a, b)
		}
		if strings.Count(b, "\n") < 12 {
			t.Fatal("nothing was looked at")
		}
	}
}
