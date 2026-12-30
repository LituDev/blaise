package emit_test

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The example that sends back WebSocket messages, over real sockets: messages
// of every way to write a length, in parts and cut anywhere, to several clients
// at once, and one that does not keep to the RFC.
func TestRunWebSocketServer(t *testing.T) {
	for name, dir := range map[string]string{"wsecho": "../../examples/wsecho", "serve": "../testdata/net/serve"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tryWebSocketServer(t, startServer(t, buildMain(t, dir)))
		})
	}
}

func tryWebSocketServer(t *testing.T, addr string) {
	r := rand.New(rand.NewPCG(1, 2))
	var all []*wsConn
	for range 5 {
		all = append(all, wsDial(t, addr))
	}
	for round := range 60 {
		for _, c := range all {
			size := []int{0, 1, 125, 126, 65535, 65536, r.IntN(5000)}[r.IntN(7)]
			op := byte(1 + round%2)
			c.send(r, op, bytes.Repeat([]byte("Blaise. "), 8192)[:size])
		}
	}
	bad := wsDial(t, addr)
	if _, err := bad.Write([]byte{0x81, 0x01, 'x'}); err != nil {
		t.Fatal(err)
	}
	if op, body := bad.frame(); op != 0x88 || binary.BigEndian.Uint16(body) != 1002 {
		t.Errorf("a frame with no mask is answered by %x %q", op, body)
	}
	if _, err := bad.in.ReadByte(); err != io.EOF {
		t.Errorf("after the close: %v", err)
	}
	all[0].send(r, 1, []byte("still there"))
	// One that sends far more than the server takes is told so, although it is
	// still sending when the server closes.
	for range 10 {
		c := wsDial(t, addr)
		_, err := c.Write([]byte{0x82, 0xff, 0, 0, 0, 0, 0, 0x40, 0, 0, 1, 2, 3, 4})
		for n := 0; n < 64 && err == nil; n++ {
			_, err = c.Write(make([]byte, 65536))
		}
		if err != nil {
			t.Fatalf("the line was cut: %v", err)
		}
		if op, body := c.frame(); op != 0x88 || binary.BigEndian.Uint16(body) != 1009 {
			t.Fatalf("too much is answered by %x %q", op, body)
		}
	}
}

type wsConn struct {
	net.Conn
	t  *testing.T
	in *bufio.Reader
}

// startServer runs a program that prints "listening on PORT", until the test
// ends.
func startServer(t *testing.T, bin string, args ...string) string {
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "PORT=0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	first, err := bufio.NewReader(out).ReadString('\n')
	port, ok := strings.CutPrefix(strings.TrimSpace(first), "listening on ")
	if err != nil || !ok {
		t.Fatalf("first line %q: %v", first, err)
	}
	return "127.0.0.1:" + port
}

func wsDial(t *testing.T, addr string) *wsConn {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	c := &wsConn{conn, t, bufio.NewReader(conn)}
	for _, part := range []string{"GET /chat HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConn", "ection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"} {
		if _, err := io.WriteString(c, part); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	resp, err := http.ReadResponse(c.in, nil)
	if err != nil || resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("handshake: %v %v", resp, err)
	}
	return c
}

// send sends a message, sometimes in parts, cut anywhere, and reads it back.
func (c *wsConn) send(r *rand.Rand, op byte, xs []byte) {
	c.t.Helper()
	mask := []byte{byte(r.Uint32()), 2, 3, byte(r.Uint32())}
	var out []byte
	rest, first := xs, op
	for r.IntN(2) == 0 {
		n := r.IntN(len(rest) + 1)
		out = append(out, wsFrame(first, rest[:n], mask)...)
		rest, first = rest[n:], 0
	}
	out = append(out, wsFrame(0x80|first, rest, mask)...)
	cut := r.IntN(len(out) + 1)
	for _, part := range [][]byte{out[:cut], out[cut:]} {
		if _, err := c.Write(part); err != nil {
			c.t.Fatal(err)
		}
	}
	if got, body := c.frame(); got != 0x80|op || !bytes.Equal(body, xs) {
		c.t.Fatalf("sent %d bytes as %d, got %d as %x", len(xs), op, len(body), got)
	}
}

func (c *wsConn) frame() (byte, []byte) {
	c.t.Helper()
	head := make([]byte, 2)
	if _, err := io.ReadFull(c.in, head); err != nil {
		c.t.Fatal(err)
	}
	n := uint64(head[1])
	if wide := map[byte]int{126: 2, 127: 8}[head[1]]; wide > 0 {
		eight := make([]byte, 8)
		if _, err := io.ReadFull(c.in, eight[8-wide:]); err != nil {
			c.t.Fatal(err)
		}
		n = binary.BigEndian.Uint64(eight)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c.in, body); err != nil {
		c.t.Fatal(err)
	}
	return head[0], body
}
