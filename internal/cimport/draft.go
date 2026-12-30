// Drafting: from the functions clang found to the text of a contract.

package cimport

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/parser"
)

// ------------------------------------------------------------------ drafting

// TextCapacity is the placeholder capacity of a string.
const TextCapacity = 1024

type handle struct {
	Name, CType, Release, Origin string
}

type param struct {
	name   string
	text   string // the Blaise parameter
	arg    string // its place in the template
	skip   bool   // a length consumed by the buffer before it
	review string
}

// drafter holds what the functions of a contract share: the types they use,
// each drafted once, and the names taken.
type drafter struct {
	o        Options
	d        *decls
	wide     int // 1 for Windows, where long has 32 bits
	handles  map[string]*handle
	order    []*handle
	types    []string          // the structs and callbacks, in an order that declares each before its use
	records  map[string]string // struct key to Blaise type; "" for one that cannot be mirrored
	why      map[string]string // why it cannot
	calls    map[string]string // callback type to its name
	enums    map[string]bool   // those whose constants are wanted
	taken    map[string]bool   // type names
	fns      map[string]bool   // function names
	errName  string
	needsErr bool
}

// Draft renders the contract for fns, given what each typedef name
// resolves to. It is separate from Generate so it can be tested without
// clang.
func Draft(o Options, fns []*cfunc, res map[string]string) (string, error) {
	return draft(o, fns, &decls{res: res})
}

func draft(o Options, fns []*cfunc, d *decls) (string, error) {
	g := &drafter{
		o: o, d: d, handles: map[string]*handle{}, records: map[string]string{}, why: map[string]string{},
		calls: map[string]string{}, enums: map[string]bool{}, fns: map[string]bool{},
		taken: map[string]bool{"Bool": true, "Int": true, "Text": true, "Bytes": true, "List": true, "Array": true, "Queue": true, "View": true, "System": true, "Exit": true, "Chan": true, "Task": true, "Count": true, "Wrap": true, "Clock": true, "Env": true, "Args": true, "Out": true, "Net": true, "Fs": true, "FsRead": true},
	}
	if o.Windows {
		g.wide = 1
	}
	g.errName = pascal(o.Lib) + "Error"
	g.taken[g.errName] = true
	releases := g.ownedTypes(fns)

	var body, skipped []string
	for _, f := range fns {
		if releases[f.Name] {
			continue
		}
		text, reason := g.fn(f)
		if reason != "" {
			skipped = append(skipped, fmt.Sprintf("  // skipped %s: %s", f.Name, reason))
			continue
		}
		body = append(body, text)
	}
	return g.render(body, skipped)
}

// ownedTypes finds the handles that a function of fns releases, and gives the
// names of those functions.
func (g *drafter) ownedTypes(fns []*cfunc) map[string]bool {
	add := func(ct, release, origin string) {
		k := handleKey(ct)
		if g.handles[k] != nil {
			return
		}
		h := &handle{Name: g.typeName(strings.TrimRight(parseCType(ct).base, "*")), CType: k, Release: release, Origin: origin}
		g.handles[k] = h
		g.order = append(g.order, h)
	}
	keys := make([]string, 0, len(g.o.Owned))
	for k := range g.o.Owned {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		add(k, g.o.Owned[k], "annotation")
	}
	releases := map[string]bool{}
	for _, f := range fns {
		if g.isRelease(f) {
			add(f.Params[0].Type, f.Name, "inferred")
			releases[f.Name] = true
		}
	}
	for _, h := range g.order {
		releases[h.Release] = true
	}
	return releases
}

// typeName is the Blaise name of the C type called name, without the library's
// own and not taken yet.
func (g *drafter) typeName(name string) string {
	name = strings.TrimSpace(name)
	for _, p := range []string{"struct ", "union ", "enum "} {
		name = strings.TrimPrefix(name, p)
	}
	if lp := pascal(g.o.Lib); strings.HasPrefix(strings.ToLower(name), strings.ToLower(lp)) && len(name) > len(lp) {
		name = name[len(lp):]
	}
	if p := strings.TrimSuffix(matchesOf(g.o)[0], "_"); p != "" && p != "*" && strings.HasPrefix(name, p+"_") {
		name = name[len(p)+1:]
	}
	n := pascal(name)
	if n == strings.ToUpper(n) {
		n = n[:1] + strings.ToLower(n[1:])
	}
	if len(n) == 1 || n[0] >= '0' && n[0] <= '9' {
		n = "C" + strings.ToLower(n)
	}
	for g.taken[n] {
		n += "Type"
	}
	g.taken[n] = true
	return n
}

