// Drafting functions: what each parameter and the result become.

package cimport

import (
	"fmt"
	"strings"
)

// ------------------------------------------------------------------ functions

// fn renders one function, or the reason it is skipped.
func (g *drafter) fn(f *cfunc) (text, reason string) {
	if f.Skip != "" {
		return "", f.Skip
	}
	if f.Variadic {
		return "", "variadic"
	}
	x := &fnDraft{g: g, f: f, ownedIn: map[string]bool{}, made: -1}
	if reason = x.params(); reason != "" {
		return "", reason
	}
	ret, test, reason := x.result()
	if reason != "" {
		return "", reason
	}

	name := f.Name
	for _, m := range matchesOf(g.o) {
		if strings.HasSuffix(m, "_") && matches(m, name) {
			name = name[len(m):]
			break
		}
	}
	name = avoidKeyword(snake(name), "fn")
	if g.fns[name] {
		name = snake(f.Name)
	}
	g.fns[name] = true

	var b strings.Builder
	var sig, args []string
	for _, p := range x.ps {
		if p.skip {
			continue
		}
		if p.text != "" {
			sig = append(sig, p.text)
		}
		args = append(args, p.arg)
		if p.review != "" {
			fmt.Fprintf(&b, "  // review: %s\n", p.review)
		}
	}
	for _, r := range x.reviews {
		fmt.Fprintf(&b, "  // review: %s\n", r)
	}
	if f.Doc != "" {
		for _, l := range wrap(f.Doc, 74) {
			fmt.Fprintf(&b, "  /// %s\n", l)
		}
	}
	expr := fmt.Sprintf("%s(%s)", f.Name, strings.Join(args, ", "))
	if x.made >= 0 {
		// The handle comes out through a pointer.
		h := x.madeType
		expr = fmt.Sprintf("[&] { %s made = nullptr; return %s == 0 ? made : nullptr; }()", h.CType, expr)
		if canon(f.Ret, g.d.res).base == "void" {
			expr = fmt.Sprintf("[&] { %s made = nullptr; %s(%s); return made; }()", h.CType, f.Name, strings.Join(args, ", "))
		}
	}
	if x.unsigned {
		expr = "reinterpret_cast<const char*>(" + expr + ")"
	}
	or := ""
	if test != "" || x.cstr {
		g.needsErr = true
		or = " or " + g.errName
		if ret == "" {
			or = " -> or " + g.errName
		}
	}
	fmt.Fprintf(&b, "  fn %s(%s)%s%s\n", name, strings.Join(sig, ", "), ret, or)
	fmt.Fprintf(&b, "    = %q\n", expr)
	if test != "" {
		fmt.Fprintf(&b, "    %s\n", test)
	}
	if x.cstr {
		fmt.Fprintf(&b, "    nul -> %s.Failed\n", g.errName)
	}
	b.WriteString("    nothrow from type\n")
	for _, r := range x.requires {
		b.WriteString("    " + r + "\n")
	}
	return b.String(), ""
}

// fnDraft is one function being drafted.
type fnDraft struct {
	g        *drafter
	f        *cfunc
	ps       []param
	ownedIn  map[string]bool // the handle types it takes
	made     int             // the parameter through which it gives a handle, or -1
	madeType *handle
	cstr     bool // it passes a string that ends with a zero
	calls    bool // it takes a callback
	unsigned bool // its text comes as unsigned char
	reviews  []string
	requires []string
}

// params maps each C parameter to a Blaise parameter and its place in
// the expression, or gives the reason the function is skipped.
func (x *fnDraft) params() (reason string) {
	g, f := x.g, x.f
	x.ps = make([]param, len(f.Params))
	names := map[string]bool{}
	for i, cp := range f.Params {
		name := avoidKeyword(snake(cp.Name), "arg")
		if cp.Name == "" || names[name] {
			name = fmt.Sprintf("a%d", i+1)
		}
		names[name] = true
		x.ps[i].name = name
		if w, _ := callbackType(cp.Type, g.d.res); w != "" {
			x.calls = true
		}
	}
	for i := range x.ps {
		if x.ps[i].skip {
			continue
		}
		if r := x.param(i); r != "" {
			return r
		}
	}
	return ""
}

