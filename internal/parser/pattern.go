// if, match and patterns.

package parser

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/token"
)

func (p *parser) parseIf() ast.Expr {
	start := p.next().Pos
	e := &ast.IfExpr{Cond: p.parseCond()}
	e.Then = p.parseBlock()
	if p.at(token.KwElse) {
		p.next()
		if p.at(token.KwIf) {
			e.Else = p.parseIf()
		} else {
			e.Else = &ast.BlockExpr{Block: p.parseBlock()}
		}
	}
	e.Span = p.spanFrom(start)
	return e
}

func (p *parser) parseMatch() ast.Expr {
	start := p.next().Pos
	m := &ast.MatchExpr{}
	p.inHead(func() { m.X = p.parseBinary(0) })
	open := p.expect(token.LBrace, "'{' and the match arms")
	p.allLines(open, func() {
		arm := ast.MatchArm{Pat: p.parsePattern()}
		p.expect(token.Arrow, "'->' after the pattern").Role = token.RoleArmArrow
		arm.Body = p.branch()
		arm.Span = p.spanFrom(arm.Pat.PatSpan().Start)
		m.Arms = append(m.Arms, arm)
	})
	m.Span = p.spanFrom(start)
	return m
}

func (p *parser) parsePattern() ast.Pattern {
	t := p.peek()
	sp := ast.Span{Start: t.Pos, End: t.End}
	switch t.Kind {
	case token.KwNone:
		p.next()
		return &ast.NonePat{Span: sp}
	case token.KwSome:
		p.next()
		p.opens("'('")
		inner := p.parsePattern()
		p.expect(token.RParen, "')'")
		return &ast.SomePat{Inner: inner, Span: p.spanFrom(t.Pos)}
	case token.Int, token.Float, token.Text, token.KwTrue, token.KwFalse, token.Minus:
		lo := p.parseLiteral()
		if op := p.peek(); op.Kind == token.DotDot || op.Kind == token.DotDotEq {
			p.next()
			hi := p.parseLiteral()
			return &ast.RangePat{Lo: lo, Hi: hi, Inclusive: op.Kind == token.DotDotEq, Span: p.spanFrom(t.Pos)}
		}
		return &ast.LitPat{Lit: lo, Span: p.spanFrom(t.Pos)}
	case token.Ident:
		if t.Text == "_" {
			p.next()
			return &ast.WildcardPat{Span: sp}
		}
		var path []ast.Ident
		path = append(path, p.expectIdent("a pattern"))
		for p.at(token.Dot) {
			p.next()
			path = append(path, p.expectIdent("a variant name"))
		}
		last := path[len(path)-1]
		if len(path) == 1 && !isUpper(last.Name) {
			return &ast.BindPat{Name: last}
		}
		vp := &ast.VariantPat{Name: last}
		for _, seg := range path[:len(path)-1] {
			seg := seg
			if isUpper(seg.Name) {
				vp.Type = &seg
			} else {
				vp.Module = &seg
			}
		}
		if lp := p.accept(token.LParen); lp != nil {
			lp.Role = token.RoleCall
			p.commas(func() { vp.Args = append(vp.Args, p.parsePattern()) })
			p.expect(token.RParen, "')'")
		}
		vp.Span = p.spanFrom(t.Pos)
		return vp
	}
	p.fail(t, "a pattern")
	return nil
}
