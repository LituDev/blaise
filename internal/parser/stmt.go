// Types, blocks and statements.

package parser

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

func (p *parser) parseType() ast.Type {
	t := p.peek()
	if t.Kind == token.KwFn {
		return p.parseFnType()
	}
	if t.Kind != token.Ident {
		p.fail(t, "a type")
	}
	start := t.Pos
	if t.Text == "Int" && p.peekNext().Kind == token.KwIn {
		p.next()
		p.next()
		rt := &ast.RangeType{}
		p.inHead(func() {
			r, ok := p.upTo(p.parseBinary(0)).(*ast.RangeExpr)
			if !ok {
				p.fail(p.peek(), "'..' or '..=' between the bounds")
			}
			rt.Lo, rt.Hi, rt.Inclusive = r.Lo, r.Hi, r.Inclusive
		})
		if p.accept(token.Question) != nil {
			rt.Optional = true
		}
		rt.Span = p.spanFrom(start)
		return rt
	}
	nt := &ast.NamedType{}
	first := p.expectIdent("a type")
	if p.at(token.Dot) {
		p.next()
		mod := first
		nt.Module = &mod
		nt.Name = p.expectIdent("a type name")
	} else {
		nt.Name = first
	}
	if lb := p.accept(token.LBrack); lb != nil {
		lb.Role = token.RoleIndex
		p.inside(token.RBrack, "']'", func() {
			p.commas(func() { nt.Args = append(nt.Args, p.parseTypeArg()) })
		})
	}
	if p.accept(token.Question) != nil {
		nt.Optional = true
	}
	nt.Span = p.spanFrom(start)
	return nt
}

// parseFnType parses `fn(T, T) -> Bool`.
func (p *parser) parseFnType() ast.Type {
	start := p.next().Pos
	ft := &ast.FnType{}
	p.opens("'(' and the types of the parameters")
	p.list(token.RParen, "')'", func() { ft.Params = append(ft.Params, p.parseType()) })
	if p.accept(token.Arrow) != nil {
		if !p.at(token.KwOr) {
			ft.Result = p.parseType()
		}
		if p.accept(token.KwOr) != nil {
			ft.Error = p.parseType()
		}
	}
	ft.Span = p.spanFrom(start)
	return ft
}

func (p *parser) parseTypeArg() ast.TypeArg {
	t := p.peek()
	if t.Kind == token.Ident && t.Text == "max" {
		n := p.peekNext()
		if n.Kind == token.Int || n.Kind == token.Ident {
			p.next()
			return ast.TypeArg{Max: true, Size: p.parseSize()}
		}
	}
	if t.Kind == token.Int {
		return ast.TypeArg{Size: p.parseSize()}
	}
	return ast.TypeArg{Type: p.parseType()}
}

// parseSize parses an integer literal or a constant name.
func (p *parser) parseSize() ast.Expr {
	t := p.peek()
	switch t.Kind {
	case token.Int:
		p.next()
		return &ast.IntLit{Text: t.Text, Span: ast.Span{Start: t.Pos, End: t.End}}
	case token.Ident:
		p.next()
		return &ast.Name{Ident: ident(t)}
	}
	p.fail(t, "a size: an integer or a constant")
	return nil
}

func (p *parser) parseBlock() *ast.Block {
	open := p.expect(token.LBrace, "'{'")
	b := &ast.Block{}
	p.lines(open, func() { b.Stmts = append(b.Stmts, p.parseStmt()) })
	b.Span = p.spanFrom(open.Pos)
	return b
}

func (p *parser) parseStmt() ast.Stmt {
	t := p.peek()
	start := t.Pos
	switch t.Kind {
	case token.KwLet:
		p.next()
		s := &ast.LetStmt{Name: p.expectIdent("a name, or '_' to discard")}
		if p.accept(token.Colon) != nil {
			s.Type = p.parseType()
		}
		p.expect(token.Assign, "'='")
		s.Value = p.parseExpr()
		s.Span = p.spanFrom(start)
		return s
	case token.KwVar:
		p.next()
		s := &ast.VarStmt{Name: p.expectIdent("a name")}
		if p.accept(token.Colon) != nil {
			s.Type = p.parseType()
			if p.accept(token.Assign) != nil {
				s.Value = p.parseExpr()
			}
		} else {
			p.expect(token.Assign, "':' and a type, or '=' and a value")
			s.Value = p.parseExpr()
		}
		s.Span = p.spanFrom(start)
		return s
	case token.KwReturn, token.KwFail, token.KwBreak, token.KwContinue:
		return p.parseLeave()
	case token.KwExpect:
		p.next()
		return &ast.ExpectStmt{Cond: p.parseExpr(), Span: p.spanFrom(start)}
	case token.KwFor:
		return p.parseFor()
	case token.KwWhile:
		p.next()
		s := &ast.WhileStmt{Cond: p.parseCond()}
		s.Body = p.parseBlock()
		s.Span = p.spanFrom(start)
		return s
	case token.KwSelect:
		return p.parseSelect()
	case token.KwElse:
		p.errorAt(diag.SynUnexpected, t.Range(), "unexpected 'else' at the start of a statement; put it on the same line as the '}' before it", "a statement")
		panic(bailout{})
	}
	if p.atIdent("parallel") && p.peekNext().Kind == token.KwFor {
		return p.parseParallel()
	}
	x := p.parseExpr()
	switch op := p.peek(); op.Kind {
	case token.Assign, token.PlusEq, token.MinusEq, token.StarEq:
		p.next()
		if !isPlace(x) {
			p.errorAt(diag.SynBadPlace, x.ExprSpan().Range(), "the left side of an assignment must be a variable, field or element", "")
		}
		v := p.parseExpr()
		return &ast.AssignStmt{Op: op.Kind, Target: x, Value: v, Span: p.spanFrom(start)}
	}
	return &ast.ExprStmt{X: x, Span: p.spanFrom(start)}
}

