package emit_test

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"regexp"
	"strings"
	"time"
)

func init() { opsOf["mails"] = mailOps }

func one(make func(r *rand.Rand) []byte) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return make(r), nil }
}

func pick(r *rand.Rand, of ...string) string { return of[r.IntN(len(of))] }

// xmlTree writes elements in one another, most of them rightly.
func xmlTree(r *rand.Rand, depth int, out *bytes.Buffer) {
	for range r.IntN(4) {
		switch r.IntN(9) {
		case 0:
			out.WriteString(pick(r, "<!-- a - b -->", "<!--->", "<![CDATA[ <&\r\n]] ]]>", "<?go on ?>", "<!DOCTYPE a [<!ELEMENT b '>'> ]>"))
		case 1, 2, 3:
			out.Write(some(r, 6, "x", " ", "é", "&lt;", "&#x41;", "&#233;", "&amp;", "\r\n", "\r", "]]", ">", "'"))
		default:
			name := pick(r, "a", "b:c", "é", "x-1.y", "_")
			out.WriteString("<" + name)
			for range r.IntN(3) {
				fmt.Fprintf(out, "%s%s%s=%s%c%s%c", pick(r, " ", "\n\t"), pick(r, "k", "x:y"), pick(r, "", " "), pick(r, "", " "), '"', some(r, 3, "v", "&quot;", ">", "\r\n", "'"), '"')
			}
			if r.IntN(4) == 0 || depth == 0 {
				out.WriteString(pick(r, "/>", " />"))
				continue
			}
			out.WriteString(">")
			xmlTree(r, depth-1, out)
			out.WriteString("</" + name + pick(r, "", " ") + ">")
		}
	}
}

func xmlName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	return n.Space + ":" + n.Local
}

func wantXML(a, _ []byte) ([]byte, bool) {
	// Token tells whether the tags fit, and RawToken what they say.
	for d := xml.NewDecoder(bytes.NewReader(a)); ; {
		if _, err := d.Token(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, false
		}
	}
	var out []byte
	for d := xml.NewDecoder(bytes.NewReader(a)); ; {
		t, err := d.RawToken()
		if err != nil {
			return out, errors.Is(err, io.EOF)
		}
		switch t := t.(type) {
		case xml.StartElement:
			out = fmt.Appendf(out, "Start%s||", xmlName(t.Name))
			for _, x := range t.Attr {
				out = fmt.Appendf(out, "%s|%s|", xmlName(x.Name), x.Value)
			}
		case xml.EndElement:
			out = fmt.Appendf(out, "End%s||", xmlName(t.Name))
		case xml.CharData:
			out = fmt.Appendf(out, "Chars|%s|", t)
		case xml.Comment:
			out = fmt.Appendf(out, "Comment|%s|", t)
		case xml.ProcInst:
			out = fmt.Appendf(out, "Instruction%s|%s|", t.Target, t.Inst)
		case xml.Directive:
			// Go leaves comments out of it.
			out = fmt.Appendf(out, "Directive|%s|", t)
		}
	}
}

func formOf(r *rand.Rand) ([]byte, []byte) {
	var out bytes.Buffer
	w := multipart.NewWriter(&out)
	boundary := pick(r, "xYz", "a b", "--=_1")
	if err := w.SetBoundary(boundary); err != nil {
		panic(err)
	}
	for range r.IntN(4) {
		body := some(r, 5, "x", "\r\n", "\n", "--", "--xYz", "\r\n--xY", "é")
		if r.IntN(2) == 0 {
			_ = w.WriteField(string(some(r, 3, "n", "\"", "\\", " ", "é")), string(body))
			continue
		}
		p, _ := w.CreateFormFile("f", "a.txt")
		_, _ = p.Write(body)
	}
	_ = w.Close()
	x := out.Bytes()
	if r.IntN(5) == 0 {
		x = append([]byte("before\r\n"), x...)
	}
	if r.IntN(5) == 0 && bytes.Contains(x, []byte("form-data")) {
		x = bytes.ReplaceAll(x, []byte("\r\n"), []byte("\n"))
	}
	return x, []byte(boundary)
}

