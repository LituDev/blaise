package emit_test

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

func init() { opsOf["wire"] = wireOps }

const headBytes = "\r\n: \tax0,;/\x00"

func anyHead(r *rand.Rand) string {
	var b strings.Builder
	for range r.IntN(5) {
		b.WriteString([]string{"Host: x", "content-length: 5", "Content-Length: 5", "Content-Length: +5", "Content-Length: 6", "Content-Length: 06", "Transfer-Encoding: chunked", "transfer-encoding: Chunked", "Transfer-Encoding: gzip",
			"Connection: close", "Connection: a, Keep-Alive", "Connection: x ,close", "A: \t b c \t", "Long: " + strings.Repeat("y", 40), "Empty:", "É: 1", "B: é"}[r.IntN(17)])
		b.WriteString([]string{"\r\n", "\r\n", "\r\n", "\n"}[r.IntN(4)])
	}
	return b.String() + "\r\n"
}

// bareLines says whether a line of a chunked body ends in LF alone, which Go
// allows: one before a chunk, or one of the trailer. In a chunk it is data.
func bareLines(a []byte) bool {
	for {
		i := bytes.IndexByte(a, '\n')
		if i < 0 {
			return false
		}
		if i == 0 || a[i-1] != '\r' {
			return true
		}
		digits, _, _ := bytes.Cut(a[:i-1], []byte(";"))
		n, err := strconv.ParseInt(string(bytes.TrimRight(digits, " \t")), 16, 32)
		a = a[i+1:]
		if err != nil || n == 0 {
			return regexp.MustCompile(`(^|[^\r])\n`).Match(a)
		}
		a = a[min(int(n)+2, len(a)):]
	}
}

func anyRequest(r *rand.Rand) string {
	return []string{"GET", "POST", "OPTIONS", "x-Y!"}[r.IntN(4)] + " " + []string{"/", "/a?b=c", "*", "http://h/p", "/%41;x"}[r.IntN(5)] + []string{" HTTP/1.1\r\n", " HTTP/1.1\r\n", " HTTP/1.0\r\n", " HTTP/1.1\n"}[r.IntN(4)] + anyHead(r)
}

// unlike is what Go takes and std.net.http does not: a header line that goes
// on or has a space in its name, one that is chunked twice over or in HTTP/1.0, and one with a length too.
func unlike(a []byte) bool {
	head := regexp.MustCompile(`(?s)^.*?\n\r?\n`).Find(append(bytes.Clone(a), '\n'))
	low := bytes.ToLower(head)
	coded := bytes.Contains(low, []byte("\ntransfer-encoding:"))
	return foldedLine.Match(head) || regexp.MustCompile(`\n[^:\n]* [^:\n]*:`).Match(head) || coded && (bytes.Contains(low, []byte("\ncontent-length:")) || bytes.Contains(head, []byte("HTTP/1.0")))
}

var foldedLine = regexp.MustCompile(`\n[ \t]`)

func framing(length int64, coding []string, request bool) string {
	switch {
	case len(coding) > 0:
		return "Chunked0"
	case length < 0 && !request:
		return "UntilClose0"
	}
	return fmt.Sprintf("Length%d", max(length, 0))
}

func pieces(r *rand.Rand) []byte {
	b := make([]byte, r.IntN(30))
	for i := range b {
		b[i] = byte(r.IntN(20))
	}
	return b
}

