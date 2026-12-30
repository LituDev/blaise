// Items: use, const, type, enum, table, state, fn, test.

package parser

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/format"
	"github.com/LituDev/blaise/internal/token"
)

func (p *parser) parseFile(f *ast.File) {
	for {
		p.skipNewlines()
		t := p.peek()
		if t.Kind == token.EOF {
			return
		}
		depth := len(p.skipNL)
		ok := p.guard(depth, func() {
			if t.Kind == token.KwUse {
				f.Uses = append(f.Uses, p.parseUse())
				p.endOfLine()
				return
			}
			if it := p.parseItem(); it != nil {
				f.Items = append(f.Items, it)
			}
			p.endOfLine()
		})
		if !ok {
			p.syncItem()
		}
	}
}

func (p *parser) parseUse() *ast.Use {
	start := p.next().Pos
	u := &ast.Use{}
	u.Path = append(u.Path, p.expectIdent("module path"))
	for p.accept(token.Dot) != nil {
		u.Path = append(u.Path, p.expectIdent("module path segment"))
	}
	u.Span = p.spanFrom(start)
	return u
}

// docBefore collects the `///` lines directly above the token at index i, which start
// in its column.
func (p *parser) docBefore(i int) ast.Doc {
	var lines []string
	j := i - 1
	for j >= 0 {
		if p.toks[j].Kind != token.Newline {
			break
		}
		if j-1 >= 0 && p.toks[j-1].Kind == token.Comment && strings.HasPrefix(p.toks[j-1].Text, "///") && p.toks[j-1].Pos.Col == p.toks[i].Pos.Col {
			lines = append([]string{strings.TrimPrefix(strings.TrimPrefix(p.toks[j-1].Text, "///"), " ")}, lines...)
			j -= 2
			continue
		}
		break
	}
	return ast.Doc{Lines: lines}
}

func (p *parser) parseItem() ast.Item {
	t := p.peek()
	doc := p.docBefore(p.i)
	switch t.Kind {
	case token.KwConst:
		return p.parseConst(doc)
	case token.KwType:
		return p.parseTypeDecl(doc)
	case token.KwEnum, token.KwError:
		return p.parseEnum(doc)
	case token.KwTable:
		return p.parseTable(doc)
	case token.KwState:
		return p.parseState(doc)
	case token.KwFn:
		return p.parseFn(doc)
	case token.KwImport:
		p.fail(t, "an item: a foreign import is written in imports/<lib>.contract")
	case token.Ident:
		if (t.Text == "example" || t.Text == "test") && p.peekNext().Kind == token.Text {
			return p.parseTest()
		}
	}
	p.fail(t, "an item: use, const, type, enum, error, table, state, fn, example or test")
	return nil
}

// typed parses `NAME: T = value`, of a constant or a state.
func (p *parser) typed(kind, value string) (ast.Ident, ast.Type, ast.Expr) {
	name := p.expectIdent(kind + " name")
	p.expect(token.Colon, "':' and the "+kind+"'s type")
	t := p.parseType()
	p.expect(token.Assign, "'=' and "+value)
	return name, t, p.parseExpr()
}

func (p *parser) parseConst(doc ast.Doc) ast.Item {
	start := p.next().Pos
	d := &ast.ConstDecl{Doc: doc}
	d.Name, d.Type, d.Value = p.typed("constant", "the constant's value")
	d.Span = p.spanFrom(start)
	return d
}

// parseFieldBlock parses the fields of a type, a table, or with inC of a C struct.
func (p *parser) parseFieldBlock(inC bool) []ast.Field {
	var fields []ast.Field
	p.allLines(p.expect(token.LBrace, "'{'"), func() {
		fd := ast.Field{Name: p.expectIdent("field name")}
		p.expect(token.Colon, "':' and the field's type").Role = token.RoleFieldColon // which are aligned
		fd.Type = p.parseType()
		if inC && p.accept(token.Assign) != nil {
			fd.CName = p.expect(token.Text, "the name of the C member as text").Text
		}
		fields = append(fields, fd)
	})
	return fields
}

