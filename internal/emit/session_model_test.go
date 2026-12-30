package emit_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a server is to say to a request: the model that its answers are held against.
type said struct {
	code int
	body string
	last bool // it says that the connection ends with it
	cut  bool // it ends before it is whole
}

// asked is a request as a server of the model sees it.
type asked struct {
	method, path, body string
	coded, expects     bool // its body is in chunks; it waits to hear that it may send it
	old, last          bool // it is HTTP/1.0; it says that it is the last
	size               int  // of all of it, in bytes
}

// A served is a program with a session, and what it is to say. ends is for an answer
// after which the connection is closed though it did not say so.
type served struct {
	dir   string
	room  int // of its session
	paths []string
	says  func(q asked) (a said, ends bool)
}

var (
	wholes   = served{"../testdata/net/serve", 32768, []string{"/", "/echo", "/echo", "/echo", "/forgotten", "/none"}, saysWhole}
	inPieces = served{"../testdata/net/pieces", 4096, []string{"/", "/whole", "/echo", "/echo", "/echo", "/count", "/count", "/half", "/ignored",
		"/length", "/stop", "/short", "/over", "/forgotten", "/none"}, saysPieces}
)

// pathOf is the target without its query, and without the host of a full link.
func pathOf(target string) string {
	path, _, _ := strings.Cut(target, "?")
	if scheme, rest, ok := strings.Cut(path, "://"); ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https")) {
		_, path, _ = strings.Cut(rest, "/")
		path = "/" + path
	}
	return path
}

func saysWhole(q asked) (said, bool) {
	a := said{code: 200, last: q.last}
	switch q.path {
	case "/":
		a.body = "Hello, World!"
	case "/echo", "/whole":
		a.body = q.body
	case "/forgotten":
		a.code = 500
	default:
		a.code, a.body = 404, "there is nothing here\n"
	}
	if q.method == http.MethodHead {
		a.body = ""
	}
	return a, a.last
}

func saysPieces(q asked) (said, bool) {
	a := said{code: 200, last: q.last}
	ends := false
	// What is left of the body when the answer begins: it is read away, or is too much.
	large := len(q.body) > 1<<16+1000
	left := func(heard bool) {
		a.last = a.last || !heard && q.expects && (len(q.body) > 0 || q.coded) || large && !q.coded
		ends = large
	}
	// An answer that is not finished; to a HEAD nobody sees that.
	stops := func(body string) {
		left(false)
		a.body, a.cut, ends = body, true, true
	}
	switch q.path {
	case "/echo":
		a.body = q.body
		a.last = a.last || q.old || large && !q.coded
	case "/count":
		sum := 0
		for _, x := range []byte(q.body) {
			sum += int(x)
		}
		a.body = fmt.Sprint(len(q.body), sum)
	case "/half":
		left(true)
		a.body = "half"
	case "/ignored":
		left(false)
		a.body = "ignored"
	case "/length":
		left(false)
		a.body = strings.Repeat("0123456789", 1000)
	case "/stop":
		stops("some")
		if q.old { // which has no way to tell
			a.last, a.cut = true, false
		}
	case "/short":
		stops("12345")
	case "/over":
		stops("")
	default:
		if q.size > 4096 { // the room of that session
			return said{code: 413, last: true}, true
		}
		return saysWhole(q)
	}
	if q.method == http.MethodHead {
		a.body, a.cut = "", false
	}
	return a, ends || a.last
}

// talk is one connection's requests, one behind another, and what is said to them.
type talk struct {
	raw   []byte
	heads []bool // of the answers, which are to a HEAD
	want  []said
}

func anyCase(r *rand.Rand, s string) string {
	b := []byte(s)
	for i := range b {
		if r.IntN(3) == 0 {
			b[i] = bytes.ToUpper(b[i : i+1])[0]
		}
	}
	return string(b)
}

