package emit_test

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/color/palette"
	"image/draw"
	"io"
	"math/rand/v2"
	"net/textproto"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	opsOf["extras"] = extraOps
	readsOf["headers?"] = readHeaders
}

// zoneFiles are those that come with Go.
var zoneFiles = sync.OnceValue(func() (all [][]byte) {
	root := must(exec.Command("go", "env", "GOROOT").Output())
	z := must(zip.OpenReader(filepath.Join(strings.TrimSpace(string(root)), "lib/time/zoneinfo.zip")))
	defer func() { _ = z.Close() }()
	for _, f := range z.File {
		if b := must(io.ReadAll(must(f.Open()))); bytes.HasPrefix(b, []byte("TZif")) {
			all = append(all, b)
		}
	}
	return all
})

// anyRule makes the last line of a zone file, right or nearly.
func anyRule(r *rand.Rand) string {
	name := func() string { return []string{"CET", "CEST", "<+03>", "<-0330>", "ABCDEF", "AB", "<>"}[r.IntN(7*8)%7] }
	offset := func() string {
		s := []string{"", "", "-", "+"}[r.IntN(4)] + strconv.Itoa(r.IntN(25))
		for range r.IntN(3) {
			s += fmt.Sprintf(":%02d", r.IntN(60))
		}
		return s
	}
	change := func() string {
		s := ""
		switch r.IntN(4) {
		case 0:
			s = fmt.Sprintf(",J%d", r.IntN(367))
		case 1:
			s = fmt.Sprintf(",%d", r.IntN(367))
		default:
			s = fmt.Sprintf(",M%d.%d.%d", 1+r.IntN(12), 1+r.IntN(5), r.IntN(7))
		}
		if r.IntN(2) == 0 {
			s += "/" + offset()
		}
		return s
	}
	s := name() + offset()
	if r.IntN(8) > 0 {
		s += name()
		if r.IntN(3) == 0 {
			s += offset()
		}
		if r.IntN(8) > 0 {
			s += change() + change()
		}
	}
	if r.IntN(10) == 0 {
		s = s[:r.IntN(len(s))]
	}
	return s
}

// lastChange is the last moment in the table of a zone file, or 0.
func lastChange(a []byte) int64 {
	h := bytes.LastIndex(a, []byte("TZif"))
	if h < 0 || h+44 > len(a) || a[h+4] < '2' {
		return 0
	}
	end := h + 44 + 8*int(binary.BigEndian.Uint32(a[h+32:]))
	if end == h+44 || end > len(a) {
		return 0
	}
	return max(0, int64(binary.BigEndian.Uint64(a[end-8:])))
}

func zoneArgs(r *rand.Rand) (a, b []byte) {
	a = bytes.Clone(zoneFiles()[r.IntN(len(zoneFiles()))])
	ruled := false
	switch r.IntN(6) {
	case 0, 1:
		ruled = true
		// Another rule at its end.
		if i := bytes.LastIndexByte(a[:len(a)-1], '\n'); i > 0 {
			a = append(a[:i+1], anyRule(r)+"\n"...)
		}
	case 2:
		if r.IntN(3) == 0 {
			a = a[:r.IntN(len(a))]
		}
	}
	at := int64(-4000000000) + r.Int64N(12000000000)
	if loc, err := time.LoadLocationFromTZData("x", a); err == nil && r.IntN(2) == 0 {
		// Right where something changes.
		if _, end := time.Unix(at, 0).In(loc).ZoneBounds(); !end.IsZero() {
			at = end.Unix() + int64(r.IntN(3)) - 1
			if r.IntN(2) == 0 {
				at += int64(r.IntN(20000)) - 10000
			}
		}
	}
	if r.IntN(20) == 0 {
		at = -62135596800 + r.Int64N(62135596800+253402300800)
	}
	// Before 1970, Go starts the year of a rule a day off.
	if ruled && at < 0 {
		at = -at
	}
	// And it takes what the rule says of today for what the table says of the
	// time shortly before.
	if last := lastChange(a); ruled && at < last {
		at = last + at%1000000000
	}
	return a, strconv.AppendInt(nil, at, 10)
}

func inZone(a, b []byte) (*time.Location, int64, bool) {
	loc, err := time.LoadLocationFromTZData("x", a)
	return loc, must(strconv.ParseInt(string(b), 10, 64)), err == nil
}

// textLines makes lines for the mail-like formats, some of them wrong.
func textLines(r *rand.Rand, pieces ...string) []byte {
	var out []byte
	for range r.IntN(12) {
		out = append(out, pieces[r.IntN(len(pieces))]...)
	}
	return out
}

func readHeaders(got, a, _ []byte) string {
	want, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(a))).ReadMIMEHeader()
	if err != nil {
		return "Go refuses it: " + err.Error()
	}
	have := textproto.MIMEHeader{}
	for l := range strings.Lines(string(got)) {
		k, v, _ := strings.Cut(strings.TrimSuffix(l, "\n"), ":")
		have[k] = append(have[k], v)
	}
	if fmt.Sprintf("%q", have) != fmt.Sprintf("%q", want) {
		return fmt.Sprintf("%q, want %q", have, want)
	}
	return ""
}

