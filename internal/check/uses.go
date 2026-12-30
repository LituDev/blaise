package check

import (
	"fmt"
	"sort"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// Use is one place a declaration is named (`blaise refs`, spec 16).
type Use struct {
	File string
	Span ast.Span
	In   string // the enclosing item: a function, `test "..."`, a type
	Key  any    // what is named, as SymbolKey gives it
}

// variantKey names one variant of an enum.
type variantKey struct {
	e *types.Enum
	i int
}

// SymbolKey is what two references to the same declaration share: the
// object, the type for a type, the enum and index for a variant.
func SymbolKey(o Object) any {
	switch o := o.(type) {
	case *TypeObj:
		return o.T
	case *VariantObj:
		return variantKey{types.Origin(o.Enum).(*types.Enum), o.Index}
	}
	return o
}

// Lookup resolves a symbol as `blaise doc` reads it: `name`, `module.name`
// (the dotted path or its last segment) or `Type.Variant`. It returns the
// key of every declaration it names.
func (p *Program) Lookup(symbol string) []any {
	parts := strings.Split(symbol, ".")
	var out []any
	for _, m := range p.Mods {
		for k := len(parts) - 1; k >= 0; k-- {
			mod := strings.Join(parts[:k], ".")
			if k > 0 && m.Name != mod && !strings.HasSuffix(m.Name, "."+mod) {
				continue
			}
			if key := scopeKey(m, parts[k:]); key != nil {
				out = append(out, key)
			}
			break
		}
	}
	return out
}

func scopeKey(m *Mod, rest []string) any {
	if len(rest) == 0 || len(rest) > 2 {
		return nil
	}
	o, ok := m.Scope[rest[0]]
	if !ok {
		return nil
	}
	if len(rest) == 1 {
		return SymbolKey(o)
	}
	to, ok := o.(*TypeObj)
	if !ok {
		return nil
	}
	e, ok := to.T.(*types.Enum)
	if !ok {
		return nil
	}
	i, ok := e.Variant(rest[1])
	if !ok {
		return nil
	}
	return variantKey{e, i}
}

// Uses returns every reference to a declaration in the project, sorted by
// file and position. Local variables are left out.
func (p *Program) Uses() []Use {
	var out []Use
	seen := map[string]bool{}
	add := func(u Use) {
		k := fmt.Sprintf("%s:%d:%d:%v", u.File, u.Span.Start.Line, u.Span.Start.Col, u.Key)
		if !seen[k] {
			seen[k] = true
			out = append(out, u)
		}
	}
	files := append(append([]*project.SourceFile(nil), p.Proj.Files...), p.Proj.Imports...)
	for _, f := range files {
		if f.AST == nil {
			continue
		}
		for _, it := range f.AST.Items {
			in := itemLabel(it)
			ast.Walk(it, func(n any) {
				for _, u := range p.nodeUses(n) {
					u.File, u.In = f.Path, in
					add(u)
				}
			})
		}
	}
	for _, u := range p.Info.Named {
		u.In = enclosing(files, u)
		add(u)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return posLess(a.Span.Start, b.Span.Start)
	})
	return out
}

// nodeUses gives the references one AST node makes.
func (p *Program) nodeUses(n any) []Use {
	info := p.Info
	switch x := n.(type) {
	case *ast.NamedType:
		if t, ok := info.TypeRefs[x]; ok && userType(t) {
			return []Use{{Span: x.Span, Key: t}}
		}
	case *ast.RecordLit:
		if r, ok := info.Records[x]; ok {
			return []Use{{Span: x.Type.ExprSpan(), Key: types.Origin(r)}}
		}
	case ast.Pattern:
		if vo, ok := info.Pats[x]; ok && vo != nil {
			return []Use{{Span: x.PatSpan(), Key: SymbolKey(vo)}}
		}
	}
	if e, ok := n.(ast.Expr); ok {
		switch o := info.Refs[e].(type) {
		case nil, *Var, *Builtin:
		default:
			return []Use{{Span: e.ExprSpan(), Key: SymbolKey(o)}}
		}
	}
	return nil
}

// userType reports whether t is declared in the program, not built in.
func userType(t types.Type) bool {
	switch t := t.(type) {
	case *types.Record, *types.Owned, *types.Callback:
		return true
	case *types.Enum:
		return t.Module != ""
	}
	return false
}

func itemLabel(it ast.Item) string {
	if t, ok := it.(*ast.TestDecl); ok {
		kind := "test"
		if t.IsExample {
			kind = "example"
		}
		return kind + " " + t.Name
	}
	if id := it.ItemName(); id != nil {
		return id.Name
	}
	return ""
}

// enclosing names the item of u's file whose span holds u.
func enclosing(files []*project.SourceFile, u Use) string {
	for _, f := range files {
		if f.Path != u.File || f.AST == nil {
			continue
		}
		for _, it := range f.AST.Items {
			sp := it.ItemSpan()
			if !posLess(u.Span.Start, sp.Start) && posLess(u.Span.Start, sp.End) {
				return itemLabel(it)
			}
		}
	}
	return ""
}
