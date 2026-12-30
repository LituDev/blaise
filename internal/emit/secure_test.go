package emit_test

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// hostCert is a certificate for localhost of the family's middle authority.
func hostCert(key signer, change func(*x509.Certificate)) *issued {
	return issue(certs().middle, "localhost", key, func(c *x509.Certificate) {
		c.DNSNames = []string{"localhost"}
		c.IPAddresses = []net.IP{net.IPv4(127, 0, 0, 1)}
		c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		change(c)
	})
}

func save(t *testing.T, name string, b []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The library's web server over TLS, under Go's client.
func TestRunSecureServer(t *testing.T) {
	bin := buildMain(t, "../testdata/net/secure")
	for i, key := range signers()[1:] {
		leaf := hostCert(key, func(*x509.Certificate) {})
		chain := save(t, "chain.pem", pemOf(leaf.cert, certs().middle.cert))
		priv := save(t, "key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key.priv}))
		addr := startServer(t, bin, "serve", chain, priv)
		roots := x509.NewCertPool()
		roots.AddCert(certs().root.cert)
		for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
			conf := &tls.Config{RootCAs: roots, MinVersion: version, MaxVersion: version}
			t.Run(fmt.Sprintf("%s%d/%x", key.kind, i, version), func(t *testing.T) { secureServer(t, addr, conf) })
		}
	}
}

func secureServer(t *testing.T, addr string, conf *tls.Config) {
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{TLSClientConfig: conf, MaxIdleConnsPerHost: 20}}
	defer client.CloseIdleConnections()
	// One that speaks no TLS, and one that stops in the middle of a hello.
	for _, first := range []string{"GET / HTTP/1.1\r\n\r\n", "\x16\x03\x01\x02\x00\x01"} {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = c.Close() }()
		if _, err := io.WriteString(c, first); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			for n := range 20 {
				xs := bytes.Repeat([]byte{byte('a' + i)}, []int{0, 1, 1000, 30000}[(i+n)%4])
				resp, err := client.Post("https://"+addr+"/", "text/plain", bytes.NewReader(xs))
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
	// One that asks for much, and reads it late: the server must not lose what
	// the system had no room for, not even when it closes.
	wg.Go(func() {
		c, err := tls.Dial("tcp", addr, conf)
		if err != nil {
			t.Error(err)
			return
		}
		lateReader(t, c, "/")
	})
	wg.Wait()
}

// lateReader sends many requests at once to a page that echoes them, and reads
// the answers after a while.
func lateReader(t *testing.T, c net.Conn, path string) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	body := bytes.Repeat([]byte("late "), 6000)
	const asks = 60
	go func() {
		for n := range asks {
			last := ""
			if n == asks-1 {
				last = "Connection: close\r\n"
			}
			if _, err := fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: x\r\n%sContent-Length: %d\r\n\r\n%s", path, last, len(body), body); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	time.Sleep(300 * time.Millisecond)
	got, err := io.ReadAll(c)
	if n := bytes.Count(got, []byte("late ")); err != nil || n != asks*6000 {
		t.Errorf("%d of %d pieces came: %v", n, asks*6000, err)
	}
}

// The library's client against Go's servers, good and bad.
func TestRunSecureClient(t *testing.T) {
	bin := buildMain(t, "../testdata/net/secure")
	big := bytes.Repeat([]byte("0123456789abcdef"), 180000)
	cut := func(w http.ResponseWriter, head string, politely bool) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(c, head+"some text")
		if s, ok := c.(*tls.Conn); ok && !politely {
			c = s.NetConn()
		}
		_ = c.Close()
	}
	mux := http.NewServeMux()
	page := func(path string, f http.HandlerFunc) { mux.HandleFunc(path, f) }
	page("/hello", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "Hello") })
	page("/big", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(big) })
	page("/sized", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(big)))
		_, _ = w.Write(big)
	})
	page("/huge", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(append(big, big...)) })
	page("/early", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = io.WriteString(w, "after")
	})
	page("/a/moved", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "../hello?x")
		w.WriteHeader(http.StatusFound)
	})
	page("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	page("/slow", func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	page("/short", func(w http.ResponseWriter, _ *http.Request) {
		cut(w, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n", true)
	})
	page("/open", func(w http.ResponseWriter, _ *http.Request) { cut(w, "HTTP/1.1 200 OK\r\n\r\n", true) })
	page("/cut", func(w http.ResponseWriter, _ *http.Request) { cut(w, "HTTP/1.1 200 OK\r\n\r\n", false) })
	page("/post", func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		_, _ = fmt.Fprint(w, r.Method, r.Header.Get("X-Kind"), len(b), bytes.Equal(b, big), err)
	})
	// It answers when it has begun to read, and reads on once that was taken.
	page("/echo", func(w http.ResponseWriter, r *http.Request) {
		_ = http.NewResponseController(w).EnableFullDuplex()
		_, _ = io.Copy(w, r.Body)
	})
	// It answers and reads no more, which the client must not wait for.
	page("/deaf", func(w http.ResponseWriter, _ *http.Request) {
		c, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 2\r\n\r\nno")
		time.Sleep(4 * time.Second) // more than the client has
		_ = c.Close()
	})
	serve := func(change func(*x509.Certificate), last uint16) *httptest.Server {
		s := httptest.NewUnstartedServer(mux)
		s.Config.ErrorLog = log.New(io.Discard, "", 0)
		leaf := hostCert(signers()[3], change)
		s.TLS = &tls.Config{MinVersion: tls.VersionTLS10, MaxVersion: last, Certificates: []tls.Certificate{{
			Certificate: [][]byte{leaf.cert.Raw, certs().middle.cert.Raw}, PrivateKey: leaf.key.key,
		}}}
		s.StartTLS()
		t.Cleanup(s.Close)
		return s
	}
	good := serve(func(*x509.Certificate) {}, 0)
	older := serve(func(*x509.Certificate) {}, tls.VersionTLS12)
	plain := httptest.NewServer(mux)
	defer plain.Close()
	roots := save(t, "roots.pem", pemOf(certs().root.cert))
	other := save(t, "other.pem", pemOf(certs().other.cert))
	sent := save(t, "big", big)
	ask := func(roots, want, body string, args ...string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = t.TempDir()
		cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+roots, "SSL_CERT_DIR=/nonexistent")
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("%v: %s %v, want %s", args, got, err, want)
			return
		}
		if got, _ := os.ReadFile(filepath.Join(cmd.Dir, "body.bin")); string(got) != body {
			t.Errorf("%v: %d bytes %.40q, want %d", args, len(got), got, len(body))
		}
	}
	for _, s := range []*httptest.Server{good, older, plain} {
		ask(roots, "200", "Hello", "get", s.URL+"/hello")
		ask(roots, "200", "Hello", "get", strings.Replace(s.URL, "127.0.0.1", "localhost", 1)+"/a/moved")
		ask(roots, "200", string(big), "get", s.URL+"/big")
		ask(roots, "200", string(big), "get", s.URL+"/sized")
		ask(roots, "TooLong", "", "get", s.URL+"/huge")
		ask(roots, "200", "after", "get", s.URL+"/early")
		ask(roots, "Redirects", "", "get", s.URL+"/loop")
		ask(roots, "Timeout", "", "get", s.URL+"/slow")
		ask(roots, "CutOff", "", "get", s.URL+"/short")
		ask(roots, "200", "some text", "get", s.URL+"/open")
		ask(roots, "404", "404 page not found\n", "get", s.URL+"/none")
		ask(roots, "200", "", "head", s.URL+"/sized")
		ask(roots, "200", fmt.Sprintf("POSTtest%d true <nil>", len(big)), "post", s.URL+"/post", sent)
		ask(roots, "200", string(big), "post", s.URL+"/echo", sent)
		ask(roots, "403", "no", "post", s.URL+"/deaf", sent)
	}
	ask(roots, "CutOff", "", "get", good.URL+"/cut")
	ask(other, "Untrusted", "", "get", good.URL+"/hello")
	ask(roots, "BadLink", "", "get", "ftp://localhost/")
	ask(roots, "NoHost", "", "get", "http://no-such-name.invalid/")
	ask(roots, "Unreachable", "", "get", strings.Replace(plain.URL, "http:", "https:", 1)+"/hello")
	ask(roots, "Unreachable", "", "get", serve(func(*x509.Certificate) {}, tls.VersionTLS11).URL)
	ask(roots, "Untrusted", "", "get", serve(func(c *x509.Certificate) { c.IPAddresses = nil }, 0).URL)
	ask(roots, "Untrusted", "", "get", serve(func(c *x509.Certificate) { c.NotAfter = time.Unix(1710000000, 0) }, 0).URL)
	ask(roots, "Untrusted", "", "get", serve(func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} }, 0).URL)
}

