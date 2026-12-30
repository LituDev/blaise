// Unused items (spec 3): a private item that no code outside the tests
// reaches is a compile error (C032). A function only a test calls is not
// used by the program; it is code the program carries and never runs.
//
// What the program uses is what it reaches from its roots: the public items
// of each module and main. A use counts from the item it is written in, so a
// function that only calls itself, or two that only call each other, are
// unused. An item declared in a .test.blz is a helper of the tests, and is used
// when a test reaches it.

package check

import (
	"cmp"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

type itemAt struct {
	mod  string
	name string // the item's label: its name, or "test ..." for a test
}

func (c *checker) checkUnusedItems(live []*Mod, uses []Use) {
	if c.unanswered != nil {
		return // as below
	}
	for _, d := range c.diags.Items {
		switch d.Code {
		case diag.CheckUnused, diag.CheckUnusedUse, diag.CheckTestOnly:
		default:
			return // a body with errors may not have recorded what it names
		}
	}
	modOf := map[string]*Mod{}
	for _, m := range live {
		for _, f := range m.Files {
			modOf[f.Path] = m
		}
	}
	// The item each declaration key belongs to.
	owner := map[any]itemAt{}
	for _, m := range live {
		for name, o := range m.Scope {
			if fn, isFn := o.(*Func); isFn && fn.Foreign != nil {
				continue
			}
			owner[SymbolKey(o)] = itemAt{m.Name, name}
		}
	}
	// The items each item names.
	edges := map[itemAt][]itemAt{}
	var tests []itemAt
	for _, u := range uses {
		m := modOf[u.File]
		if m == nil {
			continue
		}
		from := itemAt{m.Name, u.In}
		key := u.Key
		if v, ok := key.(variantKey); ok {
			key = types.Type(v.e)
		}
		to, ok := owner[key]
		if !ok || to == from {
			continue
		}
		edges[from] = append(edges[from], to)
		if strings.HasPrefix(u.In, "test ") || strings.HasPrefix(u.In, "example ") {
			tests = append(tests, from)
		}
	}
	// A table brings its row and id types with it.
	for _, m := range live {
		for _, t := range m.Tables {
			from := itemAt{m.Name, t.T.Name}
			edges[from] = append(edges[from], itemAt{m.Name, t.T.Row.Name}, itemAt{m.Name, t.T.Id.Name})
		}
	}
	var roots []itemAt
	for _, m := range live {
		if m.TestOnly {
			continue // reached from tests only
		}
		for name := range m.Public {
			roots = append(roots, itemAt{m.Name, name})
		}
		if m.Name == "main" {
			roots = append(roots, itemAt{m.Name, "main"})
		}
	}
	program, withTests := spread(roots, edges), spread(append(roots, tests...), edges)
	for _, m := range live {
		if m.Std {
			continue // looked at in its own project; its uses are not in uses
		}
		for _, f := range m.Files {
			if f.IsSurface {
				continue
			}
			for _, it := range f.AST.Items {
				id := it.ItemName()
				if id == nil || m.Public[id.Name] && !m.TestOnly {
					continue
				}
				at := itemAt{m.Name, id.Name}
				switch {
				case program[at]:
				case f.IsTest && withTests[at]:
				case withTests[at]:
					c.errorf(diag.CheckUnusedItem, f, id.Span, "%s %s is used only by tests; code the program never runs belongs in the .test.blz or nowhere", itemKindOf(it), id.Name)
				default:
					c.errorf(diag.CheckUnusedItem, f, id.Span, "%s %s is never used", itemKindOf(it), id.Name)
				}
			}
		}
	}
}

// itemWords says what an item is, where the word that starts it does not.
var itemWords = map[string]string{"const": "constant", "enum": "type", "error": "type", "callback": "type", "fn": "function"}

func itemKindOf(it ast.Item) string {
	word, _ := ast.Head(it)
	return cmp.Or(itemWords[word], word)
}

// checkTestOnly reports code of the program that names an item declared in
// a .test.blz (C033). Such an item is test code, as Rust's #[cfg(test)]: the
// program build does not have it.
func (c *checker) checkTestOnly(live []*Mod, uses []Use) {
	inTest := map[any]string{} // key -> the .test.blz that declares it
	isTest := map[string]bool{}
	for _, m := range live {
		for _, f := range m.Files {
			if !f.IsTest {
				continue
			}
			isTest[f.Path] = true
			for _, it := range f.AST.Items {
				id := it.ItemName()
				if id == nil {
					continue
				}
				o, ok := m.Scope[id.Name]
				if !ok {
					continue
				}
				inTest[SymbolKey(o)] = f.Path
				if to, ok := o.(*TableObj); ok {
					inTest[types.Type(to.T.Row)] = f.Path
					inTest[types.Type(to.T.Id)] = f.Path
				}
			}
		}
	}
	if len(inTest) == 0 {
		return
	}
	files := map[string]*project.SourceFile{}
	for _, m := range live {
		for _, f := range m.Files {
			files[f.Path] = f
		}
	}
	for _, u := range uses {
		f := files[u.File]
		if f == nil || isTest[u.File] {
			continue
		}
		key := u.Key
		if v, ok := key.(variantKey); ok {
			key = types.Type(v.e)
		}
		if where, ok := inTest[key]; ok {
			c.errorf(diag.CheckTestOnly, f, u.Span, "this names what %s declares, which only the test build has; move it to the .blz or the use to a test", where)
		}
	}
}
