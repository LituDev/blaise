package emit_test

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A program that listens, connects to itself, and checks every function
// of Net on the loopback address (spec 12.1).
func TestRunNetLoop(t *testing.T) {
	runNetLoop(t, buildMain(t, "../testdata/net/loop"))
}

// The same on poll, which Windows uses, where this system
// has epoll or kqueue.
func TestRunNetLoopPoll(t *testing.T) {
	runNetLoop(t, buildMain(t, "../testdata/net/loop", "-DBZ_NET_POLL"))
}

// Sockets that wait themselves, in a light task and in main (spec 12.1).
func TestRunNetWithin(t *testing.T) {
	for name, flags := range map[string][]string{
		"plain": nil, "poll": {"-DBZ_NET_POLL"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			runLoop(t, buildMain(t, "../testdata/net/within", flags...), "within ok\n")
		})
	}
}

// Eighty light tasks wait on sockets, on one worker too: none holds it while it waits.
func TestRunNetCrowd(t *testing.T) { runOnWorkers(t, "crowd") }

// A select waits for sockets and channels together, in light tasks and in main.
func TestRunNetPick(t *testing.T) { runOnWorkers(t, "pick") }

// runOnWorkers runs a program of internal/testdata/net that says "NAME ok" when all is well. The
// address sanitizer, which emit.Flags has, checks the frames (BZ_LIGHT_CHECKS).
func runOnWorkers(t *testing.T, name string) {
	for how, flags := range map[string][]string{
		"plain": nil, "poll": {"-DBZ_NET_POLL"}, "thread": {"-fno-sanitize=all", "-fsanitize=thread"},
	} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			bin := buildMain(t, "../testdata/net/"+name, flags...)
			for _, workers := range []int{1, 2, 8} {
				line := append(append([]string{}, fixedAddresses()...), bin)
				cmd := exec.Command(line[0], line[1:]...)
				cmd.Env = append(os.Environ(), fmt.Sprintf("BLAISE_WORKERS=%d", workers))
				out, err := cmd.CombinedOutput()
				if err != nil || string(out) != name+" ok\n" {
					t.Errorf("%d workers: %v\n%s", workers, err, out)
				}
			}
		})
	}
}

// A light task serves HTTPS on sockets that wait themselves: to main, and then to
// Go's client, after one that says nothing and one that speaks no TLS.
func TestRunTLSWithin(t *testing.T) {
	leaf := hostCert(signers()[1], func(*x509.Certificate) {})
	chain := save(t, "chain.pem", pemOf(leaf.cert, certs().middle.cert))
	key := save(t, "key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: signers()[1].priv}))
	root := save(t, "root.pem", pemOf(certs().root.cert))
	roots := x509.NewCertPool()
	roots.AddCert(certs().root.cert)
	for name, flags := range map[string][]string{
		"plain": nil, "poll": {"-DBZ_NET_POLL"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cmd := exec.Command(buildMain(t, "../testdata/net/withintls", flags...), chain, key, root)
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = cmd.Process.Kill() }()
			said := bufio.NewReader(out)
			line, err := said.ReadString('\n')
			port, ok := strings.CutPrefix(strings.TrimSpace(line), "listening on ")
			if err != nil || !ok {
				t.Fatalf("first line %q: %v", line, err)
			}
			addr := "127.0.0.1:" + port
			for _, first := range []string{"", "GET / HTTP/1.1\r\n\r\n", "\x16\x03\x01\x02\x00\x01"} {
				c, err := net.Dial("tcp", addr)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = c.Close() }()
				if _, err := io.WriteString(c, first); err != nil {
					t.Fatal(err)
				}
			}
			for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
				client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
					TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: version, MaxVersion: version}, MaxConnsPerHost: 1}}
				for _, n := range []int{0, 1, 1000, 15000} {
					xs := bytes.Repeat([]byte("x"), n)
					resp, err := client.Post("https://"+addr+"/", "text/plain", bytes.NewReader(xs))
					if err != nil {
						t.Fatal(err)
					}
					got, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if err != nil || !bytes.Equal(got, xs) {
						t.Errorf("%x: %d bytes came back as %d: %v", version, n, len(got), err)
					}
				}
				client.CloseIdleConnections()
			}
			c, err := tls.Dial("tcp", addr, &tls.Config{RootCAs: roots})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			_ = c.SetDeadline(time.Now().Add(20 * time.Second))
			if _, err := io.WriteString(c, "GET /stop HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			if got, err := io.ReadAll(c); err != nil || !bytes.HasPrefix(got, []byte("HTTP/1.1 200")) {
				t.Errorf("/stop gives %q, %v", got, err)
			}
			// The name that main refused, and the three above.
			last, err := said.ReadString('\n')
			if err != nil || last != "connections that failed: 4\n" {
				t.Errorf("last line %q: %v", last, err)
			}
			if err := cmd.Wait(); err != nil {
				t.Error(err)
			}
		})
	}
}

func runNetLoop(t *testing.T, bin string) {
	t.Helper()
	runLoop(t, bin, "loop ok\n")
}

func runLoop(t *testing.T, bin, want string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(bin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("loop failed: %v\n%s%s", err, stdout.String(), stderr.String())
	}
	if got := stdout.String(); got != want {
		t.Errorf("stdout %q", got)
	}
}

// The echo example serves several clients at once from a table of
// connections, on one thread, and stops when one of them says so.
func TestRunEchoServer(t *testing.T) {
	bin := buildMain(t, "../../examples/echo")
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(), "PORT=0")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			_ = cmd.Process.Kill()
		}
	}()
	defer close(done)
	lines := bufio.NewReader(out)
	first, err := lines.ReadString('\n')
	if err != nil || !strings.HasPrefix(first, "listening on ") {
		t.Fatalf("first line %q: %v\n%s", first, err, stderr.String())
	}
	addr := "127.0.0.1:" + strings.TrimSpace(strings.TrimPrefix(first, "listening on "))

	dial := func() net.Conn {
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatalf("dial %s: %v", addr, err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		return c
	}
	echo := func(c net.Conn, msg []byte) {
		t.Helper()
		if _, err := c.Write(msg); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(c, got); err != nil {
			t.Fatalf("reading the echo: %v", err)
		}
		if !bytes.Equal(got, msg) {
			t.Fatalf("echo differs from what was sent (%d bytes)", len(msg))
		}
	}
	a, b := dial(), dial()
	echo(a, []byte("hello"))
	echo(b, []byte("from the other one"))
	echo(a, []byte("again"))
	// More than the server's 4 KiB buffer for a client, in one write.
	big := make([]byte, 100_000)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	echo(b, big)
	// A client that leaves does not stop the others.
	_ = a.Close()
	c := dial()
	echo(c, []byte("third"))
	if _, err := c.Write([]byte{4}); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(lines)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("echo ended with %v\n%s", err, stderr.String())
	}
	if got := string(rest); got != "clients served: 3\n" {
		t.Errorf("last line %q", got)
	}
	_, _ = b.Close(), c.Close()
}
