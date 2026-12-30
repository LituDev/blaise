package emit_test

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Many clients that come at once find a place, though accept has taken none of them: the
// server stands still here. One that finds none tries again a second later, and with 128
// places 1,000 clients of examples/hello waited up to 2 s.
func TestManyWaitForAccept(t *testing.T) {
	if b, err := os.ReadFile("/proc/sys/net/core/somaxconn"); err != nil || len(strings.TrimSpace(string(b))) < 4 {
		t.Skipf("the system allows fewer: %s %v", b, err)
	}
	cmd := exec.Command(buildMain(t, "../../examples/hello"))
	cmd.Env = append(os.Environ(), "PORT=0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	first, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	for i := range 600 {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strings.TrimPrefix(strings.TrimSpace(first), "listening on "), 900*time.Millisecond)
		if err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
		defer func() { _ = c.Close() }()
	}
}
