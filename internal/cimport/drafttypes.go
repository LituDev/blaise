// Drafting types: numbers, structs, strings and functions to call back.

package cimport

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ------------------------------------------------------------------ types

// scalar is the Blaise type of a number of the C type s, or "". cast is the C++
// type an argument has to be made, for an enum.
func (g *drafter) scalar(s string) (typ, cast string) {
	t := canon(s, g.d.res)
	if t.ptrs != 0 {
		return "", ""
	}
	switch t.base {
	case "float":
		return "F32", ""
	case "double":
		return "F64", ""
	}
	if bt, ok := builtinInts[t.base]; ok {
		return bt[g.wide], ""
	}
	if e := g.d.enums[t.base]; e != nil {
		g.enums[t.base] = true
		typ = "I32"
		for _, v := range e.values {
			if h := intHolding(v.value); h != "I32" {
				typ = h
			}
		}
		return typ, e.name
	}
	return "", ""
}

var arrayRe = regexp.MustCompile(`^(.*?)\s*((?:\[\d+\])+)$`)

// member is the Blaise type of a struct's member, or why it has none.
func (g *drafter) member(s string) (typ, reason string) {
	if t, _ := g.scalar(s); t != "" {
		return t, ""
	}
	if m := arrayRe.FindStringSubmatch(g.unalias(s)); m != nil {
		elem, cast := g.scalar(m[1])
		if elem == "" || elem == "Bool" || cast != "" {
			return "", "an array of " + m[1]
		}
		n := 1
		for _, d := range strings.FieldsFunc(m[2], func(r rune) bool { return r == '[' || r == ']' }) {
			k, _ := strconv.Atoi(d)
			n *= k
		}
		if n == 0 {
			return "", "an array of no length"
		}
		return fmt.Sprintf("Array[%s, %d]", elem, n), ""
	}
	t := canon(s, g.d.res)
	if t.ptrs == 0 {
		if r := g.record(t.base); r != "" {
			return r, ""
		}
	}
	return "", "of type " + s
}

// unalias follows a typedef of an array.
func (g *drafter) unalias(s string) string {
	for i := 0; i < 16; i++ {
		d, ok := g.d.res[strings.TrimPrefix(s, "const ")]
		if !ok || d == s {
			break
		}
		s = d
	}
	return s
}

// record drafts the struct key ("struct Color") when it is made of numbers,
// arrays of them and such structs, and gives its Blaise name, or "".
func (g *drafter) record(key string) string {
	if n, ok := g.records[key]; ok {
		return n
	}
	s := g.d.structs[key]
	if s == nil {
		return ""
	}
	g.records[key] = ""
	if s.bad != "" {
		g.why[key] = s.bad
		return ""
	}
	var b strings.Builder
	seen := map[string]bool{}
	for i, m := range s.fields {
		t, reason := g.member(m.Type)
		if reason != "" {
			g.why[key] = m.Name + " is " + reason
			return ""
		}
		name := avoidKeyword(snake(m.Name), "field")
		if seen[name] {
			name = fmt.Sprintf("f%d", i+1)
		}
		seen[name] = true
		fmt.Fprintf(&b, "    %s: %s", name, t)
		if name != m.Name {
			fmt.Fprintf(&b, " = %q", m.Name)
		}
		b.WriteString("\n")
	}
	spelled := key
	if short := strings.TrimPrefix(key, "struct "); g.d.res[short] != "" {
		spelled = short
	}
	name := g.typeName(key)
	g.records[key] = name
	g.types = append(g.types, fmt.Sprintf("  type %s = struct %q {\n%s  }\n", name, spelled, b.String()))
	return name
}

// wideText reports whether s is a pointer to wchar_t, which C++ keeps apart from
// every integer.
func (g *drafter) wideText(s string) bool {
	for i := 0; i < 16; i++ {
		t := parseCType(s)
		if t.base == "wchar_t" {
			return t.ptrs > 0
		}
		d, ok := g.d.res[t.base]
		if !ok {
			return false
		}
		s = d + strings.Repeat("*", t.ptrs)
	}
	return false
}

// noRecord says why the struct t is not a record.
func (g *drafter) noRecord(t ctype) string {
	if w := g.why[t.base]; w != "" {
		return ", which cannot be mirrored: " + w
	}
	if g.d.structs[t.base] == nil && strings.HasPrefix(t.base, "struct ") {
		return ", which only the library knows; --owned says what releases it"
	}
	return ""
}

// callback drafts the function pointer type whole, written as name in C, and
// gives its Blaise name.
func (g *drafter) callback(whole, name string) string {
	if n, ok := g.calls[whole]; ok {
		return n
	}
	ret, params := splitParams(whole)
	result := ""
	if canon(ret, g.d.res) != (ctype{base: "void"}) {
		t, _ := g.scalar(ret)
		if t == "" {
			return ""
		}
		result = " -> " + t
	}
	var sig, parts, left []string
	for i := 0; i < len(params); i++ {
		p, at := params[i], i+1
		t := canon(p, g.d.res)
		scalar, _ := g.scalar(p)
		elem, isNum := builtinInts[t.base]
		if t.base == "float" || t.base == "double" {
			elem[g.wide], isNum = map[string]string{"float": "F32", "double": "F64"}[t.base], true
		}
		rec := ""
		if t.ptrs <= 1 {
			rec = g.record(t.base)
		}
		n := fmt.Sprintf("a%d", at)
		switch {
		case scalar != "":
			sig = append(sig, n+": "+scalar)
			parts = append(parts, fmt.Sprintf("%s = \"$%d\"", n, at))
		case t.base == "char" && t.ptrs == 1 && t.constBase:
			sig = append(sig, fmt.Sprintf("%s: Text[max %d]", n, TextCapacity))
			parts = append(parts, fmt.Sprintf("%s = \"$%d\"", n, at))
		case rec != "":
			sig = append(sig, n+": "+rec)
			parts = append(parts, fmt.Sprintf("%s = \"%s$%d\"", n, strings.Repeat("*", t.ptrs), at))
		case isNum && t.ptrs == 1 && elem[g.wide] != "Bool" && i+1 < len(params) && isWholeInt(params[i+1], g):
			mode := "inout "
			if t.constBase {
				mode = ""
			}
			sig = append(sig, fmt.Sprintf("%s: %sView[%s]", n, mode, elem[g.wide]))
			parts = append(parts, fmt.Sprintf("%s.ptr = \"$%d\"", n, at), fmt.Sprintf("%s.len = \"$%d\"", n, at+1))
			left = append(left, fmt.Sprintf("$%d is taken for the length of %s", at+1, n))
			i++
		default:
			left = append(left, fmt.Sprintf("$%d (%s) is left out", at, p))
		}
	}
	bname := g.typeName(strings.TrimRight(name, "* "))
	if strings.Contains(name, "(") {
		bname = g.typeName("Callback")
	}
	g.calls[whole] = bname
	var b strings.Builder
	b.WriteString("  // review: say when C calls it: `during call`, `during library` or `on thread`.\n")
	b.WriteString("  // Until then it can touch no state\n")
	for _, l := range left {
		fmt.Fprintf(&b, "  // review: %s\n", l)
	}
	fmt.Fprintf(&b, "  callback %s(%s)%s = %q\n", bname, strings.Join(sig, ", "), result, name)
	for _, p := range parts {
		b.WriteString("    " + p + "\n")
	}
	g.types = append(g.types, b.String())
	return bname
}

func isWholeInt(s string, g *drafter) bool {
	t := canon(s, g.d.res)
	bt, ok := builtinInts[t.base]
	return ok && t.ptrs == 0 && bt[0] != "Bool"
}