func inChunks(r *rand.Rand, body string) string {
	var b strings.Builder
	for len(body) > 0 {
		n := 1 + r.IntN(min(len(body), 1+r.IntN(3000)))
		size := fmt.Sprintf([]string{"%x", "%X", "000%x"}[r.IntN(3)], n)
		b.WriteString(size + []string{"", ";a=b", ";a=\"x y\""}[r.IntN(3)] + "\r\n" + body[:n] + "\r\n")
		body = body[n:]
	}
	b.WriteString([]string{"0", "000", "0;end"}[r.IntN(3)] + "\r\n")
	if r.IntN(4) == 0 {
		b.WriteString("X-Sum: 1\r\nContent-Length: 7\r\n")
	}
	return b.String() + "\r\n"
}

// good adds a request that is to be answered, and reports whether the connection ends
// with that.
func (k *talk) good(r *rand.Rand, v served, last bool) bool {
	method := []string{"GET", "GET", "HEAD", "POST", "PUT", "HOLD", "H", "OPTIONS"}[r.IntN(8)]
	path := v.paths[r.IntN(len(v.paths))] + []string{"", "", "?", "?a=/echo&b", "?a?b"}[r.IntN(5)]
	if r.IntN(8) == 0 {
		path = []string{"http://x", "HTTP://x:80", "https://a.org"}[r.IntN(3)] + path
	}
	version := "1.1"
	lines := []string{"host:" + []string{"", " ", "\t "}[r.IntN(3)] + "x" + []string{"", " "}[r.IntN(2)]}
	if r.IntN(6) == 0 {
		version = "1.0"
	}
	switch {
	case last && version == "1.1":
		lines = append(lines, []string{"connection: close", "connection: x, Close", "connection: keep-alive , close"}[r.IntN(3)])
	case !last && version == "1.0":
		lines = append(lines, "connection: Keep-Alive")
	}
	for range r.IntN(4) {
		lines = append(lines, []string{"x-a: b", "x-empty:", "x-content-length: 9", "x-long: " + strings.Repeat("y", r.IntN(500)), "accept: */*", "cookie: a=b; c=d"}[r.IntN(6)])
	}
	body, sent := "", ""
	coded, expects := false, false
	if r.IntN(2) == 0 {
		body = strings.Repeat(string(rune('a'+r.IntN(26)))+"GET / HTTP/1.1\r\n\r\n0\r\n\r\n", 600)[:[]int{0, 1, 30, r.IntN(300), r.IntN(14000)}[r.IntN(5)]]
		if v.room == inPieces.room && r.IntN(12) == 0 {
			body = strings.Repeat(body+"a body that no session keeps", 200000/(len(body)+28))
		}
		if version == "1.1" && r.IntN(2) == 0 {
			coded = true
			lines = append(lines, "transfer-encoding: "+anyCase(r, "chunked"))
			sent = inChunks(r, body)
		} else {
			lines = append(lines, fmt.Sprintf("content-length: %d", len(body)))
			sent = body
		}
		if version == "1.1" && r.IntN(4) == 0 {
			expects = true
			lines = append(lines, "expect: 100-continue")
		}
	}
	r.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
	var b strings.Builder
	if len(k.raw) > 0 && r.IntN(8) == 0 {
		b.WriteString("\r\n") // some clients do, after a body
	}
	b.WriteString(method + " " + path + " HTTP/" + version + "\r\n")
	for _, l := range lines {
		name, value, _ := strings.Cut(l, ":")
		b.WriteString(anyCase(r, name) + ":" + value + "\r\n")
	}
	raw := b.String() + "\r\n" + sent
	k.raw = append(k.raw, raw...)
	want, ends := v.says(asked{method, pathOf(path), body, coded, expects, version == "1.0", last, len(raw)})
	k.want, k.heads = append(k.want, want), append(k.heads, method == "HEAD")
	return ends
}

