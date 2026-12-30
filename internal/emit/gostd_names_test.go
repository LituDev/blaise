package emit_test

import (
	"fmt"
	"html"
	"math/rand/v2"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func init() { opsOf["names"] = nameOps }

var numeric = regexp.MustCompile(`&#(x[0-9a-fA-F]+|X[0-9a-fA-F]+|[0-9]+);|&(lt|gt|amp|quot|apos|nbsp);`)

var nameOps = []goOp{
	{"clean", few(12, "a", "/", "/", ".", "..", "bc"), yes(func(a, _ []byte) []byte { return []byte(path.Clean(string(a))) })},
	{"join", two(func(r *rand.Rand) []byte { return some(r, 6, "a", "/", ".", "..") }), yes(func(a, b []byte) []byte { return []byte(path.Join(string(a), string(b))) })},
	{"parts", few(12, "a", "/", ".", "..", "bc", ".x"), yes(func(a, _ []byte) []byte {
		p, base := string(a), ""
		if strings.Trim(p, "/") != "" { // Go gives . and / for none
			base = path.Base(p)
		}
		return fmt.Appendf(nil, "%s|%s|%s%v%v", base, path.Ext(p), path.Dir(p), path.IsAbs(p), filepath.IsLocal(p))
	})},
	{"matches", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 5, "a", "b", "c", "/", "é", "-"), some(r, 5, "a", "b", "*", "*", "?", "[a-c]", "[^b]", "/", `\*`, "é", "[", "]", "-", "[]a]", `[\-a]`)
	}, func(a, b []byte) ([]byte, bool) {
		ok, err := path.Match(string(b), string(a))
		if err == nil { // it does not look at all of a pattern
			_, err = path.Match(string(b), "")
		}
		return fmt.Append(nil, ok), err == nil
	}},
	{"html", two(words), yes(func(a, _ []byte) []byte { return []byte(html.EscapeString(string(a))) })},
	{"unhtml", few(8, "a", "&", "&lt;", "&#39;", "&#xe9;", "&#XE9;", "&#0;", "&#99999999999;", "&#xD800;", "&nbsp;", "&foo;", ";", "&#;", "&#x;", "&apos;"), yes(func(a, _ []byte) []byte {
		return numeric.ReplaceAllFunc(a, func(x []byte) []byte { return []byte(html.UnescapeString(string(x))) })
	})},
	{"url", func(r *rand.Rand) ([]byte, []byte) {
		x := []string{"http://", "https://", "//", "a+b:", "", "/", ":"}[r.IntN(7)] + []string{"", "u@", "u:p@", "a%20b@"}[r.IntN(4)] +
			[]string{"example.com", "[::1]", "1.2.3.4", "", "é.fr"}[r.IntN(5)] + []string{"", ":80", ":", ":99999", ":x"}[r.IntN(5)] +
			[]string{"", "/", "/a/b%2Fc", "/a b", "/%zz"}[r.IntN(5)] + []string{"", "?", "?a=b&c", "?a?b"}[r.IntN(4)] + []string{"", "#", "#x%41", "#%"}[r.IntN(4)]
		return []byte(x), nil
	}, wantURL},
	{"query", two(words), yes(func(a, _ []byte) []byte { return []byte(url.QueryEscape(string(a)) + " " + url.PathEscape(string(a))) })},
	{"unquery", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 8, "a", "+", "%20", "%c3%A9", "%", "%2", "é"), alphabet(r, "p", "q")
	}, func(a, b []byte) ([]byte, bool) {
		f := url.QueryUnescape
		if string(b) == "p" {
			f = url.PathUnescape
		}
		s, err := f(string(a))
		return []byte(s), err == nil
	}},
	{"values", few(10, "a", "=", "&", "b", "%20", "+", "%zz", ";", "é"), func(a, _ []byte) ([]byte, bool) {
		var out []string
		for part := range strings.SplitSeq(string(a), "&") {
			if part == "" {
				continue
			}
			v, err := url.ParseQuery(part)
			if err != nil {
				return nil, false
			}
			out = append(out, v.Encode())
		}
		return []byte(strings.Join(out, "&")), true
	}},
	{"float", func(r *rand.Rand) ([]byte, []byte) {
		x := strconv.FormatFloat(r.NormFloat64(), 'e', r.IntN(20), 64)
		return []byte(x), nil
	}, func(a, _ []byte) ([]byte, bool) {
		x, err := strconv.ParseFloat(string(a), 64)
		if err != nil {
			return nil, false
		}
		// C's %g, with the fewest digits that give x again.
		for p := 1; ; p++ {
			s := fmt.Sprintf("%.*g", p, x)
			if y, _ := strconv.ParseFloat(s, 64); y == x {
				return []byte(s), true
			}
		}
	}},
}

func wantURL(a, _ []byte) ([]byte, bool) {
	u, err := url.Parse(string(a))
	if err != nil {
		return nil, false
	}
	port := u.Port()
	if n, err := strconv.Atoi(port); port != "" && (err != nil || n > 65535) {
		return nil, false
	}
	s := string(a)
	s, frag, _ := strings.Cut(s, "#")
	user, host := "", strings.TrimSuffix(u.Host, ":"+port)
	if u.User != nil {
		_, rest, _ := strings.Cut(s, "//")
		user, _, _ = strings.Cut(rest, "@")
	}
	s, query, _ := strings.Cut(s, "?")
	if u.Scheme != "" {
		s = s[len(u.Scheme)+1:]
	}
	if rest, ok := strings.CutPrefix(s, "//"); ok {
		s = ""
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			s = rest[i:]
		}
	}
	return []byte(strings.Join([]string{string(a[:len(u.Scheme)]), user, host, s, query, frag, port}, "|")), true
}
