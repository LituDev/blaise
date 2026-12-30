package check

import (
	"fmt"
	"strings"
)

// A comparison of floats says nothing of an integer, but it may be the condition
// under which something is known of one, as after `if x < 0.5 { xs.push(1) }`. So
// for a proof about integers each comparison becomes a Bool of which nothing is
// known but that it is the same one in every fact. That proves no more than the
// facts do.

// floatless is a fact without its floats, and the Bools that it has for them.
type floatless struct {
	fact  string // "" when it says something else of floats
	bools []string
}

// withoutFloats gives the declarations and the facts without floats.
func (fc *fnCtx) withoutFloats(facts []string) (ds, fs []string) {
	floats := map[string]bool{}
	for _, d := range fc.decls {
		if strings.Contains(d, "FloatingPoint") {
			if parts := strings.SplitN(d, "|", 3); len(parts) == 3 {
				floats[parts[1]] = true
			}
			continue
		}
		ds = append(ds, d)
	}
	if len(ds) == len(fc.decls) {
		return fc.decls, facts
	}
	if fc.floatless == nil {
		fc.floatless = map[string]floatless{}
	}
	declared := map[string]bool{}
	for _, f := range facts {
		if !strings.Contains(f, "fp") && !namesOne(f, floats) {
			fs = append(fs, f)
			continue
		}
		fl, ok := fc.floatless[f]
		if !ok {
			t := &floatTerms{src: f, floats: floats}
			if text, isFloat := t.term(); !isFloat && !t.bad {
				fl = floatless{text, t.bools}
			}
			fc.floatless[f] = fl
		}
		if fl.fact == "" {
			continue
		}
		for _, b := range fl.bools {
			if !declared[b] {
				declared[b] = true
				ds = append(ds, fmt.Sprintf("(declare-const %s Bool)", b))
			}
		}
		fs = append(fs, fl.fact)
	}
	return ds, fs
}

// namesOne reports whether the term f has one of the names.
func namesOne(f string, names map[string]bool) bool {
	for parts := strings.Split(f, "|"); len(parts) > 2; parts = parts[2:] {
		if names[parts[1]] {
			return true
		}
	}
	return false
}

// namesOnly reports whether all names in the term f are among the names.
func namesOnly(f string, names map[string]bool) bool {
	for parts := strings.Split(f, "|"); len(parts) > 2; parts = parts[2:] {
		if !names[parts[1]] {
			return false
		}
	}
	return true
}

// floatTerms reads one fact.
type floatTerms struct {
	src    string
	at     int
	floats map[string]bool
	bools  []string
	bad    bool // a float where only a comparison is understood
}

// term reads the next term, and gives it without floats, or says that it is one.
func (t *floatTerms) term() (string, bool) {
	for t.at < len(t.src) && t.src[t.at] == ' ' {
		t.at++
	}
	start := t.at
	if t.at >= len(t.src) {
		t.bad = true
		return "", false
	}
	switch t.src[t.at] {
	case '|':
		end := strings.IndexByte(t.src[t.at+1:], '|')
		if end < 0 {
			t.bad = true
			return "", false
		}
		t.at += end + 2
		return t.src[start:t.at], t.floats[t.src[start+1:t.at-1]]
	case '(':
		return t.list()
	}
	for t.at < len(t.src) && !strings.ContainsRune(" ()", rune(t.src[t.at])) {
		t.at++
	}
	return t.src[start:t.at], false
}

func (t *floatTerms) list() (string, bool) {
	start := t.at
	t.at++
	var parts []string
	var isFloat []bool
	some := false
	for !t.bad {
		for t.at < len(t.src) && t.src[t.at] == ' ' {
			t.at++
		}
		if t.at < len(t.src) && t.src[t.at] == ')' {
			t.at++
			break
		}
		p, f := t.term()
		parts, isFloat = append(parts, p), append(isFloat, f)
		some = some || f
	}
	if t.bad || len(parts) == 0 {
		t.bad = true
		return "", false
	}
	switch head := parts[0]; {
	case head == "fp.eq", head == "fp.lt", head == "fp.leq", head == "fp.gt", head == "fp.geq",
		strings.HasPrefix(head, "fp.is"), some && (head == "=" || head == "distinct"):
		b := "|" + strings.ReplaceAll(t.src[start:t.at], "|", "'") + "|"
		t.bools = append(t.bools, b)
		return b, false
	case head == "fp", strings.HasPrefix(head, "fp."), strings.HasPrefix(head, "(_ to_fp"), head == "_" && strings.Contains(t.src[start:t.at], "FloatingPoint"):
		return t.src[start:t.at], true
	case head == "select" && isFloat[1]:
		return t.src[start:t.at], true
	case head == "ite" && len(parts) == 4 && (isFloat[2] || isFloat[3]):
		return t.src[start:t.at], true
	case some:
		t.bad = true
	}
	return "(" + strings.Join(parts, " ") + ")", false
}