func wantParts(a, b []byte) ([]byte, bool) {
	in := multipart.NewReader(bytes.NewReader(a), string(b))
	var out []byte
	for {
		p, err := in.NextRawPart()
		if errors.Is(err, io.EOF) {
			return out, true
		}
		if err != nil {
			return nil, false
		}
		_, params, err := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
		name, there := params["name"]
		if err != nil || !there {
			name = "!"
		}
		out = append(append(out, name...), '|')
		if t := p.Header.Get("Content-Type"); t != "" {
			out = append(append(out, t...), '|')
		}
		body, err := io.ReadAll(p)
		if err != nil {
			return nil, false
		}
		out = append(append(out, body...), '|')
	}
}

func wantCookies(a, _ []byte) ([]byte, bool) {
	r := http.Request{Header: http.Header{"Cookie": {string(a)}}}
	var out []byte
	for _, c := range r.Cookies() {
		out = fmt.Appendf(out, "%s|%s|", c.Name, c.Value)
	}
	return out, true
}

func wantSetCookie(a, _ []byte) ([]byte, bool) {
	c, err := http.ParseSetCookie(string(a))
	if err != nil {
		return nil, false
	}
	c.Quoted = false
	c.Domain = strings.TrimSpace(c.Domain)
	// Blaise does not write what Go would leave a part of out.
	if c.Valid() != nil || strings.HasPrefix(c.Domain, ".") {
		return nil, false
	}
	return []byte(c.String()), true
}

func wantAddresses(a, _ []byte) ([]byte, bool) {
	list, err := mail.ParseAddressList(string(a))
	if err != nil {
		return nil, false
	}
	var out []byte
	for _, x := range list {
		out = fmt.Appendf(out, "%s|%s|", x.Name, x.Address)
	}
	return out, true
}

func addressList(r *rand.Rand) []byte {
	host := func() string { return pick(r, "x.org", "b", "[192.0.2.1]", "[IPv6:2001:db8::1]", "é.fr") }
	var all []string
	for range 1 + r.IntN(3) {
		plain := pick(r, "ann", "a.b", "\"a b\"", "\"q\\\"\"", "é", "a+1") + "@" + host()
		switch r.IntN(5) {
		case 0:
			all = append(all, plain)
		case 1:
			all = append(all, plain+" ("+pick(r, "Ann B", "A (b) c", "=?utf-8?q?caf=C3=A9?=")+")")
		case 2:
			all = append(all, pick(r, "Friends", "\"a, b\"")+": "+plain+", <"+plain+">;")
		default:
			all = append(all, pick(r, "Ann", "Ann B.", "\"Ann, B\"", "=?utf-8?q?caf=C3=A9?= =?UTF-8?B?w6k=?=", "=?iso-8859-1?q?=E9?= b", "a (c) b", "")+pick(r, " ", "")+"<"+plain+">")
		}
	}
	return []byte(strings.Join(all, pick(r, ",", ", ", " , ")))
}

func cookieLine(r *rand.Rand) []byte {
	out := pick(r, "a", "id", "x y", "", "é") + pick(r, "=", "=", "=", " =", "") + pick(r, "1", "\"q\"", "a b", "a,b", "", "\\")
	for range r.IntN(5) {
		out += pick(r, "; ", ";", " ; ") + pick(r, "Path=/", "path=/a b", "Domain=x.org", "domain=-x", "Domain=192.0.2.1", "Max-Age=60", "max-age=-5", "Max-Age=007", "Max-Age=x",
			"Expires=Wed, 21 Oct 2026 07:28:00 GMT", "Expires=Wed, 21-Oct-2026 07:28:00 GMT", "Secure", "HttpOnly", "SameSite=lax", "SameSite=None", "SameSite=x", "Partitioned; Secure", "Other=1", "")
	}
	return []byte(out)
}

func mailDate(r *rand.Rand) []byte {
	at := time.Unix(r.Int64N(4e9), 0).In(time.FixedZone("", r.IntN(24)*1800-6*3600))
	if r.IntN(3) == 0 {
		at = at.UTC()
	}
	return []byte(at.Format(pick(r, "Mon, 02 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04 -0700", "Mon, 02 Jan 2006 15:04 -0700", "02 Jan 06 15:04:05 -0700", "Mon, 02 Foo 2006 15:04:05 GMT", "Mon, 02 Jan 2006 25:04:05 GMT")))
}

