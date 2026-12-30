// parallel for (spec 9.1).

package parser

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

// atSecondBlock takes the words between the two blocks, `in order`, if they are
// next. They are words here only, and only this function knows them.
func (p *parser) atSecondBlock() bool {
	if n := p.peekNext(); !p.at(token.KwIn) || n.Kind != token.Ident || n.Text != "order" {
		return false
	}
	p.next()
	p.next()
	return true
}

// parseParallel parses `parallel for part in split(xs, size: n) { ... }`, and
// `in order |v| { ... }` after it.
func (p *parser) parseParallel() ast.Stmt {
	start := p.next().Pos
	p.next()
	s := &ast.ParallelStmt{Var: p.expectIdent("a name for a part")}
	p.expect(token.KwIn, "'in'")
	p.word("split", "split(list, size: n), which cuts what the loop shares out")
	p.splitArgs(s, p.opens("'(' and what to split"))
	s.Body = p.partBody(s.Var.Name)
	if p.atSecondBlock() {
		s.Binder = p.binder("'|' and a name for what a part gave", "a name for what a part gave")
		s.Order = p.parseBlock()
	}
	s.Span = p.spanFrom(start)
	return s
}

func (p *parser) partBody(part string) *ast.Block {
	p.parts = append(p.parts, part)
	defer func() { p.parts = p.parts[:len(p.parts)-1] }()
	return p.parseBlock()
}

// splitArgs parses what follows `split(`, to the closing parenthesis.
func (p *parser) splitArgs(s *ast.ParallelStmt, open *token.Token) {
	p.list(token.RParen, "')' or ','", func() {
		a := ast.SplitArg{Label: p.label()}
		a.Value = p.upTo(p.parseBinary(0))
		if a.Label != nil && a.Label.Name == "size" {
			s.Size = a.Value
		} else {
			a.Name = partName(a)
			s.Args = append(s.Args, a)
		}
	})
	if n := len(s.Args) - 1; s.Size == nil && n > 0 && s.Args[n].Label == nil && s.Args[n].Name == "size" {
		if v, ok := s.Args[n].Value.(*ast.Name); ok { // as in any call (6.2)
			s.Size, s.Args = v, s.Args[:n]
		}
	}
	if s.Size == nil || len(s.Args) == 0 {
		p.errorAt(diag.SynUnexpected, open.Range(), "split takes what to cut, and the size of a part", "split(list, size: n) or split(0..n, size: n)")
		panic(bailout{})
	}
}

// partName is what a part calls its piece of a: its label, or the last name of
// the list, x of world.x[0..n].
func partName(a ast.SplitArg) string {
	if a.Label != nil {
		return a.Label.Name
	}
	for e := a.Value; ; {
		switch x := e.(type) {
		case *ast.Name:
			// Of a list of the part of a loop around this one, what is after the dot.
			return x.Name[strings.LastIndexByte(x.Name, '.')+1:]
		case *ast.Member:
			return x.Name.Name
		case *ast.Index:
			e = x.X
		case *ast.Slice:
			e = x.X
		case *ast.Paren:
			e = x.X
		default:
			return ""
		}
	}
}