func (x *fnDraft) param(i int) (reason string) {
	g, cp, p := x.g, x.f.Params[i], &x.ps[i]
	if h := g.handles[handleKey(cp.Type)]; h != nil {
		x.ownedIn[h.CType] = true
		mode := "inout "
		if parseCType(cp.Type).constBase || x.f.Dirs[cp.Name] == "in" {
			mode = "" // the function only reads it
		}
		p.text = fmt.Sprintf("%s: %s%s", p.name, mode, h.Name)
		p.arg = "$" + p.name
		return ""
	}
	if t, cast := g.scalar(cp.Type); t != "" {
		p.text = fmt.Sprintf("%s: %s", p.name, t)
		p.arg = "$" + p.name
		if cast != "" {
			p.arg = fmt.Sprintf("static_cast<%s>($%s)", cast, p.name)
		}
		return ""
	}
	if whole, name := callbackType(cp.Type, g.d.res); whole != "" {
		cb := g.callback(whole, name)
		if cb == "" {
			return fmt.Sprintf("parameter %s is a function whose result cannot cross (%s)", cp.Name, whole)
		}
		p.text = fmt.Sprintf("%s: %s", p.name, cb)
		p.arg = "$" + p.name
		return ""
	}
	return x.pointer(i, canon(cp.Type, g.d.res))
}

// hasLength reports whether a length-named integer follows parameter i.
func (x *fnDraft) hasLength(i int) bool {
	return i+1 < len(x.f.Params) && isWholeInt(x.f.Params[i+1].Type, x.g) && lengthName(x.f.Params[i+1].Name)
}

// pointer maps the parameter i of type t: a struct, a string, a buffer when a
// length-named integer follows it, its length when the buffer is read and
// its capacity when it is written; otherwise a `set` scalar.
func (x *fnDraft) pointer(i int, t ctype) (reason string) {
	g, f := x.g, x.f
	cp, p := f.Params[i], &x.ps[i]
	if t.ptrs == 2 && x.made < 0 {
		if h := g.handles[t.base+"*"]; h == nil {
			h = g.handles[strings.TrimSuffix(handleKey(cp.Type), "*")]
			if h != nil {
				return x.makes(i, h)
			}
		} else {
			return x.makes(i, h)
		}
	}
	in := t.constBase || f.Dirs[cp.Name] == "in"
	if rec := g.record(t.base); rec != "" && t.ptrs <= 1 {
		x.structParam(i, t, rec, in)
		return ""
	}
	if g.wideText(cp.Type) {
		return fmt.Sprintf("parameter %s is wide text (%s)", cp.Name, cp.Type)
	}
	if t.ptrs != 1 {
		return fmt.Sprintf("parameter %s has type %s%s", cp.Name, cp.Type, g.noRecord(t))
	}
	elem, isNum := builtinInts[t.base]
	num := elem[g.wide]
	if t.base == "float" || t.base == "double" {
		num, isNum = map[string]string{"float": "F32", "double": "F64"}[t.base], true
	}
	switch {
	case t.base == "void" && x.calls && !x.hasLength(i):
		p.arg = "nullptr"
		p.review = fmt.Sprintf("%s is null: what C hands back to a callback is not needed", cp.Name)
		return ""
	case t.base == "char" && in && !x.hasLength(i):
		x.cstr = true
		p.text = fmt.Sprintf("%s: Text[max %d]", p.name, TextCapacity)
		p.arg = "$" + p.name + ".cstr"
		return ""
	case !isNum && t.base != "void":
		return fmt.Sprintf("parameter %s has type %s%s", cp.Name, cp.Type, g.noRecord(t))
	}
	if x.hasLength(i) {
		return x.buffer(i, t, num, in)
	}
	switch {
	case !isNum:
		return fmt.Sprintf("parameter %s is an untyped pointer (%s)", cp.Name, cp.Type)
	case in:
		return fmt.Sprintf("parameter %s reads one value through a pointer (%s)", cp.Name, cp.Type)
	case num == "F32" || num == "F64" || t.base == "char":
		return fmt.Sprintf("parameter %s is a pointer to a %s with no length (%s)", cp.Name, t.base, cp.Type)
	}
	p.text = fmt.Sprintf("%s: set %s", p.name, num)
	p.arg = fmt.Sprintf("$%s.ptr", p.name)
	return ""
}

// makes drafts the parameter i through which f gives a handle, as its result.
func (x *fnDraft) makes(i int, h *handle) string {
	x.made, x.madeType = i, h
	x.ps[i].arg = "&made"
	if canon(x.f.Ret, x.g.d.res).base != "void" {
		x.reviews = append(x.reviews, "0 is taken for success; whether a handle left by a failure has to be released")
	}
	return ""
}

// structParam drafts a parameter that is a struct, or points to one or more.
func (x *fnDraft) structParam(i int, t ctype, rec string, in bool) {
	f, p := x.f, &x.ps[i]
	switch {
	case t.ptrs == 0:
		p.text = fmt.Sprintf("%s: %s", p.name, rec)
		p.arg = "$" + p.name
	case in && x.hasLength(i):
		x.ps[i+1].skip = true
		p.text = fmt.Sprintf("%s: View[%s]", p.name, rec)
		p.arg = fmt.Sprintf("$%s.ptr, %s", p.name, x.length(i+1))
		p.review = fmt.Sprintf("%s as the length of %s", f.Params[i+1].Name, p.name)
	default:
		mode := "inout "
		switch {
		case in:
			mode = ""
		case f.Dirs[f.Params[i].Name] == "out":
			mode = "set "
		default:
			p.review = fmt.Sprintf("%s is one struct, changed in place; `set` if it is only written", p.name)
		}
		p.text = fmt.Sprintf("%s: %s%s", p.name, mode, rec)
		p.arg = "$" + p.name + ".ptr"
	}
}