var wireOps = []goOp{
	{"request", func(r *rand.Rand) ([]byte, []byte) {
		line, head, _ := strings.Cut(anyRequest(r), "\n")
		if r.IntN(20) == 0 {
			line = []string{"GET  / HTTP/1.1", " / HTTP/1.1", "GET /", "G@T / HTTP/1.1", "GET / HTTP/2.0", "GET / http/1.1", "GET /\x7f HTTP/1.1"}[r.IntN(7)]
		}
		return append([]byte(line+"\n"), damaged(r, []byte(head), headBytes)...), nil
	}, func(a, _ []byte) ([]byte, bool) {
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(a)))
		if err != nil || req.ProtoMajor != 1 || unlike(a) {
			return nil, false
		}
		out := req.Method + "|" + req.RequestURI + "|"
		_, lines, _ := strings.Cut(string(a), "\n")
		for line := range strings.SplitSeq(lines, "\n") {
			name, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
			if !ok {
				break
			}
			out += name + "|" + strings.Trim(value, " \t") + "|"
		}
		return []byte(out + framing(req.ContentLength, req.TransferEncoding, true) + fmt.Sprint(!req.Close)), true
	}},
	{"response", func(r *rand.Rand) ([]byte, []byte) {
		line := []string{"HTTP/1.1", "HTTP/1.0"}[r.IntN(2)] + " " + []string{"200 OK", "404 Not Found", "204 ", "304 x", "101 Up", "500", "999 z"}[r.IntN(7)]
		return []byte(line + "\r\n" + strings.NewReplacer("+", "", "gzip", "chunked").Replace(anyHead(r))), nil
	}, func(a, _ []byte) ([]byte, bool) {
		x, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(a)), nil)
		if err != nil || unlike(a) {
			return nil, false
		}
		length := x.ContentLength
		if x.StatusCode < 200 || x.StatusCode == 204 || x.StatusCode == 304 {
			length, x.TransferEncoding = 0, nil
		}
		_, reason, _ := strings.Cut(x.Status, " ")
		// Go takes Connection out of the headers.
		_, lines, _ := bytes.Cut(a, []byte("\n"))
		raw, _ := textproto.NewReader(bufio.NewReader(bytes.NewReader(lines))).ReadMIMEHeader()
		alive := raw.Values("Connection")
		word := func(w string) bool {
			for _, v := range alive {
				for part := range strings.SplitSeq(v, ",") {
					if strings.EqualFold(strings.TrimSpace(part), w) {
						return true
					}
				}
			}
			return false
		}
		keep := !word("close") && (x.ProtoMinor == 1 || word("keep-alive"))
		return fmt.Appendf(nil, "%d%s|%s%v", x.StatusCode, reason, framing(length, x.TransferEncoding, false), keep), true
	}},
	{"early", func(r *rand.Rand) ([]byte, []byte) {
		x := "GET /a?b HTTP/1.1\r\nHost: x\r\nA:  b c \r\nC:\r\n\r\n"
		return []byte(x[:r.IntN(len(x)+1)]), nil
	}, yes(func(a, _ []byte) []byte {
		if bytes.HasSuffix(a, []byte("\r\n\r\n")) {
			return []byte("whole")
		}
		return []byte("Partial")
	})},
	{"chunks", func(r *rand.Rand) ([]byte, []byte) {
		var b bytes.Buffer
		for range r.IntN(4) {
			x := some(r, 9, "a", "bcdefghi", "\r")
			if len(x) > 0 {
				fmt.Fprintf(&b, "%x%s\r\n%s\r\n", len(x), []string{"", ";a=b", " "}[r.IntN(3)], x)
			}
		}
		b.WriteString("0\r\n" + []string{"", "T: x\r\n"}[r.IntN(2)] + "\r\n")
		return damaged(r, b.Bytes(), "\r;0af"), pieces(r)
	}, func(a, _ []byte) ([]byte, bool) {
		// Go refuses a blank before the semicolon, which RFC 9112 allows.
		a = regexp.MustCompile(`(?m)^([0-9a-f]+)[ \t]+;`).ReplaceAll(a, []byte("$1;"))
		x, err := http.ReadResponse(bufio.NewReader(io.MultiReader(strings.NewReader("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n"), bytes.NewReader(a))), nil)
		if err != nil {
			panic(err)
		}
		out, err := io.ReadAll(x.Body)
		return out, err == nil && !bareLines(a)
	}},
	{"chunk", few(20, "abc", "\r\n"), yes(func(a, _ []byte) []byte { return fmt.Appendf(nil, "%x\r\n%s\r\n", len(a), a) })},
	{"status", func(r *rand.Rand) ([]byte, []byte) {
		return binary.BigEndian.AppendUint16(nil, uint16(100+r.IntN(500))), nil
	}, yes(func(a, _ []byte) []byte {
		n := int(binary.BigEndian.Uint16(a))
		return fmt.Appendf(nil, "HTTP/1.1 %d %s\r\n", n, http.StatusText(n))
	})},
	{"frames", anyFrames, yes(wantFrames)},
	{"frame", func(r *rand.Rand) ([]byte, []byte) {
		a := bytes.Repeat([]byte("abcdefghijk"), []int{0, 1, 11, 12, 400, 5957, 6000}[r.IntN(7)])
		if r.IntN(2) == 0 {
			return a, nil
		}
		return a, []byte{1, byte(r.Uint32()), 3, 200}
	}, yes(func(a, b []byte) []byte { return wsFrame(0x82, a, b) })},
	{"upgrade", func(r *rand.Rand) ([]byte, []byte) {
		key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{byte(r.Uint32())}, 15+r.IntN(5)/2))
		x := []string{"GET", "GET", "GET", "POST"}[r.IntN(4)] + " / HTTP/1.1\r\nUpgrade: WebSocket\r\nConnection: keep-alive, Upgrade\r\nSec-WebSocket-Version: " + []string{"13", "13", "8"}[r.IntN(3)] + "\r\nSec-WebSocket-Key: " + key + "\r\n\r\n"
		return []byte(x), nil
	}, func(a, _ []byte) ([]byte, bool) {
		req, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(a)))
		if err != nil {
			panic(err)
		}
		key := req.Header.Get("Sec-WebSocket-Key")
		raw, _ := base64.StdEncoding.DecodeString(key)
		sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		ok := req.Method == "GET" && req.Header.Get("Sec-WebSocket-Version") == "13" && len(raw) == 16
		return []byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + base64.StdEncoding.EncodeToString(sum[:]) + "\r\n\r\n"), ok
	}},
}

