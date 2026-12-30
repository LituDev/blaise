// Package query answers questions about a project without reading function
// bodies (spec 16): a module's public surface (`blaise summary`) and one
// symbol's declaration (`blaise doc`). Both work on the parsed files alone.
package query

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/project"
)

// Item is one declaration as a reader sees it: its documentation and its
// text without the body.
type Item struct {
	Module string `json:"module"` // dotted path, "main", or a contract's library name
	Kind   string `json:"kind"`   // fn, type, enum, error, table, state, const, callback
	Name   string `json:"name"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Doc    string `json:"doc,omitempty"`
	Text   string `json:"text"` // the declaration as written, without a function body
}

// Module is a module's public surface.
type Module struct {
	Name     string   `json:"name"`
	File     string   `json:"file"`          // where the surface is read from
	Doc      string   `json:"doc,omitempty"` // the comment that opens the file
	Uses     []string `json:"uses,omitempty"`
	Items    []*Item  `json:"items"`
	Examples []string `json:"examples,omitempty"` // names of the surface's examples
}

// source is one module's files: the surface a reader may rely on, and the
// implementation when the module has one.
type source struct {
	name    string
	surface *project.SourceFile   // .api.blz, main.blz or the .contract
	impl    []*project.SourceFile // the .blz behind a .api.blz and its parts, for private items
}

func sources(p *project.Project) []source {
	var out []source
	for _, m := range p.Modules {
		switch {
		case m.Surface != nil:
			out = append(out, source{m.Name, m.Surface, m.ImplFiles()})
		case m.Impl != nil:
			out = append(out, source{m.Name, m.Impl, nil})
		case m.TestOnly:
			out = append(out, source{m.Name, m.Tests, nil})
		}
	}
	for _, f := range p.Imports {
		out = append(out, source{f.Library(), f, nil})
	}
	if p.Main != nil {
		out = append(out, source{"main", p.Main, nil})
	}
	return out
}

// matches reports whether name, as typed, names module m: its dotted path
// or its last segment.
func matches(m, name string) bool {
	return m == name || strings.HasSuffix(m, "."+name)
}

// useStd adds to p the modules of the standard library that mod names, and
// reports whether there are any.
func useStd(p *project.Project, mod string) bool {
	found := false
	for _, n := range project.StdModules() {
		if matches(n, mod) {
			p.UseStd(n)
			found = true
		}
	}
	return found
}

// Summary returns the public surface of the modules named, or of every
// module when name is "". A name that is not in the project is looked for in
// the standard library, so a module can be read before it is used.
func Summary(p *project.Project, name string) ([]*Module, error) {
	out := summaries(p, name)
	if len(out) == 0 && name != "" && useStd(p, name) {
		out = summaries(p, name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no module named %s", name)
	}
	return out, nil
}

func summaries(p *project.Project, name string) []*Module {
	var out []*Module
	for _, s := range sources(p) {
		if name != "" && !matches(s.name, name) {
			continue
		}
		out = append(out, summarize(s))
	}
	return out
}

func summarize(s source) *Module {
	m := &Module{Name: s.name, File: s.surface.Path, Doc: header(s.surface.Src), Items: []*Item{}}
	if s.surface.AST == nil {
		return m
	}
	for _, u := range s.surface.AST.Uses {
		var parts []string
		for _, id := range u.Path {
			parts = append(parts, id.Name)
		}
		m.Uses = append(m.Uses, strings.Join(parts, "."))
	}
	for _, it := range s.surface.AST.Items {
		if t, ok := it.(*ast.TestDecl); ok {
			if t.IsExample {
				m.Examples = append(m.Examples, unquote(t.Name))
			}
			continue
		}
		if i := item(s.name, s.surface, it); i != nil {
			m.Items = append(m.Items, i)
		}
	}
	return m
}

// header returns the // comment that opens a file, which says what the
// module is for and often how it is used.
func header(src string) string {
	var out []string
	for l := range strings.SplitSeq(src, "\n") {
		text, ok := strings.CutPrefix(l, "//")
		if !ok || strings.HasPrefix(text, "/") {
			break
		}
		out = append(out, strings.TrimPrefix(text, " "))
	}
	return strings.Join(out, "\n")
}

func unquote(s string) string {
	return strings.TrimSuffix(strings.TrimPrefix(s, `"`), `"`)
}

func item(mod string, f *project.SourceFile, it ast.Item) *Item {
	id := it.ItemName()
	if id == nil {
		return nil
	}
	kind, doc := ast.Head(it)
	i := &Item{Module: mod, Name: id.Name, Kind: kind, File: f.Path, Line: it.ItemSpan().Start.Line}
	end := it.ItemSpan().End
	if d, ok := it.(*ast.FnDecl); ok && d.Body != nil {
		end = d.Body.Span.Start
	}
	i.Doc = strings.Join(doc.Lines, "\n")
	start := it.ItemSpan().Start
	text := strings.TrimRight(slice(f.Src, start.Line, start.Col, end.Line, end.Col), " \t\n")
	i.Text = dedent(text, start.Col-1)
	return i
}

// dedent removes up to n leading spaces from every line but the first,
// which the slice already starts at its item: items inside a contract's
// import block are indented.
func dedent(text string, n int) string {
	if n <= 0 {
		return text
	}
	lines := strings.Split(text, "\n")
	for k := 1; k < len(lines); k++ {
		l := lines[k]
		m := 0
		for m < n && m < len(l) && l[m] == ' ' {
			m++
		}
		lines[k] = l[m:]
	}
	return strings.Join(lines, "\n")
}

// slice returns the source between two 1-based line:column positions; the
// columns count bytes.
func slice(src string, l1, c1, l2, c2 int) string {
	off := func(line, col int) int {
		o := 0
		for l := 1; l < line; l++ {
			n := strings.IndexByte(src[o:], '\n')
			if n < 0 {
				return len(src)
			}
			o += n + 1
		}
		return min(o+col-1, len(src))
	}
	a, b := off(l1, c1), off(l2, c2)
	if a > b {
		return ""
	}
	return src[a:b]
}

// Format renders an item as it would read in a surface file.
func (i *Item) Format() string {
	var b strings.Builder
	for _, l := range strings.Split(i.Doc, "\n") {
		if i.Doc == "" {
			break
		}
		if l == "" {
			b.WriteString("///\n")
		} else {
			b.WriteString("/// " + l + "\n")
		}
	}
	b.WriteString(i.Text)
	return b.String()
}

// Format renders a module's surface: a header, the declarations, and the
// names of its examples.
func (m *Module) Format() string {
	var b strings.Builder
	fmt.Fprintf(&b, "// module %s (%s)\n", m.Name, m.File)
	if m.Doc != "" {
		for l := range strings.SplitSeq(m.Doc, "\n") {
			b.WriteString(strings.TrimRight("// "+l, " ") + "\n")
		}
	}
	for _, u := range m.Uses {
		fmt.Fprintf(&b, "use %s\n", u)
	}
	for _, it := range m.Items {
		b.WriteString("\n" + it.Format() + "\n")
	}
	if len(m.Examples) > 0 {
		b.WriteString("\n")
		for _, e := range m.Examples {
			fmt.Fprintf(&b, "// example %q\n", e)
		}
	}
	return b.String()
}

// Find returns the declarations a symbol names: `name`, `module.name` (the
// module's dotted path or last segment), or `Type.Variant`, which returns
// the enum. A public function is found in its module's surface, where its
// documentation is. As in Summary, the standard library comes last.
func Find(p *project.Project, symbol string) []*Item {
	parts := strings.Split(symbol, ".")
	out := find(p, parts)
	for k := len(parts) - 1; k > 0 && len(out) == 0; k-- {
		if useStd(p, strings.Join(parts[:k], ".")) {
			out = find(p, parts)
		}
	}
	return out
}

func find(p *project.Project, parts []string) []*Item {
	var out []*Item
	for _, s := range sources(p) {
		for k := len(parts) - 1; k >= 0; k-- {
			mod := strings.Join(parts[:k], ".")
			if k > 0 && !matches(s.name, mod) {
				continue
			}
			rest := parts[k:]
			if len(rest) > 2 {
				continue
			}
			found := false
			for _, f := range append([]*project.SourceFile{s.surface}, s.impl...) {
				if f == nil || f.AST == nil || found {
					continue
				}
				for _, it := range f.AST.Items {
					if i := findIn(s.name, f, it, rest); i != nil {
						out = append(out, i)
						found = true
					}
				}
			}
			break
		}
	}
	return out
}

func findIn(mod string, f *project.SourceFile, it ast.Item, rest []string) *Item {
	id := it.ItemName()
	if id == nil || id.Name != rest[0] {
		return nil
	}
	if len(rest) == 2 {
		e, ok := it.(*ast.EnumDecl)
		if !ok {
			return nil
		}
		found := false
		for _, v := range e.Variants {
			found = found || v.Name.Name == rest[1]
		}
		if !found {
			return nil
		}
	}
	return item(mod, f, it)
}
