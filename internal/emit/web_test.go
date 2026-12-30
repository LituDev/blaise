package emit_test

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The web server example under Go's client, from several places at once, and
// under requests that Go's client would not write.
func TestRunWebServer(t *testing.T) {
	for name, dir := range map[string]string{"web": "../../examples/web", "serve": "../testdata/net/serve"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tryWebServer(t, startServer(t, buildMain(t, dir)))
		})
	}
}

func tryWebServer(t *testing.T, addr string) {
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 20}}
	ask := func(method, path string, body io.Reader) (int, string) {
		req, _ := http.NewRequest(method, "http://"+addr+path, body)
		resp, err := client.Do(req)
		if err != nil {
			t.Errorf("%s %s: %v", method, path, err)
			return 0, ""
		}
		defer resp.Body.Close()
		got, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Errorf("%s %s: %v", method, path, err)
		}
		return resp.StatusCode, string(got)
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			for n := range 40 {
				size := []int{0, 1, 1000, 30000}[(i+n)%4]
				xs := bytes.Repeat([]byte{byte('a' + i)}, size)
				var body io.Reader = bytes.NewReader(xs)
				if n%2 == 0 {
					body = io.MultiReader(body) // of a length not known: chunks
				}
				if code, got := ask("POST", "/echo", body); code != 200 || got != string(xs) {
					t.Errorf("echo of %d bytes: %d, %d bytes", size, code, len(got))
				}
			}
			ask("GET", "/visits", nil)
		})
	}
	wg.Go(func() {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Error(err)
			return
		}
		lateReader(t, c, "/echo")
	})
	wg.Wait()
	for _, c := range []struct {
		method, path string
		size, code   int
		body         string
	}{
		{"GET", "/", 0, 200, "Hello, World!"},
		{"HEAD", "/", 0, 200, ""},
		{"GET", "/visits", 0, 200, "21"},
		{"GET", "/no", 0, 404, "there is nothing here\n"},
		{"POST", "/echo", 40000, 413, ""},
	} {
		if code, body := ask(c.method, c.path, bytes.NewReader(make([]byte, c.size))); code != c.code || body != c.body {
			t.Errorf("%s %s: %d %q", c.method, c.path, code, body)
		}
	}

	raw := func(send string, wants ...int) {
		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, send)
		in := bufio.NewReader(conn)
		for _, want := range wants {
			resp, err := http.ReadResponse(in, nil)
			if err != nil || resp.StatusCode != want {
				t.Errorf("%.60q: %v %v, want %d", send, resp, err, want)
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
		}
		if rest, err := io.ReadAll(in); err != nil || len(rest) > 0 {
			t.Errorf("%.60q: then %q %v", send, rest, err)
		}
	}
	const get = "GET / HTTP/1.1\r\nHost: x\r\n"
	raw(strings.Repeat(get+"\r\n", 50)+get+"Connection: close\r\n\r\n", repeated(200, 51)...)
	raw("GET / HTTP/1.0\r\n\r\n", 200)
	raw("nonsense\r\n\r\n", 400)
	raw(get+"Host: y\r\n\r\n", 400)
	raw(get+"Content-Length: 3\r\nTransfer-Encoding: chunked\r\n\r\nabc", 400)
	raw(get+strings.Repeat("A: b\r\n", 70)+"\r\n", 413)

	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	in := bufio.NewReader(conn)
	for _, step := range []struct {
		send string
		want int
	}{{"POST /echo HTTP/1.1\r\nHost: x\r\nExpect: 100-continue\r\nContent-Length: 2\r\n\r\n", 100}, {"ok", 200}} {
		fmt.Fprint(conn, step.send)
		if resp, err := http.ReadResponse(in, nil); err != nil || resp.StatusCode != step.want {
			t.Fatalf("after %q: %v %v", step.send, resp, err)
		}
	}
}

func repeated(x, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = x
	}
	return out
}