// wsFrame writes a WebSocket frame; mask is nil for none.
func wsFrame(first byte, xs, mask []byte) []byte {
	out, top := []byte{first}, byte(0)
	if mask != nil {
		top = 128
	}
	switch {
	case len(xs) < 126:
		out = append(out, top+byte(len(xs)))
	case len(xs) < 65536:
		out = binary.BigEndian.AppendUint16(append(out, top+126), uint16(len(xs)))
	default:
		out = binary.BigEndian.AppendUint64(append(out, top+127), uint64(len(xs)))
	}
	out = append(out, mask...)
	for i, x := range xs {
		if mask != nil {
			x ^= mask[i%4]
		}
		out = append(out, x)
	}
	return out
}

func anyFrames(r *rand.Rand) ([]byte, []byte) {
	var out []byte
	mask := func() []byte { return []byte{byte(r.Uint32()), byte(r.Uint32()), byte(r.Uint32()), byte(r.Uint32())} }
	for range 1 + r.IntN(5) {
		var xs []byte
		op := byte(1 + r.IntN(2))
		if r.IntN(4) > 0 {
			xs = some(r, 30, "a", "é", "€", "\U0001F600", "hello ")
		} else {
			xs = noise(r, 140)
			op = 2 - byte(r.IntN(8)/7)
		}
		// In parts, cut anywhere, with something about the line between them.
		for r.IntN(2) == 0 {
			n := r.IntN(len(xs) + 1)
			out = append(out, wsFrame(op, xs[:n], mask())...)
			xs, op = xs[n:], 0
			if r.IntN(3) == 0 {
				out = append(out, wsFrame(0x89+byte(r.IntN(2)), noise(r, 125), mask())...)
			}
		}
		out = append(out, wsFrame(0x80|op, xs, mask())...)
	}
	if r.IntN(3) == 0 {
		code := []uint16{1000, 1001, 1004, 1005, 1006, 1011, 1015, 2999, 3000, 4999, 5000, 0}[r.IntN(12)]
		note := append(binary.BigEndian.AppendUint16(nil, code), some(r, 3, "bye", "é", "\xff")...)
		out = append(out, wsFrame(0x88, note[:len(note)-r.IntN(2)*r.IntN(len(note)+1)], mask())...)
	}
	if r.IntN(3) == 0 {
		out[r.IntN(min(len(out), 12))] ^= 1 << r.IntN(8)
	}
	return out, pieces(r)
}

