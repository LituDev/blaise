package emit_test

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// What std.net.http.session does with clients that Go's would not be: silent in the
// middle of a request, gone in the middle of an answer, and more of them than there
// is room for. internal/testdata/net/serve waits 1.5 s for the rest of a request.
func TestRunSession(t *testing.T) {
	addr := startServer(t, buildMain(t, "../testdata/net/serve"))
	dial := func() net.Conn {
		c, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		return c
	}
	const get = "GET / HTTP/1.1\r\nHost: x\r\n\r\n"
	answers := func(t *testing.T, c net.Conn, in *bufio.Reader, send string, code int, want string) {
		t.Helper()
		if _, err := io.WriteString(c, send); err != nil {
			t.Error(err)
			return
		}
		resp, err := http.ReadResponse(in, nil)
		if err != nil {
			t.Errorf("%.40q: %v", send, err)
			return
		}
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != code || string(body) != want {
			t.Errorf("%.40q: %d %q %v", send, resp.StatusCode, body, err)
		}
	}

	t.Run("slow", func(t *testing.T) {
		t.Parallel()
		c := dial()
		from := time.Now()
		// A byte now and then does not make the time start again.
		go func() {
			for _, b := range []byte(get[:20]) {
				if _, err := c.Write([]byte{b}); err != nil {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		}()
		_, _ = io.ReadAll(c)
		if took := time.Since(from); took < 1400*time.Millisecond || took > 3500*time.Millisecond {
			t.Errorf("a slow request ended after %v", took)
		}
	})
	t.Run("idle", func(t *testing.T) {
		t.Parallel()
		c := dial()
		in := bufio.NewReader(c)
		answers(t, c, in, get, 200, "Hello, World!")
		time.Sleep(2 * time.Second) // more than for the rest of a request
		answers(t, c, in, get, 200, "Hello, World!")
	})
	t.Run("forgotten", func(t *testing.T) {
		t.Parallel()
		c := dial()
		in := bufio.NewReader(c)
		answers(t, c, in, "GET /forgotten?x=1 HTTP/1.1\r\nHost: x\r\n\r\n", 500, "")
		answers(t, c, in, "GET /?x=1 HTTP/1.1\r\nHost: x\r\n\r\n", 200, "Hello, World!")
	})
	t.Run("date", func(t *testing.T) {
		t.Parallel()
		c := dial()
		in := bufio.NewReader(c)
		dates := func(path string) []string {
			_, _ = io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: x\r\n\r\n")
			resp, err := http.ReadResponse(in, nil)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			return resp.Header.Values("Date")
		}
		// A session that lives for more than a second tells the new one.
		for range 3 {
			for _, path := range []string{"/", "/forgotten"} {
				got := dates(path)
				if len(got) != 1 {
					t.Fatalf("%s has the dates %q", path, got)
				}
				at, err := time.Parse(http.TimeFormat, got[0])
				if off := time.Since(at); err != nil || off < 0 || off > 2*time.Second {
					t.Errorf("%s says %q: %v", path, got[0], err)
				}
			}
			time.Sleep(1100 * time.Millisecond)
		}
		if got := dates("/old"); len(got) != 1 || got[0] != "Thu, 01 Jan 1970 00:00:00 GMT" {
			t.Errorf("a date of the program's own goes out as %q", got)
		}
	})
	t.Run("not a WebSocket", func(t *testing.T) {
		t.Parallel()
		c := dial()
		if _, err := io.WriteString(c, "GET /chat HTTP/1.1\r\nHost: x\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		if got, err := io.ReadAll(c); err != nil || !strings.HasPrefix(string(got), "HTTP/1.1 500 ") {
			t.Errorf("%q %v", got, err)
		}
	})
	t.Run("bodies in chunks one behind another", func(t *testing.T) {
		t.Parallel()
		c := dial()
		in := bufio.NewReader(c)
		one := "POST /echo HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n5\r\ndefgh\r\n0\r\n\r\n"
		if _, err := io.WriteString(c, one+get+one[:70]); err != nil {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
		answers(t, c, in, one[70:], 200, "abcdefgh")
		answers(t, c, in, "", 200, "Hello, World!")
		answers(t, c, in, "", 200, "abcdefgh")
	})
	t.Run("gone in an answer", func(t *testing.T) {
		t.Parallel()
		for range 20 {
			c := dial()
			body := strings.Repeat("x", 30000)
			for range 10 {
				_, _ = fmt.Fprintf(c, "POST /echo HTTP/1.1\r\nHost: x\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			}
			_ = c.(*net.TCPConn).SetLinger(0)
			_ = c.Close()
		}
	})
	t.Run("many", func(t *testing.T) {
		t.Parallel()
		var wg sync.WaitGroup
		for range 150 {
			c := dial()
			wg.Go(func() {
				in := bufio.NewReader(c)
				for range 20 {
					answers(t, c, in, get, 200, "Hello, World!")
				}
			})
		}
		wg.Wait()
	})
}

// Light tasks that serve ask another server meanwhile, more of them than there are
// workers; one that is slow holds up nobody else.
func TestRunSessionAsks(t *testing.T) {
	addr := startServer(t, buildMain(t, "../testdata/net/gateway"))
	mux := http.NewServeMux()
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, strings.Repeat(r.URL.RawQuery, 5000))
	})
	mux.HandleFunc("/moved", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/page?"+r.URL.RawQuery, http.StatusFound)
	})
	mux.HandleFunc("/slow", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	})
	other := httptest.NewServer(mux)
	defer other.Close()
	client := &http.Client{Timeout: 20 * time.Second}
	defer client.CloseIdleConnections()
	fetch := func(link string, code int, want string) {
		t.Helper()
		resp, err := client.Post("http://"+addr+"/", "text/plain", strings.NewReader(link))
		if err != nil {
			t.Error(err)
			return
		}
		got, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != code || string(got) != want {
			t.Errorf("%s: %d %.40q %v", link, resp.StatusCode, got, err)
		}
	}
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() { fetch(other.URL+"/slow", 502, "Timeout") })
		wg.Go(func() { fetch("http://127.0.0.1:1/", 502, "Unreachable") })
		wg.Go(func() {
			from := time.Now()
			for _, page := range []string{"/page?", "/moved?"} {
				one := fmt.Sprint("n", i, ".")
				fetch(other.URL+page+one, 200, strings.Repeat(one, 5000))
			}
			if took := time.Since(from); took > 1900*time.Millisecond {
				t.Errorf("two pages took %v beside the slow ones", took)
			}
		})
	}
	wg.Wait()
}

