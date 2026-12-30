package emit_test

import (
	"fmt"
	"math/rand/v2"
	"regexp"
	"regexp/syntax"
	"strings"
)

func init() { opsOf["search"] = searchOps }

// anyPattern writes an expression of the forms that std.regexp reads.
func anyPattern(r *rand.Rand, deep int) string {
	var b strings.Builder
	for range 1 + r.IntN(4) {
		switch n := r.IntN(12); {
		case n < 5 || deep == 0:
			b.WriteString([]string{"a", "b", "ab", "c", "é", ".", `\w`, `\d`, `\S`, `\W`, "[ab]", "[^a]", "[a-c1]", `[\d_-]`, `[[:upper:]b]`, `[^\s\W]`, `\x41`, `\x{e9}`, `\.`, "-", " ", "{", "a{,2}", `\Qa+\E`, "[]a]"}[r.IntN(25)])
		case n < 7:
			b.WriteString([]string{"^", "$", `\b`, `\B`, `\A`, `\z`, "(?m)^", "(?m:$)", "(?i)", "(?s:.)", "(?U)", "(?i:É|b)"}[r.IntN(12)])
			continue
		case n < 10:
			b.WriteString([]string{"(", "(", "(?:"}[r.IntN(3)] + anyPattern(r, deep-1) + ")")
		default:
			b.WriteString("(?:" + anyPattern(r, deep-1) + "|" + anyPattern(r, deep-1) + ")")
		}
		if r.IntN(3) == 0 {
			b.WriteString([]string{"*", "+", "?", "{2}", "{1,}", "{0,2}", "{1,3}", "{0}"}[r.IntN(8)] + []string{"", "?"}[r.IntN(2)])
		}
	}
	if r.IntN(6) == 0 {
		b.WriteString("|" + anyPattern(r, 0))
	}
	return b.String()
}

func anySearch(r *rand.Rand) ([]byte, []byte) {
	p := []byte(anyPattern(r, 2))
	if r.IntN(5) == 0 {
		p = damaged(r, p, `()[]*+?{}\|1a`)
	}
	if kinds.Match(p) {
		return anySearch(r) // though \Q\p is fine
	}
	// std.regexp has room for 512 steps.
	if re, err := syntax.Parse(string(p), syntax.Perl); err == nil {
		if prog, err := syntax.Compile(re.Simplify()); err != nil || len(prog.Inst) > 400 {
			return anySearch(r)
		}
	}
	return p, some(r, 14, "a", "b", "c", "ab", "A", "É", "é", "1", "-", " ", "\n", ".", "_", "{", "\xff")
}

// kinds is \pL and the like, which std.regexp has not.
var kinds = regexp.MustCompile(`(^|[^\\])(\\\\)*\\[pP]`)

// goPattern is nil for what std.regexp refuses: more than nine groups, \p, and
// what Go does not read.
func goPattern(p []byte) *regexp.Regexp {
	re, err := regexp.Compile(string(p))
	if err != nil || re.NumSubexp() > 9 || kinds.Match(p) {
		return nil
	}
	return re
}

var searchOps = []goOp{
	{"find", anySearch, func(a, b []byte) ([]byte, bool) {
		re := goPattern(a)
		if re == nil {
			return nil, false
		}
		var out strings.Builder
		for _, m := range re.FindAllSubmatchIndex(b, -1) {
			for i := 0; i < len(m); i += 2 {
				if m[i] >= 0 {
					fmt.Fprintf(&out, "%d,%d", m[i], m[i+1])
				}
				out.WriteByte(' ')
			}
			out.WriteByte('\n')
		}
		return []byte(out.String()), true
	}},
	{"resub", anySearch, func(a, b []byte) ([]byte, bool) {
		re := goPattern(a)
		if re == nil {
			return nil, false
		}
		return re.ReplaceAll(b, []byte("<$0|${1}$x$$$2>")), true
	}},
	{"requote", words2, yes(func(a, _ []byte) []byte { return []byte(regexp.QuoteMeta(string(a))) })},
}

func words2(r *rand.Rand) ([]byte, []byte) {
	return some(r, 10, "a", `\`, ".", "[", "é", "$", "-", "}"), nil
}
