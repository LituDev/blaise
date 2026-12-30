package emit_test

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func dialFor(t *testing.T, addr string, most time.Duration) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(most))
	return c.(*net.TCPConn)
}

func redis(args ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "*%d\r\n", len(args))
	for _, a := range args {
		fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(a), a)
	}
	return b.String()
}

// examples/kv, whose store belongs to one light task that those of the clients ask.
func TestRunKv(t *testing.T) {
	addr := startServer(t, buildMain(t, "../../examples/kv"))
	// say sends each piece by itself, closes its side, and gives all that came.
	say := func(pieces ...string) string {
		c := dialFor(t, addr, 20*time.Second)
		go func() {
			for _, p := range pieces {
				if _, err := io.WriteString(c, p); err != nil {
					return
				}
			}
			_ = c.CloseWrite()
		}()
		got, err := io.ReadAll(c)
		if err != nil {
			t.Errorf("%.60q: %v after %d bytes", pieces, err, len(got))
		}
		return string(got)
	}
	big := strings.Repeat("x", 100_000)
	answer := fmt.Sprintf("$%d\r\n%s\r\n", len(big), big)
	for _, c := range []struct {
		name, want string
		send       []string
	}{
		{"cut anywhere", "+OK\r\n$1\r\n1\r\n", strings.Split(redis("SET", "a", "1")+redis("GET", "a"), "")},
		{"half a command", "", []string{redis("GET", "a")[:9]}},
		{"after QUIT", "+PONG\r\n+OK\r\n", []string{redis("PING") + redis("QUIT") + redis("PING")}},
		{"no command", "+PONG\r\n-ERR Protocol error\r\n", []string{redis("PING") + "*x\r\n"}},
		{"larger than all room", "-ERR Protocol error\r\n", []string{redis("SET", "b", strings.Repeat("x", 131_072))}},
		// 10 MB of answers to one who has closed its side: many turns, and all of them.
		{"many turns", "+OK\r\n" + strings.Repeat(answer, 100), []string{redis("SET", "b", big), strings.Repeat(redis("GET", "b"), 100)}},
	} {
		if got := say(c.send...); got != c.want {
			t.Errorf("%s: %d bytes, %.80q", c.name, len(got), got)
		}
	}
	// One who asks for much and reads nothing holds up nobody.
	stuck := dialFor(t, addr, 20*time.Second)
	go func() { _, _ = io.WriteString(stuck, strings.Repeat(redis("GET", "b"), 1000)) }()
	time.Sleep(200 * time.Millisecond)
	if got := say(redis("PING")); got != "+PONG\r\n" {
		t.Errorf("beside one who does not read: %q", got)
	}
}

// examples/pulse, whose samples main keeps and each viewer's light task asks for.
func TestRunPulse(t *testing.T) {
	addr := startServer(t, buildMain(t, "../../examples/pulse")) // it says http://localhost:PORT
	addr = "127.0.0.1" + addr[strings.LastIndex(addr, ":"):]
	view := func() *net.TCPConn {
		c := dialFor(t, addr, 20*time.Second)
		if _, err := io.WriteString(c, "GET /live HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		return c
	}
	samples := func(c net.Conn, want int) {
		t.Helper()
		var all []byte
		buf := make([]byte, 65536)
		for bytes.Count(all, []byte(`{"t":`)) < want {
			n, err := c.Read(buf)
			if err != nil {
				t.Fatalf("%v after %d of %d samples", err, bytes.Count(all, []byte(`{"t":`)), want)
			}
			all = append(all, buf[:n]...)
		}
	}
	first := view()
	samples(first, 5)
	for range 5 {
		view() // and reads nothing
	}
	gone := view()
	samples(gone, 1)
	_ = gone.Close()
	samples(first, 5)
	samples(view(), 10) // who comes late gets what was before
}