// bad requests, each of which is refused, and ends the connection: most are those
// that two servers could read in two ways.
var badRequests = func() map[string]int {
	const post = "POST /echo HTTP/1.1\r\nHost: x\r\n"
	const coded = post + "Transfer-Encoding: chunked\r\n\r\n"
	return map[string]int{
		post + "Content-Length: 3\r\nContent-Length: 4\r\n\r\nabcd":                     400,
		post + "Content-Length: 3\r\nContent-Length: 03\r\n\r\nabc":                     400,
		post + "Content-Length: 3, 3\r\n\r\nabc":                                        400,
		post + "Content-Length: +3\r\n\r\nabc":                                          400,
		post + "Content-Length: -3\r\n\r\nabc":                                          400,
		post + "Content-Length: 0x3\r\n\r\nabc":                                         400,
		post + "Content-Length: 3 3\r\n\r\nabc":                                         400,
		post + "Content-Length:\r\n\r\nabc":                                             400,
		post + "Content-Length : 3\r\n\r\nabc":                                          400,
		post + "Content-Length: 18446744073709551619\r\n\r\nabc":                        400,
		post + "Content-Length: 3\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n":       400,
		post + "Transfer-Encoding: chunked\r\nContent-Length: 3\r\n\r\n0\r\n\r\n":       400,
		post + "Transfer-Encoding : chunked\r\n\r\n0\r\n\r\n":                           400,
		post + "Transfer-Encoding: gzip, chunked\r\n\r\n0\r\n\r\n":                      400,
		post + "Transfer-Encoding: chunked, chunked\r\n\r\n0\r\n\r\n":                   400,
		post + "Transfer-Encoding: xchunked\r\n\r\n0\r\n\r\n":                           400,
		post + "Transfer-Encoding: chunked\r\nTransfer-Encoding: x\r\n\r\n0\r\n\r\n":    400,
		post + "Transfer-Encoding: identity\r\n\r\n0\r\n\r\n":                           400,
		post + "Transfer-Encoding: \x0bchunked\r\n\r\n0\r\n\r\n":                        400,
		"POST /echo HTTP/1.0\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n": 400,
		coded + "0x3\r\nabc\r\n0\r\n\r\n":                                               400,
		coded + "+3\r\nabc\r\n0\r\n\r\n":                                                400,
		coded + "-1\r\nabc\r\n0\r\n\r\n":                                                400,
		coded + "\r\nabc\r\n0\r\n\r\n":                                                  400,
		coded + "3;" + strings.Repeat("a", 4095) + "\r\nabc\r\n0\r\n\r\n":               400,
		coded + "g\r\nabc\r\n0\r\n\r\n":                                                 400,
		coded + "3\r\nabcd\r\n0\r\n\r\n":                                                400,
		coded + "10000000000000003\r\nabc\r\n0\r\n\r\n":                                 400,
		"GET / HTTP/1.1\r\n\r\n":                                                        400,
		"GET / HTTP/1.1\r\nHost: x\r\nHost: x\r\n\r\n":                                  400,
		"GET / HTTP/1.1\r\n Host: x\r\n\r\n":                                            400,
		"GET / HTTP/1.1\r\nHost: x\r\nA: b\r\n c\r\n\r\n":                               400,
		"GET / HTTP/1.1\r\nHost: x\r\nA\r\n\r\n":                                        400,
		"GET / HTTP/1.1\r\nHost: x\r\n: b\r\n\r\n":                                      400,
		"GET / HTTP/1.1\r\nHost: x\r\nA: b\x00c\r\n\r\n":                                400,
		"GET / HTTP/1.1\r\nHost: x\r\nA: b\rc\r\n\r\n":                                  400,
		"GET / HTTP/1.1\r\nHost: x\r\nA(: b\r\n\r\n":                                    400,
		"GET  / HTTP/1.1\r\nHost: x\r\n\r\n":                                            400,
		"GET /  HTTP/1.1\r\nHost: x\r\n\r\n":                                            400,
		"GET /a b HTTP/1.1\r\nHost: x\r\n\r\n":                                          400,
		" GET / HTTP/1.1\r\nHost: x\r\n\r\n":                                            400,
		"G@T / HTTP/1.1\r\nHost: x\r\n\r\n":                                             400,
		"GET / HTTP/1.1 \r\nHost: x\r\n\r\n":                                            400,
		"GET / HTTP/11\r\nHost: x\r\n\r\n":                                              400,
		"GET / http/1.1\r\nHost: x\r\n\r\n":                                             400,
		"GET /\r\nHost: x\r\n\r\n":                                                      400,
		"\x16\x03\x01\x02\x00\x01\x00\r\n\r\n":                                          400,
		"GET / HTTP/1.1\r\nHost: x\r\n" + strings.Repeat("A: b\r\n", 64) + "\r\n":       413,
		"GET /" + strings.Repeat("a", wholes.room) + " HTTP/1.1\r\nHost: x\r\n\r\n":     413,
		post + "Content-Length: 40000\r\n\r\nabc":                                       413,
		coded + strings.Repeat("1\r\na\r\n", 6000) + "0\r\n\r\n":                        413,
	}
}()