// The keys that the library makes are what Go takes them for.
func TestRunMadeKeys(t *testing.T) {
	bin := buildMain(t, "../testdata/net/secure")
	dir := t.TempDir()
	cmd := exec.Command(bin, "keys")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for name, want := range map[string]string{
		"rsa": "RSA 2048", "p256": "EC P-256", "p384": "EC P-384", "p521": "EC P-521",
		"ed": "Ed25519", "seed": "Ed25519", "x25519": "X25519", "dh256": "EC P-256", "dh384": "EC P-384",
	} {
		read := func(kind string) []byte { return must(os.ReadFile(filepath.Join(dir, name+kind))) }
		k, err := x509.ParsePKCS8PrivateKey(read(".key"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, pub := "", any(nil)
		switch k := k.(type) {
		case *rsa.PrivateKey:
			got, pub = fmt.Sprintf("RSA %d", k.N.BitLen()), k.Public()
		case *ecdsa.PrivateKey:
			got, pub = "EC "+k.Curve.Params().Name, k.Public()
		case ed25519.PrivateKey:
			got, pub = "Ed25519", k.Public()
			if name == "seed" && !bytes.Equal(k.Seed(), bytes.Repeat([]byte{7}, 32)) {
				t.Errorf("the seed is %x", k.Seed())
			}
		case *ecdh.PrivateKey:
			got, pub = fmt.Sprint(k.Curve()), k.Public()
		}
		if der, err := x509.MarshalPKIXPublicKey(pub); got != want || err != nil || !bytes.Equal(der, read(".pub")) {
			t.Errorf("%s is %s: %v", name, got, err)
		}
	}
}
