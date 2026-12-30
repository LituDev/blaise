// C types and names: how a C declaration's spelling maps to Blaise.

package cimport

import (
	"strings"

	"github.com/LituDev/blaise/internal/token"
)

// ------------------------------------------------------------------ C types

// ctype is a C type split into its base and pointer levels. Qualifiers of
// the pointee are kept in constBase.
type ctype struct {
	base      string
	ptrs      int
	constBase bool
}

func parseCType(s string) ctype {
	s = strings.TrimSpace(s)
	var t ctype
	if strings.ContainsAny(s, "()[]") {
		t.base = s
		return t
	}
	for strings.HasSuffix(s, "*") || strings.HasSuffix(s, "const") || strings.HasSuffix(s, "restrict") {
		switch {
		case strings.HasSuffix(s, "*"):
			t.ptrs++
			s = strings.TrimSpace(s[:len(s)-1])
		case strings.HasSuffix(s, "const"):
			s = strings.TrimSpace(s[:len(s)-5])
		default:
			s = strings.TrimSpace(s[:len(s)-8])
		}
	}
	var words []string
	for _, w := range strings.Fields(s) {
		switch w {
		case "const":
			t.constBase = true
		case "volatile", "restrict", "__restrict":
		default:
			words = append(words, w)
		}
	}
	t.base = strings.Join(words, " ")
	return t
}

// handleKey is how a C type is matched against owned handles: no spaces,
// no const.
func handleKey(s string) string {
	t := parseCType(s)
	return t.base + strings.Repeat("*", t.ptrs)
}

var builtinInts = map[string][2]string{
	// C type: {Blaise type, Blaise type on Windows}
	"char":               {"I8", "I8"},
	"signed char":        {"I8", "I8"},
	"unsigned char":      {"U8", "U8"},
	"short":              {"I16", "I16"},
	"unsigned short":     {"U16", "U16"},
	"int":                {"I32", "I32"},
	"unsigned int":       {"U32", "U32"},
	"long":               {"I64", "I32"},
	"unsigned long":      {"U64", "U32"},
	"long long":          {"I64", "I64"},
	"unsigned long long": {"U64", "U64"},
	"_Bool":              {"Bool", "Bool"},
	"bool":               {"Bool", "Bool"},
}

func isBuiltin(b string) bool {
	if _, ok := builtinInts[b]; ok {
		return true
	}
	switch b {
	case "void", "float", "double", "long double":
		return true
	}
	return strings.HasPrefix(b, "struct ") || strings.HasPrefix(b, "union ") || strings.HasPrefix(b, "enum ")
}

// canon follows typedefs until the base is builtin, keeping the pointer
// levels and constness gathered on the way.
func canon(s string, res map[string]string) ctype {
	t := parseCType(s)
	for i := 0; i < 16 && !isBuiltin(t.base); i++ {
		d, ok := res[t.base]
		if !ok || d == "" || strings.ContainsAny(d, "()[]") {
			break
		}
		// A const on a typedef of a pointer qualifies the pointer, not
		// what it points to.
		u := parseCType(d)
		if u.ptrs == 0 {
			u.constBase = u.constBase || t.constBase
		}
		u.ptrs += t.ptrs
		t = u
	}
	return t
}

// ------------------------------------------------------------------ names

var releaseSuffixes = []string{"destroy", "free", "delete", "release", "close", "unref", "finalize", "unload"}

// snake turns a C name into a Blaise value name: GetTickCount64 becomes
// get_tick_count64, lpFlags lp_flags.
func snake(s string) string {
	var b strings.Builder
	r := []rune(s)
	for i, c := range r {
		up := c >= 'A' && c <= 'Z'
		if up && i > 0 {
			prev := r[i-1]
			nextLower := i+1 < len(r) && r[i+1] >= 'a' && r[i+1] <= 'z'
			if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || (prev >= 'A' && prev <= 'Z' && nextLower) {
				b.WriteByte('_')
			}
		}
		switch {
		case up:
			b.WriteRune(c - 'A' + 'a')
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	for strings.Contains(out, "__") {
		out = strings.ReplaceAll(out, "__", "_")
	}
	out = strings.Trim(out, "_")
	if out == "" || out[0] >= '0' && out[0] <= '9' {
		out = "n" + out
	}
	return out
}

// pascal turns a C type name into a Blaise type name.
func pascal(s string) string {
	var b strings.Builder
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == ' ' }) {
		if strings.ToUpper(part) == part {
			part = strings.ToLower(part)
		}
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	if b.Len() == 0 {
		return "Handle"
	}
	return b.String()
}

func avoidKeyword(name, suffix string) string {
	if _, kw := token.Keywords[name]; kw {
		return name + "_" + suffix
	}
	return name
}

// callbackType is the function pointer that s stands for, spelled whole, and the
// name to write for it; "" when it is none.
func callbackType(s string, res map[string]string) (whole, name string) {
	name = strings.TrimSpace(s)
	t := name
	for i := 0; i < 16; i++ {
		if strings.Contains(t, "(*)(") {
			return t, name
		}
		if strings.HasSuffix(t, "*") { // a pointer to a function type
			if d := res[strings.TrimSpace(strings.TrimSuffix(t, "*"))]; strings.Contains(d, "(") && !strings.Contains(d, "(*") {
				return strings.Replace(d, "(", "(*)(", 1), name
			}
		}
		d, ok := res[strings.TrimPrefix(t, "const ")]
		if !ok || d == t {
			return "", ""
		}
		t = d
	}
	return "", ""
}

// splitParams splits the parameter list of the function pointer type whole.
func splitParams(whole string) (ret string, params []string) {
	i := strings.Index(whole, "(*)(")
	ret = strings.TrimSpace(whole[:i])
	list := strings.TrimSuffix(strings.TrimSpace(whole[i+4:]), ")")
	depth, from := 0, 0
	for j := 0; j <= len(list); j++ {
		if j == len(list) || list[j] == ',' && depth == 0 {
			if p := strings.TrimSpace(list[from:j]); p != "" && p != "void" {
				params = append(params, p)
			}
			from = j + 1
			continue
		}
		switch list[j] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		}
	}
	return ret, params
}