func (g *drafter) render(body, skipped []string) (string, error) {
	o := g.o
	var b strings.Builder
	fmt.Fprintf(&b, "// Drafted by `blaise import` from %s. Review it before use: ranges are\n", o.Header)
	b.WriteString("// the full C types, buffer capacities are placeholders, and guesses are\n")
	b.WriteString("// marked `from inferred` or `// review:`.\n\n")
	links := o.Links
	if len(links) == 0 {
		links = []string{o.Lib}
	}
	fmt.Fprintf(&b, "import cpp %q", o.Header)
	for _, l := range links {
		fmt.Fprintf(&b, " link %q", l)
	}
	b.WriteString(" {\n")
	for _, c := range g.constants() {
		b.WriteString(c)
	}
	for _, h := range g.order {
		if h.Origin == "inferred" {
			fmt.Fprintf(&b, "  // review: owned because %s releases it\n", h.Release)
		}
		fmt.Fprintf(&b, "  type %s = owned %q release %q\n", h.Name, h.CType, h.Release)
	}
	for _, t := range g.types {
		b.WriteString("\n" + t)
	}
	if g.needsErr {
		fmt.Fprintf(&b, "\n  error %s {\n    Failed\n  }\n", g.errName)
	}
	for _, t := range body {
		b.WriteString("\n" + t)
	}
	if len(skipped) > 0 {
		b.WriteString("\n")
		for _, s := range skipped {
			b.WriteString(s + "\n")
		}
	}
	b.WriteString("}\n")

	// The draft must be a contract blaise accepts as it is; anything else is
	// a bug here. Formatting it also settles the layout.
	var diags diag.List
	file := parser.ParseContract(o.Lib+".contract", b.String(), &diags)
	if diags.Len() > 0 {
		var e bytes.Buffer
		diags.WriteText(&e)
		return b.String(), fmt.Errorf("the draft does not parse (a bug in blaise import):\n%s", e.String())
	}
	return format.Format(file), nil
}

// constants are those that --match selects, and those of the enums that the
// functions take or return.
func (g *drafter) constants() []string {
	all := append([]cconst{}, g.d.consts...)
	keys := make([]string, 0, len(g.enums))
	for k := range g.enums {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		all = append(all, g.d.enums[k].values...)
	}
	var out []string
	seen := map[string]bool{}
	names := map[string]string{} // the value of each
	for _, c := range all {
		if seen[c.name] {
			continue
		}
		seen[c.name] = true
		name := g.constName(c.name)
		if v, ok := names[name]; ok && v != c.value {
			name = strings.ToUpper(snake(c.name))
		}
		for base, n := name, 2; names[name] != "" && names[name] != c.value; n++ {
			name = fmt.Sprintf("%s_%d", base, n)
		}
		if names[name] != "" {
			continue // __linux and __linux__ are LINUX, once
		}
		names[name] = c.value
		out = append(out, fmt.Sprintf("  const %s: %s = %s\n", name, intHolding(c.value), c.value))
	}
	if len(out) > 0 {
		out = append(out, "\n")
	}
	return out
}

func (g *drafter) constName(name string) string {
	short := name
	for _, m := range matchesOf(g.o) {
		if strings.HasSuffix(m, "_") && matches(m, name) {
			short = name[len(m):]
		}
	}
	if lp := strings.ToUpper(g.o.Lib) + "_"; short == name && strings.HasPrefix(name, lp) && len(name) > len(lp) {
		short = name[len(lp):]
	}
	if short[0] >= '0' && short[0] <= '9' {
		short = name
	}
	if short != strings.ToUpper(short) {
		short = snake(short)
	}
	return strings.Trim(strings.ToUpper(short), "_")
}

// intHolding is the integer type a constant of that value is passed as.
func intHolding(v string) string {
	n, err := strconv.ParseInt(v, 10, 64)
	switch {
	case err != nil:
		return "U64"
	case n >= math.MinInt32 && n <= math.MaxInt32:
		return "I32"
	case n >= 0 && n <= math.MaxUint32:
		return "U32"
	}
	return "I64"
}

// isRelease reports whether f looks like the function that frees a handle:
// named *_destroy, *_free, Destroy* and so on, taking one pointer to a struct,
// and returning nothing or how it went.
func (g *drafter) isRelease(f *cfunc) bool {
	if len(f.Params) != 1 {
		return false
	}
	ret := canon(f.Ret, g.d.res)
	_, isInt := builtinInts[ret.base]
	if ret.ptrs != 0 || ret.base != "void" && !isInt {
		return false
	}
	low := strings.ToLower(f.Name)
	words := strings.Split(snake(f.Name), "_")
	ok := false
	for _, s := range releaseSuffixes {
		if strings.HasSuffix(low, "_"+s) || (words[0] == s || len(words) > 1 && words[1] == s) {
			ok = true
		}
	}
	if !ok {
		return false
	}
	t := canon(f.Params[0].Type, g.d.res)
	return t.ptrs == 1 && (strings.HasPrefix(t.base, "struct ") || strings.HasPrefix(t.base, "union "))
}

// lengthName reports whether a parameter's name says it is the length or
// capacity of the buffer before it: len, size, count, max_bytes, frame_size,
// and the Windows cbBuffer, cchName and nSize.
func lengthName(name string) bool {
	low := strings.ToLower(name)
	for _, w := range []string{"len", "size", "count", "cap", "max", "bytes", "num", "nb"} {
		if strings.Contains(low, w) {
			return true
		}
	}
	if low == "n" {
		return true
	}
	for _, pre := range []string{"cb", "cch", "n"} {
		if strings.HasPrefix(name, pre) && len(name) > len(pre) && name[len(pre)] >= 'A' && name[len(pre)] <= 'Z' {
			return true
		}
	}
	return false
}

// matches reports whether the function name is selected by m: a prefix
// when m ends with an underscore, any with *, the exact name otherwise.
func matches(m, name string) bool {
	if m == "*" {
		return true
	}
	if strings.HasSuffix(m, "_") {
		return strings.HasPrefix(name, m) && len(name) > len(m)
	}
	return name == m
}

func matchesOf(o Options) []string {
	if len(o.Match) == 0 {
		return []string{o.Lib + "_"}
	}
	return o.Match
}

func wrap(s string, width int) []string {
	var out []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && len(line)+1+len(w) > width {
			out = append(out, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	if line != "" {
		out = append(out, line)
	}
	return out
}