// wantFrames reads frames as RFC 6455 says, a whole one at a time, but for
// texts, which fail at the first byte that is wrong.
func wantFrames(a, _ []byte) []byte {
	var out, message []byte
	open := byte(0)
	names := map[byte]string{1: "Text", 2: "Binary", 8: "Close", 9: "Ping", 10: "Pong"}
	for len(a) >= 2 {
		first, n, size := a[0], uint64(a[1]&127), 6
		op := first & 15
		if first&0x70 != 0 || a[1] < 128 {
			return append(out, "Protocol"...)
		}
		switch n {
		case 126:
			size = 8
		case 127:
			size = 14
		}
		if len(a) < size {
			return out
		}
		bad := names[op] == "" && op != 0 || op >= 8 && (first < 128 || n > 125) || op == 0 && open == 0 || (op == 1 || op == 2) && open != 0
		if bad {
			return append(out, "Protocol"...)
		}
		switch size {
		case 8:
			n = uint64(binary.BigEndian.Uint16(a[2:]))
			bad = n < 126
		case 14:
			n = binary.BigEndian.Uint64(a[2:])
			bad = n < 65536 || n>>63 != 0
		}
		if bad {
			return append(out, "Protocol"...)
		}
		if op == 1 || op == 2 {
			open, message = op, nil
		}
		if op < 8 && uint64(len(message))+n > 300 {
			return append(out, "TooLong"...)
		}
		mask, body := a[size-4:size], a[size:]
		whole := uint64(len(body)) >= n
		if whole {
			body = body[:n]
		}
		xs := bytes.Clone(body)
		for i := range xs {
			xs[i] ^= mask[i%4]
		}
		if op < 8 {
			message = append(message, xs...)
			if open == 1 && !textSoFar(message, whole && first >= 128) {
				return append(out, "NotUtf8"...)
			}
		}
		if !whole {
			return out
		}
		a = a[size+len(body):]
		switch {
		case op == 8:
			return append(out, wantClose(xs)...)
		case op == 9:
			out = append(append(out, "Ping"...), xs...)
			out = append(append(out, wsFrame(0x8A, xs, nil)...), '|')
		case op == 10:
			out = append(append(append(out, "Pong"...), xs...), '|')
		case first >= 128:
			out = append(append(append(out, names[open]...), message...), '|')
			open = 0
		}
	}
	return out
}

// wantClose is what a close frame with xs in it gives.
func wantClose(xs []byte) []byte {
	if len(xs) == 1 {
		return []byte("Protocol")
	}
	if len(xs) > 1 {
		c := binary.BigEndian.Uint16(xs)
		if c < 1000 || c >= 1004 && c <= 1006 || c > 1014 && c < 3000 || c > 4999 {
			return []byte("Protocol")
		}
		if !utf8.Valid(xs[2:]) {
			return []byte("NotUtf8")
		}
	}
	return append(append(append([]byte("Close"), xs...), wsFrame(0x88, xs[:min(len(xs), 2)], nil)...), '|')
}

func textSoFar(xs []byte, whole bool) bool {
	for len(xs) > 0 {
		c, n := utf8.DecodeRune(xs)
		if c == utf8.RuneError && n == 1 {
			return !whole && !utf8.FullRune(xs)
		}
		xs = xs[n:]
	}
	return true
}
