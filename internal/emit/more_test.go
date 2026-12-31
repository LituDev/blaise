package emit_test

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	crand "crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/smtp"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// The library where it needs the system, against Go's.
func TestRunMore(t *testing.T) {
	bin := buildMain(t, "../testdata/net/more")
	for name, f := range map[string]func(*testing.T, string){
		"tree": moreTree, "facts": moreFacts, "who": moreWho, "zone": moreZone,
		"log": moreLog, "seal": moreSeal, "jar": moreJar, "mail": moreMail,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f(t, bin)
		})
	}
}

// runIn runs the program, which may fail, and gives what it printed.
func runIn(t *testing.T, dir, bin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState.ExitCode() != 1 {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return string(out)
}

func same(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
	}
}

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func moreTree(t *testing.T, bin string) {
	dir := t.TempDir()
	for i, name := range []string{"t/b", "t/a/x.go", "t/a/y.go", "t/a.b/z.go", "t/a-b/é.go", "t/empty/d/e/f", "keep/k", "t/gone/x/y", "t/gone/z"} {
		put(t, filepath.Join(dir, name), make([]byte, i*1000))
	}
	for link, to := range map[string]string{"t/away": "../keep", "t/gone/away": "../../keep", "t/lost": "nowhere"} {
		if err := os.Symlink(to, filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	const pattern = "t/*/[x-é]*.go"
	got := runIn(t, dir, bin, "tree", pattern)
	want := ""
	root := os.DirFS(dir)
	if err := fs.WalkDir(root, "t", func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case path == "t":
		case d.IsDir():
			want += "folder " + path + "\n"
		case d.Type() == fs.ModeSymlink:
			want += "link " + path + "\n"
		default:
			want += fmt.Sprintf("file %d %s\n", must(d.Info()).Size(), path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	found := must(fs.Glob(root, pattern))
	if len(found) != 4 {
		t.Fatalf("the pattern means %q", found)
	}
	same(t, "tree", strings.TrimPrefix(got, "folder t\n"), want+strings.Join(found, " ")+" \n")
	if _, err := os.Stat(filepath.Join(dir, "keep/k")); err != nil {
		t.Error("remove_all followed a link")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "t/new/a/f")); string(b) != "twelve bytes" {
		t.Errorf("%q %v", b, err)
	}
}

func moreFacts(t *testing.T, bin string) {
	dir := must(filepath.EvalSymlinks(t.TempDir()))
	put(t, filepath.Join(dir, "file"), make([]byte, 12345))
	i := must(os.Stat(filepath.Join(dir, "file")))
	cmd := exec.Command(bin, "facts", "file")
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()
	want := fmt.Sprintf("12345\n%d\n%d\nfalse\nfalse\n384\nfalse\ntrue\nfile\n%s\n%s\n%d\nFile(NotFound)\n",
		i.ModTime().UnixMilli(), i.Mode().Perm(), dir, must(os.Hostname()), cmd.Process.Pid)
	same(t, "facts", string(out), want)
}

func moreWho(t *testing.T, bin string) {
	u := must(user.Current())
	want := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%s\nUser(Unknown)\n", u.Uid, u.Gid, u.Username, u.Name, u.HomeDir, u.Uid)
	same(t, "who", runIn(t, t.TempDir(), bin, "who"), want)
}

func TestRunSignals(t *testing.T) {
	cmd := exec.Command(buildMain(t, "../testdata/net/signals"))
	out := bufio.NewReader(must(cmd.StdoutPipe()))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(30*time.Second, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	line := func(want string) {
		t.Helper()
		if got, err := out.ReadString('\n'); got != want+"\n" {
			t.Errorf("%q %v, want %s", got, err, want)
		}
	}
	line("Timeout")
	line("ready")
	line("0")
	start := time.Now()
	for _, s := range []struct {
		sig  syscall.Signal
		want string
	}{{syscall.SIGHUP, "1"}, {syscall.SIGINT, "2"}, {syscall.SIGQUIT, "3"}, {syscall.SIGTERM, "4"}} {
		time.Sleep(50 * time.Millisecond)
		if err := cmd.Process.Signal(s.sig); err != nil {
			t.Fatal(err)
		}
		line(s.want)
	}
	if err := cmd.Wait(); err != nil {
		t.Error(err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("a signal did not end a wait: %v", took)
	}
}

func moreZone(t *testing.T, bin string) {
	at := time.Now().Unix()
	for _, name := range []string{"UTC", "Europe/Paris", "America/New_York", "Asia/Kolkata", "local", "No/Place", "../etc/passwd"} {
		load := name
		if name == "local" {
			load = "Local"
		}
		want := "Zone(NotFound)\n"
		if loc, err := time.LoadLocation(load); err == nil {
			zone, offset := time.Unix(at, 0).In(loc).Zone()
			want = fmt.Sprintf("%d\n%s\n%s\n", offset, zone, time.Unix(at, 0).In(loc).Format("-07:00"))
		}
		same(t, name, runIn(t, t.TempDir(), bin, "zone", name, strconv.FormatInt(at, 10)), want)
	}
}

func moreLog(t *testing.T, bin string) {
	for _, text := range []string{"", "plain", "a \"b\"\\\n\r\t\x00\x1f\x7f é 😀 </script> \u2028", "bad \xff\xfe utf\xc3"} {
		dir := t.TempDir()
		put(t, filepath.Join(dir, "in"), []byte(text))
		out := runIn(t, dir, bin, "log", "in")
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil || strings.Count(out, "\n") != 1 {
			t.Errorf("%q: %v\n%s", text, err, out)
			continue
		}
		text = strings.ToValidUTF8(text, "\ufffd")
		at, err := time.Parse(time.RFC3339, fmt.Sprint(got["time"]))
		if err != nil || time.Since(at).Abs() > time.Minute {
			t.Error(at, err)
		}
		want := map[string]any{
			"time": got["time"], "level": "ERROR", "msg": text, "bool": false,
			text: map[string]any{"int": -9007199254740991.0, "float": 0.1, "empty": map[string]any{}},
		}
		if fmt.Sprintf("%q", got) != fmt.Sprintf("%q", want) {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// newOpenSSL says whether the OpenSSL here has ML-KEM and ML-DSA, as those from 3.5 on do.
// Ubuntu 24.04's does not.
func newOpenSSL() bool {
	v, err := exec.Command("pkg-config", "--modversion", "openssl").Output()
	var major, minor int
	if _, bad := fmt.Sscanf(string(v), "%d.%d", &major, &minor); err != nil || bad != nil {
		return true // the test that needs it says what is wrong
	}
	return major > 3 || major == 3 && minor >= 5
}

func moreSeal(t *testing.T, bin string) {
	priv := must(ecdh.X25519().GenerateKey(crand.Reader))
	key := must(hpke.NewDHKEMPrivateKey(priv))
	for _, size := range []int{0, 1, 1000, 100000} {
		dir := t.TempDir()
		path := func(name string) string { return filepath.Join(dir, name) }
		plain := bytes.Repeat([]byte{'p'}, size)
		put(t, path("public"), must(x509.MarshalPKIXPublicKey(priv.PublicKey())))
		put(t, path("key"), must(x509.MarshalPKCS8PrivateKey(priv)))
		put(t, path("plain"), plain)
		put(t, path("other"), must(hpke.Seal(key.PublicKey(), hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("for a test"), plain)))
		small, large := must(mlkem.GenerateKey768()), must(mlkem.GenerateKey1024())
		put(t, path("kem"), small.EncapsulationKey().Bytes())
		if size > 1 {
			put(t, path("kem"), large.EncapsulationKey().Bytes())
		}
		says := "Forged\n"
		if !newOpenSSL() {
			says += "Kem(Unsupported)\n"
		}
		same(t, "seal", runIn(t, dir, bin, "seal"), says)
		read := func(name string) []byte { return must(os.ReadFile(path(name))) }
		if got, err := hpke.Open(key, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("for a test"), read("sealed")); err != nil || !bytes.Equal(got, plain) {
			t.Errorf("Go opens %d bytes: %v", len(got), err)
		}
		if got := read("opened"); !bytes.Equal(got, plain) {
			t.Errorf("Blaise opens %d bytes", len(got))
		}
		if !newOpenSSL() {
			continue
		}
		secret, err := small.Decapsulate(read("sent"))
		if size > 1 {
			secret, err = large.Decapsulate(read("sent"))
		}
		if err != nil || !bytes.Equal(secret, read("secret")) {
			t.Error("another secret", err)
		}
	}
}

// moreJar has both jars take the same cookies and compares what they send.
func moreJar(t *testing.T, bin string) {
	r := rand.New(rand.NewPCG(3, 4))
	pick := func(xs ...string) string { return xs[r.IntN(len(xs))] }
	link := func() string {
		return pick("http", "https", "https", "HTTP", "ftp") + "://" +
			pick("a.example.org", "example.org", "b.a.example.org", "A.Example.org", "example.org.", "ample.org", "localhost", "127.0.0.1", "[::1]", "org", "example.org:8080") +
			pick("", "/", "/a", "/a/", "/a/b", "/a/b/c", "/ab", "/a?q=/x/y")
	}
	var in, want strings.Builder
	for range 400 {
		synctest.Test(t, func(*testing.T) {
			jar := must(cookiejar.New(nil))
			in.WriteString("\n")
			for range 25 {
				time.Sleep(time.Duration(r.IntN(4000)) * time.Millisecond)
				at := link()
				u := must(url.Parse(at))
				now := time.Now().UnixMilli()
				if r.IntN(2) == 0 {
					fmt.Fprintf(&in, "C %014d %s\n", now, at)
					var all []string
					for _, c := range jar.Cookies(u) {
						all = append(all, c.String())
					}
					want.WriteString(strings.Join(all, "; ") + "\n")
					continue
				}
				c := pick("a", "b", "c") + "=" + strconv.Itoa(r.IntN(100))
				c += pick("", "", "; Path=/", "; Path=/a", "; Path=/a/", "; path=x", "; Path=/a/b")
				c += pick("", "", "; Domain=example.org", "; Domain=.example.org", "; domain=A.example.org", "; Domain=org", "; Domain=localhost", "; Domain=127.0.0.1", "; Domain=other.org", "; Domain=.", "; Domain=example.org.")
				c += pick("", "", "; Max-Age=5", "; Max-Age=0", "; Max-Age=-1", "; Max-Age=100", "; Expires="+time.Now().Add(time.Duration(r.IntN(20)-5)*time.Second).UTC().Format(http.TimeFormat))
				c += pick("", "", "; Secure", "; HttpOnly")
				fmt.Fprintf(&in, "S %014d %s\n%s\n", now, at, c)
				if got, err := http.ParseSetCookie(c); err == nil {
					// Go lets a server set a cookie for all of org without a list.
					if d := strings.TrimPrefix(got.Domain, "."); d != "org" || u.Hostname() == "org" {
						jar.SetCookies(u, []*http.Cookie{got})
					}
				}
			}
		})
	}
	dir := t.TempDir()
	put(t, filepath.Join(dir, "in"), []byte(in.String()))
	got := strings.Split(runIn(t, dir, bin, "jar", "in"), "\n")
	wants := strings.Split(want.String(), "\n")
	if len(got) != len(wants) {
		t.Fatalf("%d answers, want %d: %.200q", len(got), len(wants), got)
	}
	bad, some := 0, 0
	for i := range got {
		if got[i] != wants[i] {
			if bad++; bad < 6 {
				t.Errorf("answer %d: %s, want %s%s", i, got[i], wants[i], jarStory(in.String(), i))
			}
		}
		if wants[i] != "" {
			some++
		}
	}
	if bad > 0 || some < len(got)/20 {
		t.Errorf("%d of %d differ, %d were not empty", bad, len(got), some)
	}
}

// mailServer takes one mail, and gives all that was said to it.
type mailServer struct {
	offers  string
	refuse  string
	conf    *tls.Config
	secure  bool
	inject  bool
	silent  bool
	hangsUp bool
}

func (m mailServer) serve(t *testing.T) (port string, said func() string) {
	l := must(net.Listen("tcp", "127.0.0.1:0"))
	t.Cleanup(func() { _ = l.Close() })
	all := make(chan string, 4)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			all <- m.talk(c)
		}
	}()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port), func() string {
		select {
		case s := <-all:
			return s
		case <-time.After(10 * time.Second):
			return "nothing"
		}
	}
}

func (m mailServer) talk(c net.Conn) string {
	var said strings.Builder // of 30000 lines
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(8 * time.Second))
	if m.secure {
		c = tls.Server(c, m.conf)
	}
	if m.silent {
		_, _ = c.Read(make([]byte, 1))
		return ""
	}
	in := bufio.NewReader(c)
	say := func(s string) { _, _ = fmt.Fprint(c, s+"\r\n") }
	say("220-hello\r\n220 there")
	body := false
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return said.String()
		}
		said.WriteString(line)
		word := strings.ToUpper(strings.TrimSpace(strings.SplitN(line, " ", 2)[0]))
		switch {
		case body:
			if line == ".\r\n" {
				body = false
				say("250 taken")
			}
		case m.refuse != "" && strings.HasPrefix(line, m.refuse):
			say("550 no")
		case m.hangsUp && word == "MAIL":
			return said.String()
		case word == "EHLO":
			say("250-me\r\n" + m.offers + "250 SIZE 1000000")
		case word == "STARTTLS":
			if m.inject {
				say("220 go\r\n250 injected")
			} else {
				say("220 go")
			}
			s := tls.Server(c, m.conf)
			if s.Handshake() != nil {
				return said.String()
			}
			c, in = s, bufio.NewReader(s)
			m.offers = strings.ReplaceAll(m.offers, "250-STARTTLS\r\n", "250-AUTH LOGIN PLAIN\r\n")
		case word == "AUTH":
			say("235 welcome")
		case word == "DATA":
			body = true
			say("354 go on")
		case word == "QUIT":
			say("221 bye")
			return said.String()
		default:
			say("250 fine")
		}
	}
}

func moreMail(t *testing.T, bin string) {
	leaf := hostCert(signers()[3], func(*x509.Certificate) {})
	conf := &tls.Config{Certificates: []tls.Certificate{{
		Certificate: [][]byte{leaf.cert.Raw, certs().middle.cert.Raw}, PrivateKey: leaf.key.key,
	}}}
	roots := save(t, "roots.pem", pemOf(certs().root.cert))
	other := save(t, "other.pem", pemOf(certs().other.cert))
	pool := x509.NewCertPool()
	pool.AddCert(certs().root.cert)
	message := "Subject: hi\r\n\r\n.dot\r\n..\r\nlast\nline" + strings.Repeat("\r\nmuch text here", 30000)
	mail := save(t, "mail", []byte(message))
	send := func(roots, port, line, user, from string, to ...string) string {
		cmd := exec.Command(bin, append([]string{"mail", "localhost", port, line, user, "secret", from, mail}, to...)...)
		cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+roots, "SSL_CERT_DIR=/nonexistent")
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	const plain, start = "250-8BITMIME\r\n", "250-STARTTLS\r\n250-8BITMIME\r\n"
	// What Go says to the same servers.
	goSays := func(m mailServer, user string, to ...string) string {
		port, said := m.serve(t)
		c := must(smtp.Dial("127.0.0.1:" + port))
		defer func() { _ = c.Close() }()
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: "localhost", RootCAs: pool}); err != nil {
				t.Fatal(err)
			}
		}
		if user != "" {
			if err := c.Auth(smtp.PlainAuth("", user, "secret", "127.0.0.1")); err != nil {
				t.Fatal(err)
			}
		}
		if err := c.Mail("me@example.org"); err != nil {
			t.Fatal(err)
		}
		for _, one := range to {
			if err := c.Rcpt(one); err != nil {
				t.Fatal(err)
			}
		}
		w := must(c.Data())
		if _, err := w.Write([]byte(message)); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		_ = c.Quit()
		return said()
	}
	for _, c := range []struct {
		line, user string
		m          mailServer
	}{
		{"plain", "", mailServer{offers: plain}},
		{"plain", "me", mailServer{offers: plain + "250-AUTH PLAIN\r\n"}},
		{"start", "", mailServer{offers: start, conf: conf}},
		{"start", "me", mailServer{offers: start, conf: conf}},
	} {
		port, said := c.m.serve(t)
		same(t, "mail", send(roots, port, c.line, c.user, "me@example.org", "a@example.org", "b@example.org"), "sent")
		same(t, c.line+c.user, said(), goSays(c.m, c.user, "a@example.org", "b@example.org"))
	}
	port, _ := mailServer{secure: true, conf: conf}.serve(t)
	same(t, "secure", send(roots, port, "tls", "me", "", "a@example.org"), "sent")
	for _, c := range []struct {
		want, roots, line, to string
		m                     mailServer
	}{
		{"Untrusted", other, "tls", "a@b", mailServer{secure: true, conf: conf}},
		{"Untrusted", other, "start", "a@b", mailServer{offers: start, conf: conf}},
		{"Insecure", roots, "start", "a@b", mailServer{offers: plain}},
		{"Malformed", roots, "start", "a@b", mailServer{offers: start, conf: conf, inject: true}},
		{"Denied", roots, "plain", "a@b", mailServer{refuse: "AUTH"}},
		{"Refused", roots, "plain", "a@b", mailServer{refuse: "RCPT TO:<a@b>"}},
		{"Refused", roots, "plain", "a@b", mailServer{refuse: "DATA"}},
		{"sent", roots, "plain", "a@b", mailServer{refuse: "EHLO"}},
		{"CutOff", roots, "plain", "a@b", mailServer{hangsUp: true}},
		{"Timeout", roots, "plain", "a@b", mailServer{silent: true}},
		{"BadAddress", roots, "plain", "a@b>\r\nRCPT TO:<c@d", mailServer{}},
	} {
		port, _ := c.m.serve(t)
		same(t, fmt.Sprintf("%+v", c), send(c.roots, port, c.line, "me", "x@y", "ok@b", c.to), c.want)
	}
}

// jarStory is what led to an answer of the jar.
func jarStory(in string, n int) string {
	story := ""
	for l := range strings.Lines(in) {
		if story += l; l == "\n" {
			story = l
		}
		if l[0] == 'C' {
			if n--; n < 0 {
				break
			}
		}
	}
	return story
}