// The example that people read first, and the server that bench/http has beside it.
func TestRunHello(t *testing.T) {
	for _, dir := range []string{"../../examples/hello", "../../bench/http/bare"} {
		addr := startServer(t, buildMain(t, dir))
		client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: 50}}
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				for range 20 {
					resp, err := client.Get("http://" + addr + "/")
					if err != nil {
						t.Error(err)
						return
					}
					got, err := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					if err != nil || resp.StatusCode != 200 || string(got) != "Hello, World!" {
						t.Errorf("%s: %d %q %v", dir, resp.StatusCode, got, err)
					}
				}
			})
		}
		wg.Wait()
		client.CloseIdleConnections()
	}
}

// A page that is never whole in the program which hands it on: 20 MB, whatever way its
// server says where it ends, and one that is cut, which has to be cut here too.
func TestRunSessionHandsOn(t *testing.T) {
	addr := startServer(t, buildMain(t, "../testdata/net/gateway"))
	page := bytes.Repeat([]byte("a page of any length\n"), 1000000)
	raw := func(w http.ResponseWriter, head string, body []byte) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(c, head)
		_, _ = c.Write(body)
		_ = c.Close()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/chunks", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = w.Write(page)
	})
	mux.HandleFunc("/sized", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(page)))
		_, _ = w.Write(page)
	})
	mux.HandleFunc("/closed", func(w http.ResponseWriter, _ *http.Request) { raw(w, "HTTP/1.1 200 OK\r\n\r\n", page) })
	mux.HandleFunc("/empty", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	mux.HandleFunc("/cut", func(w http.ResponseWriter, _ *http.Request) {
		raw(w, "HTTP/1.1 200 OK\r\nContent-Length: 30000\r\n\r\n", page[:20000])
	})
	mux.HandleFunc("/bad", func(w http.ResponseWriter, _ *http.Request) {
		raw(w, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n5\r\na pag\r\nx\r\n", nil)
	})
	mux.HandleFunc("/long", func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-Long", strings.Repeat("x", 9000)) })
	mux.HandleFunc("/still", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "a pag")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	})
	other := httptest.NewServer(mux)
	defer other.Close()
	for _, c := range []struct {
		path string
		code int
		want []byte
		err  error
	}{
		{"/chunks", 200, page, nil}, {"/sized", 200, page, nil}, {"/closed", 200, page, nil}, {"/empty", 200, nil, nil},
		{"/cut", 200, page[:20000], io.ErrUnexpectedEOF}, {"/bad", 200, page[:5], io.ErrUnexpectedEOF},
		{"/still", 200, page[:5], io.ErrUnexpectedEOF}, {"/long", 502, []byte("TooLong"), nil},
	} {
		t.Run(c.path[1:], func(t *testing.T) {
			client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			resp, err := client.Post("http://"+addr+"/pieces", "text/plain", strings.NewReader(other.URL+c.path))
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if !errors.Is(err, c.err) || resp.StatusCode != c.code || !bytes.Equal(got, c.want) {
				t.Errorf("%d, %d bytes %.20q, %v", resp.StatusCode, len(got), got, err)
			}
		})
	}
}

// The same over TLS, which the session does not see.
func TestRunSessionTLS(t *testing.T) {
	leaf := hostCert(signers()[1], func(*x509.Certificate) {})
	chain := save(t, "chain.pem", pemOf(leaf.cert, certs().middle.cert))
	key := save(t, "key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: signers()[1].priv}))
	roots := x509.NewCertPool()
	roots.AddCert(certs().root.cert)
	addr := startServer(t, buildMain(t, "../testdata/net/serve"), chain, key)
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}, MaxIdleConnsPerHost: 8}}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for n := range 20 {
				xs := bytes.Repeat([]byte{byte('a' + i)}, []int{0, 1, 1000, 30000}[n%4])
				resp, err := client.Post("https://"+addr+"/echo", "text/plain", bytes.NewReader(xs))
				if err != nil {
					t.Error(err)
					return
				}
				got, err := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if err != nil || !bytes.Equal(got, xs) {
					t.Errorf("%d bytes came back as %d: %v", len(xs), len(got), err)
				}
			}
		})
	}
	wg.Wait()
}