func coloursOf(b []byte) color.Palette {
	switch b[2] {
	case 0:
		return palette.WebSafe
	case 1:
		return palette.Plan9
	}
	var p color.Palette
	for c := b[3:]; len(c) >= 3; c = c[3:] {
		p = append(p, color.RGBA{c[0], c[1], c[2], 255})
	}
	return p
}

func wantDither(a, b []byte) ([]byte, bool) {
	p := coloursOf(b)
	src := &image.NRGBA{Pix: a, Stride: 4 * int(b[0]), Rect: image.Rect(0, 0, int(b[0]), int(b[1]))}
	dst := image.NewPaletted(src.Rect, p)
	draw.FloydSteinberg.Draw(dst, src.Rect, src, image.Point{})
	out := dst.Pix
	for _, c := range p {
		c := c.(color.RGBA)
		out = append(out, byte(p.Index(color.RGBA{c.G, c.B, c.R, 255})))
	}
	return out, true
}

var extraOps = []goOp{
	{"zone", zoneArgs, func(a, b []byte) ([]byte, bool) {
		loc, at, ok := inZone(a, b)
		if !ok {
			return nil, false
		}
		t := time.Unix(at, 0).In(loc)
		name, offset := t.Zone()
		return fmt.Appendf(nil, "%d%s%s", offset, map[bool]string{true: " summer ", false: " "}[t.IsDST()], name), true
	}},
	{"shown", zoneArgs, func(a, b []byte) ([]byte, bool) {
		loc, at, ok := inZone(a, b)
		if !ok {
			return nil, false
		}
		u := time.Unix(at, 0).UTC()
		return strconv.AppendInt(nil, time.Date(u.Year(), u.Month(), u.Day(), u.Hour(), u.Minute(), u.Second(), 0, loc).Unix(), 10), true
	}},
	{"dithers", func(r *rand.Rand) (a, b []byte) {
		b = []byte{byte(1 + r.IntN(20)), byte(1 + r.IntN(20)), byte(r.IntN(3))}
		if b[2] == 2 {
			b = append(b, randomBytes(r, 3*(1+r.IntN(256)))...)
		}
		a = randomBytes(r, int(b[0])*int(b[1])*4)
		smooth := r.IntN(2) == 0
		for i := range a {
			if i%4 == 3 {
				a[i] = 255
			} else if smooth && i >= 4 {
				a[i] = a[i-4] + a[i]%5
			}
		}
		return a, b
	}, wantDither},
	{"canonical", func(r *rand.Rand) (a, b []byte) {
		return textLines(r, "a", "B", "-", "content", "TYPE", "x", "9", "_", "é"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		return []byte(textproto.CanonicalMIMEHeaderKey(string(a))), true
	}},
	{"headers?", func(r *rand.Rand) (a, b []byte) {
		return append(textLines(r, "a: b\r\n", "Content-type:text\n", "to:  x y \r\n", " more\r\n", "\t \n", "x-é: 1\n", "b:\n", "c: é\r\n", "d\n", "e: \x01\n", "e:\x0b\n", "f:\r\r\n", ":\n"), "\r\nrest"...), nil
	}, nil},
	{"response?", func(r *rand.Rand) (a, b []byte) {
		code := []string{"250", "250", "354", "99", "099"}[r.IntN(5)]
		for range r.IntN(3) {
			a = append(a, code+"-"+[]string{"a", "", "b c", " d "}[r.IntN(4)]+"\r\n"...)
		}
		a = append(a, code+" "+[]string{"ok", "", "x\ty"}[r.IntN(3)]+[]string{"\r\n", "\n", ""}[r.IntN(3)]...)
		if r.IntN(5) == 0 {
			a[r.IntN(len(a))] = "2 -\nx"[r.IntN(5)]
		}
		return a, nil
	}, func(a, _ []byte) ([]byte, bool) {
		code, text, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(a))).ReadResponse(0)
		return fmt.Appendf(nil, "%d%s", code, text), err == nil
	}},
	{"dotted", func(r *rand.Rand) (a, b []byte) {
		return append([]byte{'x'}, textLines(r, "a", ".", "\n", "\r\n", "\ra", "..", "b c")...), nil
	},
		func(a, _ []byte) ([]byte, bool) {
			var out bytes.Buffer
			buf := bufio.NewWriter(&out)
			w := textproto.NewWriter(buf).DotWriter()
			_, _ = w.Write(a)
			_ = w.Close()
			return out.Bytes(), true
		}},
	{"undotted", func(r *rand.Rand) (a, b []byte) {
		return append(textLines(r, "a", ".", "a\n", "\r\n", "\r", "..", "a\n.", ".\r"), "\r\n.\r\n"[:5-r.IntN(8)/7]...), nil
	}, func(a, _ []byte) ([]byte, bool) {
		got, err := textproto.NewReader(bufio.NewReader(bytes.NewReader(a))).ReadDotBytes()
		return got, err == nil
	}},
}