// converse sends raw, cut in pieces as r says (whole for nil), says that no more
// comes, and gives the answers until the server closes.
func converse(addr string, r *rand.Rand, raw []byte, head func(i int) bool) ([]said, error) {
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return nil, err
	}
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() {
		pauses := 0
		for rest := raw; len(rest) > 0; {
			n := len(rest)
			if r != nil {
				n = 1 + r.IntN(min(n, []int{1, 3, 40, 3000}[r.IntN(4)]))
			}
			if _, err := c.Write(rest[:n]); err != nil {
				return // it was refused, and does not hear the rest
			}
			rest = rest[n:]
			if r != nil && pauses < 40 && r.IntN(4) == 0 {
				pauses++
				time.Sleep(time.Duration(r.IntN(1500)) * time.Microsecond)
			}
		}
		_ = c.(*net.TCPConn).CloseWrite()
	})
	in := bufio.NewReader(c)
	var all []said
	for {
		if _, err := in.Peek(1); err == io.EOF {
			return all, nil
		}
		method := "GET"
		if head(len(all)) {
			method = "HEAD"
		}
		resp, err := http.ReadResponse(in, &http.Request{Method: method})
		if err != nil {
			return all, fmt.Errorf("answer %d: %w", len(all), err)
		}
		body, err := io.ReadAll(resp.Body)
		cut := errors.Is(err, io.ErrUnexpectedEOF)
		if err != nil && !cut {
			return all, fmt.Errorf("the body of answer %d: %w", len(all), err)
		}
		if resp.StatusCode == http.StatusContinue {
			continue
		}
		if _, err := http.ParseTime(resp.Header.Get("Date")); err != nil {
			return all, fmt.Errorf("answer %d has the headers %v", len(all), resp.Header)
		}
		all = append(all, said{resp.StatusCode, string(body), resp.Close, cut})
	}
}

func sameTalk(a, b []said) string {
	for i := range max(len(a), len(b)) {
		if i >= len(a) || i >= len(b) || a[i] != b[i] {
			show := func(xs []said) string {
				if i >= len(xs) {
					return "nothing"
				}
				return fmt.Sprintf("%d with %d bytes %.40q, last %v, cut %v", xs[i].code, len(xs[i].body), xs[i].body, xs[i].last, xs[i].cut)
			}
			return fmt.Sprintf("answer %d of %d is %s, want %s", i, len(a), show(a), show(b))
		}
	}
	return ""
}

// inTurns runs f for each seed, some at a time.
func inTurns(t *testing.T, seeds int, f func(seed uint64, r *rand.Rand)) {
	var wg sync.WaitGroup
	next := make(chan uint64)
	for range 12 {
		wg.Go(func() {
			for seed := range next {
				f(seed, rand.New(rand.NewPCG(seed, 7)))
			}
		})
	}
	for seed := range seeds {
		if t.Failed() {
			break
		}
		next <- uint64(seed)
	}
	close(next)
	wg.Wait()
}