var mailOps = []goOp{
	{"xml", one(func(r *rand.Rand) []byte {
		var out bytes.Buffer
		out.WriteString(pick(r, "", "<?xml version=\"1.0\"?>", "<?xml version='1.0' encoding='UTF-8'?>"))
		xmlTree(r, 3, &out)
		return out.Bytes()
	}), wantXML},
	{"xml?", one(func(r *rand.Rand) []byte {
		x := some(r, 12, "<", ">", "a", "/", "</a>", "<a>", "&", ";", "=", "\"", "'", " ", "!", "--", "[CDATA[", "]]>", "?", "<?xml ", "version=\"1.1\"", "\x00", "\xff", "#", "x")
		// Go does not look at what is right after the <! of a directive.
		return regexp.MustCompile(`<!(["'<>])`).ReplaceAll(x, []byte("<!x$1"))
	}), wantXML},
	{"xmlescape", one(func(r *rand.Rand) []byte {
		return some(r, 20, "<", ">", "&", "\"", "'", "\n", "\r", "\t", "a", "é", "\x00", "\xff", "\ufffe")
	}), func(a, _ []byte) ([]byte, bool) {
		var out bytes.Buffer
		err := xml.EscapeText(&out, a)
		return out.Bytes(), err == nil
	}},
	{"media", func(r *rand.Rand) ([]byte, []byte) {
		out := pick(r, "text/html", "Text/HTML ", " form-data", "a/b/c", "a b", "", "/a")
		for range r.IntN(4) {
			out += pick(r, ";", "; ", " ;") + pick(r, "charset", "Name", "q", "") + pick(r, "=", "=", " = ", "") + pick(r, "utf-8", "\"a b\"", "\"a\\\"b\"", "\"C:\\x\"", "\"", "", "é")
		}
		return []byte(out + pick(r, "", ";", " ")), []byte(pick(r, "charset", "name", "q"))
	}, func(a, b []byte) ([]byte, bool) {
		kind, params, err := mime.ParseMediaType(string(a))
		if err != nil {
			return nil, false
		}
		v, there := params[string(b)]
		if !there {
			v = "!"
		}
		// The kind is given as it is written.
		if at := bytes.Index(bytes.ToLower(a), []byte(kind)); at >= 0 {
			kind = string(a[at : at+len(kind)])
		}
		return []byte(kind + "|" + v), true
	}},
	{"mediaparam", func(r *rand.Rand) ([]byte, []byte) {
		return []byte(pick(r, "name", "a b", "", "x")), some(r, 5, "a", " ", "\"", "\\", "/", "\n", "é", "\t")
	}, func(a, b []byte) ([]byte, bool) {
		s := mime.FormatMediaType("a/b", map[string]string{string(a): string(b)})
		// An empty value, and what RFC 2231 writes another way, are not written.
		return []byte(strings.TrimPrefix(s, "a/b")), s != "" && !strings.Contains(s, "*=")
	}},
	{"extension", one(func(r *rand.Rand) []byte {
		return []byte(pick(r, ".html", ".PNG", ".js", ".json", ".wasm", ".zip", ".nope", "png", "", ".", ".webp", ".mp4", ".doc"))
	}), func(a, _ []byte) ([]byte, bool) {
		if bytes.HasPrefix(a, []byte(".")) {
			return []byte(mime.TypeByExtension(string(a))), true
		}
		return nil, true
	}},
	{"sniff", one(func(r *rand.Rand) []byte {
		return some(r, 4, "<html", "<HTML>", " ", "\n", "<b>", "<!--", "<?xml", "%PDF-", "GIF89a", "\x89PNG\r\n\x1a\n", "\xff\xd8\xff", "RIFF", "1234", "WEBPVP", "WAVE", "AVI ", "\x00\x00\x00\x14", "ftyp", "mp42", "\x1f\x8b\x08", "PK\x03\x04", "abc", "\x00", "\xff\xfe", "\x00asm", "\x01\x00\x00\x00", "OggS", "BM", "wOF2", "ID3")
	}), func(a, _ []byte) ([]byte, bool) { return []byte(http.DetectContentType(a)), true }},
	{"words", one(func(r *rand.Rand) []byte {
		return some(r, 6, "=?utf-8?q?caf=C3=A9_x?=", "=?UTF-8?B?w6k=?=", "=?iso-8859-1?Q?=E9?=", "=?us-ascii?q?a=FF?=", " ", "\r\n ", "x", "=?utf-8?x?a?=", "=?utf-8?q?=ZZ?=", "é")
	}), func(a, _ []byte) ([]byte, bool) {
		out, err := new(mime.WordDecoder).DecodeHeader(string(a))
		return []byte(out), err == nil
	}},
	{"encodewords", one(func(r *rand.Rand) []byte { return some(r, 80, "a", " ", "é", "=", "?", "_", "\u20ac", "\n", "\t") }), nil},
	{"qp", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 200, "a", "b", " ", "\t", "=", "é", "\r\n", "\n", ".", "word"), make([]byte, r.IntN(2))
	}, func(a, b []byte) ([]byte, bool) {
		var out bytes.Buffer
		w := quotedprintable.NewWriter(&out)
		w.Binary = len(b) > 0
		_, _ = w.Write(a)
		err := w.Close()
		return out.Bytes(), err == nil
	}},
	{"unqp", one(func(r *rand.Rand) []byte {
		return some(r, 12, "a", " ", "=\r\n", "=\n", "=C3", "=a9", "=", "=Z", "\r\n", "\n", "\t", "é", "= \r\n", "\x01", "b")
	}), func(a, _ []byte) ([]byte, bool) {
		out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(a)))
		return out, err == nil
	}},
	{"multiparts", formOf, wantParts},
	{"form", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 4, "n", "\"", "\\", "\n", "\r", " ", "é"), noise(r, 40)
	}, nil},
	{"cookies", one(func(r *rand.Rand) []byte {
		return some(r, 10, "a=1", "b=\"x y\"", ";", "; ", " ", "=", "é=1", "c", "d=\\", "e=a=b", "\"")
	}), wantCookies},
	{"setcookie", one(cookieLine), wantSetCookie},
	{"addresses", one(addressList), wantAddresses},
	{"address", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 4, "Ann", " ", "B", "é", "\"", ",", "."), []byte(pick(r, "a@b.org", "a b@x", "a..b@x", ".a@x", "é@x"))
	}, nil},
	{"maildate", one(mailDate), func(a, _ []byte) ([]byte, bool) {
		t, err := mail.ParseDate(string(a))
		return fmt.Append(nil, t.UnixMilli()), err == nil && t.UnixMilli() >= 0 && t.Year() >= 1970
	}},
}