func (p *parser) parseTypeDecl(doc ast.Doc) ast.Item {
	start := p.next().Pos
	d := &ast.TypeDecl{Doc: doc}
	d.Name = p.expectIdent("type name")
	if p.contract && p.accept(token.Assign) != nil {
		if p.atIdent("struct") {
			p.next()
			d.CStruct = p.expect(token.Text, "the C struct type as text").Text
			d.Fields = p.parseFieldBlock(true)
			d.Span = p.spanFrom(start)
			return d
		}
		p.word("owned", "'owned' or 'struct' and the C type")
		o := &ast.OwnedSpec{CType: p.expect(token.Text, "the C type as text").Text}
		p.word("release", "'release' and the release function")
		o.Release = p.expect(token.Text, "the release function as text").Text
		if p.atIdent("never") {
			p.next().Role = token.RoleClause
			o.NeverBlocks = true
			o.BlocksOrigin = p.neverBlocks()
		}
		d.Owned = o
		d.Span = p.spanFrom(start)
		return d
	}
	d.Types = p.parseTypeParams()
	d.Fields = p.parseFieldBlock(false)
	d.Span = p.spanFrom(start)
	return d
}

func (p *parser) parseEnum(doc ast.Doc) ast.Item {
	kw := p.next()
	d := &ast.EnumDecl{Doc: doc, IsError: kw.Kind == token.KwError}
	d.Name = p.expectIdent("type name")
	d.Types = p.parseTypeParams()
	open := p.expect(token.LBrace, "'{' and the variants")
	p.push(false)
	defer p.pop()
	for {
		p.skipNewlines()
		if p.accept(token.RBrace) != nil {
			break
		}
		if p.at(token.EOF) {
			p.errorAt(diag.SynUnclosed, open.Range(), "'{' is not closed", "'}'")
			panic(bailout{})
		}
		v := ast.Variant{Name: p.expectIdent("variant name")}
		if lp := p.accept(token.LParen); lp != nil {
			lp.Role = token.RoleCall
			p.inside(token.RParen, "')'", func() {
				p.commas(func() { v.Payload = append(v.Payload, p.parseType()) })
			})
		}
		if p.accept(token.Assign) != nil {
			v.Code = p.parseExpr()
		}
		d.Variants = append(d.Variants, v)
		if p.accept(token.Comma) != nil {
			continue
		}
		if !p.at(token.Newline) && !p.at(token.RBrace) {
			p.fail(p.peek(), "',' or a new line between variants")
		}
	}
	d.Span = p.spanFrom(kw.Pos)
	return d
}

func (p *parser) parseTable(doc ast.Doc) ast.Item {
	start := p.next().Pos
	d := &ast.TableDecl{Doc: doc}
	d.Name = p.expectIdent("table name")
	p.expect(token.Colon, "':' and the row type")
	d.Row = p.expectIdent("row type name")
	lb := p.expect(token.LBrack, "'[max N]'")
	lb.Role = token.RoleIndex
	p.inside(token.RBrack, "']'", func() {
		p.word("max", "'max'")
		d.Capacity = p.parseSize()
	})
	if p.at(token.LBrace) {
		d.HasBody = true
		d.Columns = p.parseFieldBlock(false)
	}
	d.Span = p.spanFrom(start)
	return d
}

func (p *parser) parseState(doc ast.Doc) ast.Item {
	start := p.next().Pos
	d := &ast.StateDecl{Doc: doc}
	d.Name, d.Type, d.Value = p.typed("state", "the initial value")
	d.Span = p.spanFrom(start)
	return d
}

// parseTypeParams parses `[A, B]` after the name of a declaration, if it is
// there.
func (p *parser) parseTypeParams() []ast.TypeParam {
	lb := p.accept(token.LBrack)
	if lb == nil {
		return nil
	}
	lb.Role = token.RoleIndex
	var ts []ast.TypeParam
	one := func() {
		var t ast.TypeParam
		if p.atIdent("max") && p.peekNext().Kind == token.Ident {
			p.next()
			t.Max = true
		}
		t.Ident = p.expectIdent("a type parameter")
		if !t.Max && p.accept(token.Colon) != nil {
			t.Bounds = append(t.Bounds, p.expectIdent("Equal, Ordered, Number or Key"))
			for p.accept(token.Plus) != nil {
				t.Bounds = append(t.Bounds, p.expectIdent("Equal, Ordered, Number or Key"))
			}
		}
		ts = append(ts, t)
	}
	p.inside(token.RBrack, "']'", func() { p.commas(one) })
	return ts
}