// Conversations made by chance: requests of every form one behind another, cut
// anywhere, and then the end, half a request, or one that is refused. The answers
// have to be those of the model, no more and no fewer.
func TestRunSessionModel(t *testing.T) {
	addr := startServer(t, buildMain(t, wholes.dir))
	t.Run("refused", func(t *testing.T) {
		for raw, code := range badRequests {
			// What follows is not to be taken for a request.
			got, err := converse(addr, nil, []byte(raw+"GET / HTTP/1.1\r\nHost: x\r\n\r\n"), func(int) bool { return false })
			if diff := sameTalk(got, []said{{code: code, body: "", last: true}}); err != nil || diff != "" {
				t.Errorf("%.90q: %s %v", raw, diff, err)
			}
		}
	})
	// The longest line of a chunk, whole and cut before its end.
	t.Run("line", func(t *testing.T) {
		raw := "POST /echo HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\n\r\n3;" + strings.Repeat("a", 4094) + "\r\nabc\r\n0\r\n\r\n"
		for seed := range uint64(20) {
			got, err := converse(addr, rand.New(rand.NewPCG(seed, 7)), []byte(raw), func(int) bool { return false })
			if diff := sameTalk(got, []said{{code: 200, body: "abc", last: false}}); err != nil || diff != "" {
				t.Errorf("seed %d: %s %v", seed, diff, err)
			}
		}
	})
	t.Run("full", func(t *testing.T) {
		for _, coded := range []bool{false, true} {
			for over := range 2 {
				head, size, tail := "POST /echo HTTP/1.1\r\nHost: x\r\nContent-Length: 32000\r\nX: ", 32000, ""
				if coded {
					head, tail = "POST /echo HTTP/1.1\r\nHost: x\r\nTransfer-Encoding: chunked\r\nX: ", "\r\n0\r\n\r\n"
				}
				body := strings.Repeat("b", size)
				sent := body + tail
				if coded {
					sent = "7d00\r\n" + sent
				}
				raw := head + strings.Repeat("x", wholes.room+over-len(head)-4-len(sent)) + "\r\n\r\n" + sent
				want := []said{{code: 200, body: body, last: false}, {code: 200, body: "Hello, World!", last: false}}
				if over > 0 {
					want = []said{{code: 413, body: "", last: true}}
				}
				got, err := converse(addr, nil, []byte(raw+"GET / HTTP/1.1\r\nHost: x\r\n\r\n"), func(int) bool { return false })
				if diff := sameTalk(got, want); err != nil || diff != "" {
					t.Errorf("chunks %v, %d too many: %s %v", coded, over, diff, err)
				}
			}
		}
	})
	t.Run("random", func(t *testing.T) { randomTalks(t, wholes, addr) })
	t.Run("damaged", func(t *testing.T) { damagedTalks(t, wholes, addr) })
}

// The same with a server that keeps little of a request, answers in pieces, and stops
// in the middle by chance: what it left must not be taken for the next request.
func TestRunSessionPieces(t *testing.T) {
	addr := startServer(t, buildMain(t, inPieces.dir))
	t.Run("random", func(t *testing.T) { randomTalks(t, inPieces, addr) })
	t.Run("damaged", func(t *testing.T) { damagedTalks(t, inPieces, addr) })
}

func randomTalks(t *testing.T, v served, addr string) {
	var bad []string
	for raw := range badRequests {
		// A fault in a body is found when that is read, which is another answer.
		if v.room == wholes.room || !strings.Contains(raw, "chunked\r\n\r\n") && !strings.Contains(raw, "40000") {
			bad = append(bad, raw)
		}
	}
	// A map has no order, and a seed is to say the same each time.
	slices.Sort(bad)
	inTurns(t, 600, func(seed uint64, r *rand.Rand) {
		var k talk
		ended := false
		for range r.IntN(12) {
			if ended = k.good(r, v, false); ended {
				break
			}
		}
		how := r.IntN(4)
		if how == 0 && !ended {
			ended = k.good(r, v, true)
		}
		switch {
		case ended: // what follows is not to be heard
			var after talk
			after.good(r, v, false)
			k.raw = append(k.raw, after.raw...)
		case how == 1:
			raw := bad[r.IntN(len(bad))]
			k.raw = append(k.raw, raw...)
			k.want, k.heads = append(k.want, said{code: badRequests[raw], last: true}), append(k.heads, false)
		case how == 2 && v.room == wholes.room:
			var half talk
			half.good(r, v, false)
			k.raw = append(k.raw, half.raw[:r.IntN(len(half.raw))]...)
		}
		got, err := converse(addr, r, k.raw, func(i int) bool { return i < len(k.heads) && k.heads[i] })
		if diff := sameTalk(got, k.want); err != nil || diff != "" {
			t.Errorf("seed %d: %s %v", seed, diff, err)
		}
	})
}