// length is the C++ for the length of the view before parameter i. A view may be
// longer than i's type can say, so the caller shows that it is not.
func (x *fnDraft) length(i int) string {
	name := x.ps[i-1].name
	bits := map[string]int{"I8": 7, "U8": 8, "I16": 15, "U16": 16, "I32": 31, "U32": 32}
	t, _ := x.g.scalar(x.f.Params[i].Type)
	if b, ok := bits[t]; ok {
		x.requires = append(x.requires, fmt.Sprintf("requires %s.len <= %d", name, int64(1)<<b-1))
	}
	return "$" + name + ".len"
}

// buffer drafts a pointer to numbers and the length after it.
func (x *fnDraft) buffer(i int, t ctype, num string, in bool) string {
	f, p := x.f, &x.ps[i]
	cp := f.Params[i]
	if num == "Bool" {
		return fmt.Sprintf("parameter %s is an array of bool", cp.Name)
	}
	bytes := num == "" || num == "U8" || num == "I8"
	x.ps[i+1].skip = true
	ptr := "$" + p.name + ".ptr"
	if num == "I8" && (t.base != "char" || !in) {
		ptr = fmt.Sprintf("reinterpret_cast<%s%s*>(%s)", map[bool]string{true: "const "}[in], t.base, ptr)
	}
	switch {
	case in && t.base == "char":
		p.text = fmt.Sprintf("%s: Text[max %d]", p.name, Capacity)
	case in:
		p.text = fmt.Sprintf("%s: View[%s]", p.name, map[bool]string{true: "U8", false: num}[bytes])
	case bytes:
		p.text = fmt.Sprintf("%s: set Bytes[max %d]", p.name, Capacity)
	default:
		p.text = fmt.Sprintf("%s: set List[%s, max %d]", p.name, num, Capacity)
	}
	switch {
	case in && t.base == "char":
		p.arg = ptr + ", $" + p.name + ".len"
		p.review = fmt.Sprintf("%s as the length of %s", f.Params[i+1].Name, p.name)
	case in:
		p.arg = ptr + ", " + x.length(i+1)
		p.review = fmt.Sprintf("%s as the length of %s", f.Params[i+1].Name, p.name)
	default:
		p.arg = ptr + ", $" + p.name + ".cap"
		p.review = fmt.Sprintf("the capacity of %s (%d), and add `sets %s.len = result` if the result counts what was written", p.name, Capacity, p.name)
	}
	return ""
}

// result maps the C result: an owned handle tested for null, a Win32
// BOOL tested for zero, a string, a struct, a number, or nothing.
func (x *fnDraft) result() (ret, test, reason string) {
	g, f := x.g, x.f
	null := fmt.Sprintf("result null -> %s.Failed from inferred", g.errName)
	if x.made >= 0 {
		return " -> " + x.madeType.Name, null, ""
	}
	if h := g.handles[handleKey(f.Ret)]; h != nil {
		if x.ownedIn[h.CType] {
			return "", "", fmt.Sprintf("may return the %s it was given, which would then have two owners", h.CType)
		}
		return " -> " + h.Name, null, ""
	}
	if f.Ret == "BOOL" || f.Ret == "WINBOOL" {
		// Win32's BOOL is FALSE on failure, with the reason in GetLastError.
		return "", fmt.Sprintf("result zero -> %s.Failed from inferred", g.errName), ""
	}
	t := canon(f.Ret, g.d.res)
	if t.base == "void" && t.ptrs == 0 {
		return "", "", ""
	}
	if s, _ := g.scalar(f.Ret); s != "" {
		return " -> " + s, "", ""
	}
	if t.base == "unsigned char" && t.ptrs == 1 && t.constBase {
		x.unsigned = true
		x.reviews = append(x.reviews, "whether the bytes are text that ends with a zero")
	}
	if (t.base == "char" || x.unsigned) && t.ptrs == 1 && !g.wideText(f.Ret) {
		if !t.constBase {
			x.reviews = append(x.reviews, "whether the text has to be freed; it is copied and left")
		}
		x.reviews = append(x.reviews, fmt.Sprintf("the capacity of the result (%d): a longer one stops the program", TextCapacity))
		return fmt.Sprintf(" -> Text[max %d]", TextCapacity), null, ""
	}
	if t.ptrs == 0 {
		if r := g.record(t.base); r != "" {
			return " -> " + r, "", ""
		}
	}
	return "", "", "returns " + f.Ret + g.noRecord(t)
}