func (p *parser) parseFn(doc ast.Doc) ast.Item {
	kwIdx := p.i
	kw := p.next()
	d := &ast.FnDecl{Doc: doc}
	d.Name = p.expectIdent("function name")
	d.Types = p.parseTypeParams()
	d.Params = p.parseParams()
	if p.accept(token.Arrow) != nil {
		if p.accept(token.KwOr) != nil {
			e := p.parseType()
			d.Error = &e
		} else {
			d.Result = p.parseType()
			if p.accept(token.KwOr) != nil {
				e := p.parseType()
				d.Error = &e
			}
		}
	}
	d.HeadSpan = p.spanFrom(kw.Pos)
	d.HeaderText = format.RenderTokens(p.toks[kwIdx:p.i])
	if p.contract {
		p.parseForeign(d)
		d.Span = p.spanFrom(kw.Pos)
		return d
	}

	for isClauseStart(p.peekPastNL()) {
		p.skipNewlines()
		d.Clauses = append(d.Clauses, p.parseClause())
	}
	if p.peekPastNL().Kind == token.LBrace {
		p.skipNewlines()
		d.Body = p.parseBlock()
	}
	d.Span = p.spanFrom(kw.Pos)
	return d
}

func isClauseStart(t *token.Token) bool {
	switch t.Kind {
	case token.KwRequires, token.KwEnsures, token.KwReads, token.KwWrites, token.KwRecurses:
		return true
	}
	return false
}

func (p *parser) parseParams() []ast.Param {
	var ps []ast.Param
	p.opens("'(' and the parameters")
	p.list(token.RParen, "')'", func() { ps = append(ps, p.parseParam()) })
	return ps
}

func (p *parser) parseParam() ast.Param {
	var prm ast.Param
	first := p.expectIdent("parameter name")
	if p.at(token.Ident) {
		lbl := first
		prm.Label = &lbl
		prm.Name = p.expectIdent("parameter name")
	} else {
		prm.Name = first
	}
	p.expect(token.Colon, "':' and the parameter's type")
	switch p.peek().Kind {
	case token.KwInout:
		p.next()
		prm.Mode = ast.ModeInout
	case token.KwSink:
		p.next()
		prm.Mode = ast.ModeSink
	case token.KwSet:
		p.next()
		prm.Mode = ast.ModeSet
	case token.KwLet:
		p.errorAt(diag.SynUnexpected, p.peek().Range(), "'let' is the default convention and is not written", "a type")
		p.next()
	}
	prm.Type = p.parseType()
	return prm
}

func (p *parser) parseClause() ast.Clause {
	t := p.next()
	t.Role = token.RoleClause
	c := ast.Clause{}
	switch t.Kind {
	case token.KwRequires, token.KwEnsures:
		c.Kind = ast.ClauseRequires
		if t.Kind == token.KwEnsures {
			c.Kind = ast.ClauseEnsures
		}
		c.Expr = p.parseExpr()
	case token.KwReads, token.KwWrites:
		c.Kind = ast.ClauseReads
		if t.Kind == token.KwWrites {
			c.Kind = ast.ClauseWrites
		}
		p.commas(func() {
			path := []ast.Ident{p.expectIdent("table or state name")}
			for p.accept(token.Dot) != nil {
				path = append(path, p.expectIdent("table or state name"))
			}
			c.Targets = append(c.Targets, path)
		})
	case token.KwRecurses:
		c.Kind = ast.ClauseRecurses
		p.word("max", "'max' and a depth")
		c.Depth = p.parseSize()
		p.expect(token.KwElse, "'else' and an error variant")
		c.Else = p.expectIdent("error variant")
	}
	c.Span = p.spanFrom(t.Pos)
	if p.contract {
		c.Origin = p.parseOrigin()
	}
	p.clauseEnd(token.LBrace)
	return c
}

func (p *parser) parseTest() ast.Item {
	kw := p.next()
	name := p.next()
	d := &ast.TestDecl{IsExample: kw.Text == "example", Name: name.Text}
	d.Body = p.parseBlock()
	d.Span = p.spanFrom(kw.Pos)
	return d
}