func isPlace(x ast.Expr) bool {
	switch e := x.(type) {
	case *ast.Name:
		return true
	case *ast.Member:
		return isPlace(e.X)
	case *ast.Index:
		return isPlace(e.X)
	}
	return false
}

// parseLeave parses return, fail, break and continue.
func (p *parser) parseLeave() ast.Stmt {
	t := p.next()
	start := t.Pos
	value := func() ast.Expr {
		switch p.peek().Kind {
		case token.Newline, token.RBrace, token.EOF:
			return nil
		}
		return p.parseExpr()
	}
	switch t.Kind {
	case token.KwReturn:
		return &ast.ReturnStmt{Value: value(), Span: p.spanFrom(start)}
	case token.KwFail:
		return &ast.FailStmt{Value: value(), Span: p.spanFrom(start)}
	case token.KwBreak:
		return &ast.BreakStmt{Span: p.spanFrom(start)}
	}
	return &ast.ContinueStmt{Span: p.spanFrom(start)}
}

func (p *parser) parseFor() ast.Stmt {
	start := p.next().Pos
	s := &ast.ForStmt{}
	first := p.expectIdent("a loop variable")
	if p.accept(token.Comma) != nil {
		k := first
		s.Key = &k
		s.Var = p.expectIdent("a loop variable")
	} else {
		s.Var = first
	}
	p.expect(token.KwIn, "'in'")
	if p.atIdent("edit") && p.peekNext().Kind == token.Ident {
		p.next()
		s.Edit = true
	}
	p.inHead(func() {
		s.Iter = p.upTo(p.parseBinary(0))
		if p.atIdent("where") { // of other languages
			p.fail(p.peek(), "'{', and an if in the body")
		}
	})
	s.Body = p.parseBlock()
	s.Span = p.spanFrom(start)
	return s
}

func (p *parser) parseCond() (c ast.Cond) {
	p.inHead(func() {
		c.X = p.parseExpr()
		if p.accept(token.KwIs) != nil {
			c.Pat = p.parsePattern()
		}
	})
	return c
}

// parseSelect parses `select within: ms { arms }` (spec 13.5).
func (p *parser) parseSelect() ast.Stmt {
	start := p.next().Pos
	p.word("within", "'within:' and the longest wait in milliseconds")
	p.expect(token.Colon, "':'")
	s := &ast.SelectStmt{}
	p.inHead(func() { s.Within = p.parseBinary(0) })
	open := p.expect(token.LBrace, "'{' and the select arms")
	p.allLines(open, func() { s.Arms = append(s.Arms, p.parseSelectArm()) })
	s.Span = p.spanFrom(start)
	return s
}

func (p *parser) parseSelectArm() ast.SelectArm {
	t := p.peek()
	arm := ast.SelectArm{}
	if p.atIdent("timeout") && p.peekNext().Kind == token.Arrow {
		p.next()
		arm.Kind = ast.SelectTimeout
	} else {
		p.inHead(func() { arm.Chan = p.parsePostfix(p.parsePrimary()) })
		switch {
		case p.atIdent("closed"):
			p.next()
			arm.Kind = ast.SelectClosed
		case p.atIdent("ready"):
			p.next()
			arm.Kind = ast.SelectReady
		case p.at(token.LArrow):
			p.next()
			arm.Kind = ast.SelectSend
			n := p.expectIdent("the variable to send")
			arm.Value = &ast.Name{Ident: n}
		default:
			arm.Kind = ast.SelectRecv
		}
	}
	p.expect(token.Arrow, "'->' after the arm").Role = token.RoleArmArrow
	if arm.Kind == ast.SelectRecv {
		arm.Binder = p.binder("'|' and a name for the value received", "a name for the value received")
	}
	arm.Body = p.branch()
	arm.Span = p.spanFrom(t.Pos)
	return arm
}
