// Package mutate implements `blaise mutate` (spec 15.2): it changes one
// operator or constant at a time in the program's functions and reports
// the changes that neither the checker nor any test notices.
//
// A program that computes the wrong result without breaking a rule is
// accepted like any other. A change that survives marks code whose result
// nothing pins down: a missing test, or a missing ensures clause.
package mutate

import (
	"fmt"
	"math/big"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/token"
)

// Mutant is one change to the program.
type Mutant struct {
	File     string
	Span     ast.Span
	Func     string
	From, To string // the source text before and after
	apply    func()
	undo     func()
}

func (m *Mutant) String() string {
	return fmt.Sprintf("%s:%d:%d: in %s: %s -> %s", m.File, m.Span.Start.Line, m.Span.Start.Col, m.Func, m.From, m.To)
}

// swaps is the replacement of each operator: a boundary moved, a test
// negated, an arithmetic operation reversed.
var swaps = map[token.Kind]token.Kind{
	token.Lt: token.Le, token.Le: token.Lt, token.Gt: token.Ge, token.Ge: token.Gt,
	token.Eq: token.Ne, token.Ne: token.Eq,
	token.Plus: token.Minus, token.Minus: token.Plus,
	token.AndAnd: token.OrOr, token.OrOr: token.AndAnd,
	token.PlusEq: token.MinusEq, token.MinusEq: token.PlusEq,
}

// Find lists the mutants of every function body in the project, tests and
// contracts excluded, in source order.
func Find(p *project.Project) []*Mutant {
	var files []*project.SourceFile
	for _, m := range p.Modules {
		if m.Std {
			continue // not the project's to test
		}
		files = append(files, m.ImplFiles()...)
	}
	if p.Main != nil {
		files = append(files, p.Main)
	}
	var out []*Mutant
	for _, f := range files {
		if f.AST == nil {
			continue
		}
		for _, it := range f.AST.Items {
			fn, ok := it.(*ast.FnDecl)
			if !ok || fn.Body == nil {
				continue
			}
			w := &walker{file: f.Path, fn: fn.Name.Name}
			ast.WalkInto(fn.Body, func(n any) bool {
				w.node(n)
				// Types are not computations: their bounds are checked, not run.
				_, isType := n.(ast.Type)
				return !isType
			})
			out = append(out, w.out...)
		}
	}
	return out
}

type walker struct {
	file, fn string
	out      []*Mutant
}

func (w *walker) add(sp ast.Span, from, to string, apply, undo func()) {
	w.out = append(w.out, &Mutant{File: w.file, Span: sp, Func: w.fn, From: from, To: to, apply: apply, undo: undo})
}

func (w *walker) node(n any) {
	switch x := n.(type) {
	case *ast.Binary:
		if to, ok := swaps[x.Op]; ok {
			from := x.Op
			w.add(x.Span, from.String(), to.String(), func() { x.Op = to }, func() { x.Op = from })
		}
	case *ast.AssignStmt:
		if to, ok := swaps[x.Op]; ok {
			from := x.Op
			w.add(x.Span, from.String(), to.String(), func() { x.Op = to }, func() { x.Op = from })
		}
	case *ast.BoolLit:
		from := x.Value
		w.add(x.Span, fmt.Sprint(from), fmt.Sprint(!from), func() { x.Value = !from }, func() { x.Value = from })
	case *ast.IntLit:
		v, ok := check.ParseInt(x.Text)
		if !ok {
			return
		}
		from := x.Text
		to := new(big.Int).Add(v, big.NewInt(1))
		if v.Sign() > 0 {
			to = new(big.Int).Sub(v, big.NewInt(1))
		}
		w.add(x.Span, from, to.String(), func() { x.Text = to.String() }, func() { x.Text = from })
	}
}