// Damaged conversations. How the bytes are cut must not change what is said, and where
// Go reads a request too, it has to be the same one.
func damagedTalks(t *testing.T, v served, addr string) {
	inTurns(t, 600, func(seed uint64, r *rand.Rand) {
		var k talk
		for range 1 + r.IntN(5) {
			if k.good(r, v, false) {
				break
			}
		}
		// No HEAD: once it is damaged nobody knows which answer has no body.
		raw := damage(r, bytes.ReplaceAll(k.raw, []byte("HEAD "), []byte("HOLD ")))
		model, known := goReads(raw, v)
		head := func(int) bool { return false }
		whole, err := converse(addr, nil, raw, head)
		if err != nil {
			t.Errorf("seed %d whole: %v", seed, err)
			return
		}
		cut, err := converse(addr, r, raw, head)
		if diff := sameTalk(cut, whole); err != nil || diff != "" {
			t.Errorf("seed %d cut: %s %v\n%.600q", seed, diff, err, raw)
		}
		for i, one := range whole {
			if one.code == 400 || one.code == 413 || i >= len(model) && !known {
				break
			}
			if i >= len(model) {
				t.Errorf("seed %d: answer %d is to what Go does not read: %d %.40q\n%.600q", seed, i, one.code, one.body, raw)
				break
			}
			if one.cut && !model[i].cut && strings.HasPrefix(model[i].body, one.body) {
				break // a fault in the body that Go passes over
			}
			if diff := sameTalk(whole[i:i+1], model[i:i+1]); diff != "" {
				t.Errorf("seed %d, request %d: %s\n%.600q", seed, i, diff, raw)
				break
			}
		}
	})
}

func damage(r *rand.Rand, raw []byte) []byte {
	raw = slices.Clone(raw)
	for range 1 + r.IntN(3) {
		at := r.IntN(len(raw))
		if r.IntN(2) == 0 { // near the start of a line, where it matters
			if i := bytes.IndexByte(raw[at:], '\n'); i >= 0 {
				at = min(at+i+r.IntN(20), len(raw)-1)
			}
		}
		end := min(at+1+r.IntN(1+r.IntN(30)), len(raw))
		some := []string{"\r", "\n", "\r\n", " ", "\t", ":", ",", ";", "0", "9", "f", "\x00", "\x7f", "\xff", "\r\n\r\n", "HTTP/1.0", "Content-Length: 1\r\n", "Transfer-Encoding: chunked\r\n"}[r.IntN(18)]
		switch r.IntN(4) {
		case 0:
			raw = slices.Delete(raw, at, end)
		case 1:
			raw = slices.Insert(raw, at, []byte(some)...)
		case 2:
			raw = slices.Replace(raw, at, at+1, []byte(some)...)
		case 3:
			raw = slices.Insert(raw, at, slices.Clone(raw[at:end])...)
		}
		if len(raw) == 0 {
			return []byte("\r\n")
		}
	}
	return raw
}

// goReads gives the requests that Go finds in raw, as the model answers them.
// Go takes no white space between the size of a chunk and its extension, which RFC
// 9112 7.1.1 asks for.
var blankBeforeExt = regexp.MustCompile(`(?i)[0-9a-f][ \t]+;`)

// A target that Go cannot read is a path like any other here, and ends what is known.
func goReads(raw []byte, v served) (all []said, known bool) {
	r := bytes.NewReader(raw)
	in := bufio.NewReader(r)
	for {
		from := r.Len() + in.Buffered()
		// An empty line before a request is passed over, as RFC 9112 2.2 asks.
		if b, _ := in.Peek(2); len(b) > 0 && b[0] == '\n' {
			_, _ = in.Discard(1)
		} else if string(b) == "\r\n" {
			_, _ = in.Discard(2)
		}
		q, err := http.ReadRequest(in)
		if err != nil {
			var target *url.Error
			return all, !errors.As(err, &target)
		}
		body, err := io.ReadAll(q.Body)
		if err != nil {
			// A page in pieces may answer before it sees what is wrong with the body.
			return all, v.room == wholes.room && !blankBeforeExt.Match(raw)
		}
		one, ends := v.says(asked{
			method: q.Method, path: pathOf(q.RequestURI), body: string(body),
			coded: len(q.TransferEncoding) > 0, expects: strings.EqualFold(q.Header.Get("Expect"), "100-continue"),
			old: q.ProtoMinor == 0, last: q.Close, size: from - r.Len() - in.Buffered(),
		})
		if all = append(all, one); ends {
			return all, true
		}
	}
}