func init() {
	readsOf["encodewords"] = func(got, a, _ []byte) string {
		for w := range strings.SplitSeq(string(got), "?= ") {
			if strings.HasPrefix(w, "=?") && len(w) > 75 {
				return "a word that is too long"
			}
		}
		if back, err := new(mime.WordDecoder).DecodeHeader(string(got)); err != nil || back != string(a) {
			return fmt.Sprintf("%q %v", back, err)
		}
		return ""
	}
	readsOf["form"] = func(got, a, b []byte) string {
		in := multipart.NewReader(bytes.NewReader(got), "xYz")
		for i := range 2 {
			p, err := in.NextPart()
			if err != nil {
				return err.Error()
			}
			name := strings.NewReplacer("\r", "%0D", "\n", "%0A").Replace(string(a))
			if body, err := io.ReadAll(p); err != nil || !bytes.Equal(body, b) || p.FormName() != name || i == 1 && p.Header.Get("Content-Type") != "a/b" {
				return fmt.Sprintf("%q %q %v", p.FormName(), body, err)
			}
		}
		if _, err := in.NextPart(); err != io.EOF {
			return fmt.Sprint("the end: ", err)
		}
		return ""
	}
	readsOf["address"] = func(got, a, b []byte) string {
		x, err := mail.ParseAddress(string(got))
		if err != nil {
			return err.Error() + " in " + string(got)
		}
		if x.Address != string(b) || x.Name != string(a) {
			return fmt.Sprintf("%q %q", x.Name, x.Address)
		}
		return ""
	}
}
