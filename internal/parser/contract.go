// Contracts (spec 14): the import line, callbacks, clause origins and the
// clauses of foreign functions.

package parser

import (
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

// parseContract parses `import cpp "h" { link "l" } { items }`.
func (p *parser) parseContract(f *ast.File) {
	p.skipNewlines()
	for p.at(token.KwUse) {
		f.Uses = append(f.Uses, p.parseUse())
		p.endOfLine()
		p.skipNewlines()
	}
	kw := p.expect(token.KwImport, "'import' and the language")
	d := &ast.ImportDecl{}
	lang := p.expectIdent("the mode: cpp or process")
	switch lang.Name {
	case "cpp", "process":
	default:
		p.errorAt(diag.SynUnexpected, lang.Span.Range(), "unknown import mode "+lang.Name, "cpp or process")
	}
	d.Lang = lang.Name
	d.Header = p.expect(token.Text, "the header as text").Text
	for p.atIdent("link") {
		p.next()
		d.Links = append(d.Links, p.expect(token.Text, "the library name as text").Text)
	}
	open := p.expect(token.LBrace, "'{' and the declarations")
	p.push(false)
	for {
		p.skipNewlines()
		if p.at(token.RBrace) {
			break
		}
		if p.at(token.EOF) {
			p.errorAt(diag.SynUnclosed, open.Range(), "'{' is not closed", "'}'")
			panic(bailout{})
		}
		ok := p.guard(len(p.skipNL), func() {
			switch p.peek().Kind {
			case token.KwConst, token.KwType, token.KwEnum, token.KwError, token.KwFn:
				f.Items = append(f.Items, p.parseItem())
			default:
				if p.atIdent("callback") {
					f.Items = append(f.Items, p.parseCallback(p.docBefore(p.i)))
					break
				}
				p.fail(p.peek(), "a contract item: const, type, enum, error, callback or fn")
			}
			p.endOfLine()
		})
		if !ok {
			p.syncItem()
		}
	}
	p.pop()
	p.expect(token.RBrace, "'}'")
	d.Span = p.spanFrom(kw.Pos)
	f.Import = d
	p.skipNewlines()
	if !p.at(token.EOF) {
		p.fail(p.peek(), "end of file: a contract holds one import")
	}
}

// parseCallback parses `callback Name(params) -> R = "<C type>"`.
func (p *parser) parseCallback(doc ast.Doc) ast.Item {
	kw := p.next()
	d := &ast.CallbackDecl{Doc: doc}
	d.Name = p.expectIdent("callback type name")
	d.Params = p.parseParams()
	if p.accept(token.Arrow) != nil {
		d.Result = p.parseType()
	}
	p.expect(token.Assign, "'=' and the C function pointer type as text")
	t := p.expect(token.Text, "the C function pointer type as text")
	d.CType = t.Text
	d.CTypeSpan = ast.Span{Start: t.Pos, End: t.End}
	for p.callbackClause(d) {
		p.clauseEnd(token.RBrace)
	}
	d.Span = p.spanFrom(kw.Pos)
	return d
}

// callbackClause parses the next clause of d, and reports whether there was one:
// `during call`, `during library`, `on thread`, or what a parameter is made of.
func (p *parser) callbackClause(d *ast.CallbackDecl) bool {
	t := p.peekPastNL()
	if t.Kind != token.Ident {
		return false
	}
	after := p.after(t)
	when := (t.Text == "during" || t.Text == "on") && after.Kind == token.Ident
	if !when && after.Kind != token.Assign && after.Kind != token.Dot {
		return false
	}
	p.skipNewlines()
	if when {
		kw := p.next()
		kw.Role = token.RoleClause
		w := p.next()
		switch {
		case d.When != "":
			p.fail(kw, "one clause that says when C calls it")
		case kw.Text == "during" && (w.Text == "call" || w.Text == "library"), kw.Text == "on" && w.Text == "thread":
			d.When = w.Text
		default:
			p.fail(w, "during call, during library or on thread")
		}
		d.WhenSpan = p.spanFrom(kw.Pos)
		p.parseOrigin()
		return true
	}
	p.peek().Role = token.RoleClause
	part := ast.CallbackPart{Param: p.expectIdent("parameter name")}
	if p.accept(token.Dot) != nil {
		if !p.atIdent("ptr") && !p.atIdent("len") {
			p.fail(p.peek(), "ptr or len")
		}
		part.Part = p.next().Text
	}
	p.expect(token.Assign, "'=' and C++ as text")
	tt := p.expect(token.Text, "C++ as text")
	part.Text, part.TextSpan = tt.Text, ast.Span{Start: tt.Pos, End: tt.End}
	part.Span = ast.Span{Start: part.Param.Span.Start, End: tt.End}
	d.Parts = append(d.Parts, part)
	return true
}

// origins are the sources a contract clause may name after `from`.
var origins = map[string]bool{"type": true, "annotation": true, "docs": true, "inferred": true}

// parseOrigin reads an optional `from <origin>` at the end of a contract
// clause.
func (p *parser) parseOrigin() *ast.Origin {
	if !p.atIdent("from") {
		return nil
	}
	kw := p.next()
	kw.Role = token.RoleClause
	t := p.peek()
	if t.Kind != token.Ident && t.Kind != token.KwType || !origins[t.Text] {
		p.fail(t, "an origin: type, annotation, docs or inferred")
	}
	p.next()
	return &ast.Origin{Name: t.Text, Span: p.spanFrom(kw.Pos)}
}

// neverBlocks reads what follows the never of `never blocks`.
func (p *parser) neverBlocks() *ast.Origin {
	p.word("blocks", "never blocks")
	return p.parseOrigin()
}

// parseForeign parses the body of a foreign function: `= "expr"` on the
// next line, then its clauses.
func (p *parser) parseForeign(d *ast.FnDecl) {
	fs := &ast.ForeignSpec{}
	d.Foreign = fs
	if p.peekPastNL().Kind != token.Assign {
		p.fail(p.peekPastNL(), "'=' and the C++ expression on the next line")
	}
	p.skipNewlines()
	eq := p.next()
	eq.Role = token.RoleClause
	tt := p.expect(token.Text, "the C++ expression as text")
	fs.Template = tt.Text
	fs.TemplateSpan = ast.Span{Start: tt.Pos, End: tt.End}
	for {
		t := p.peekPastNL()
		switch {
		case isClauseStart(t):
			p.skipNewlines()
			d.Clauses = append(d.Clauses, p.parseClause())
			continue
		case t.Kind == token.KwResult:
		case t.Kind != token.Ident:
			return
		default:
			switch t.Text {
			case "sets", "throws", "nothrow", "nul", "traps", "timeout", "no", "never":
			default:
				return
			}
		}
		p.skipNewlines()
		kw := p.next()
		kw.Role = token.RoleClause
		switch kw.Text {
		case "result":
			r := ast.ResultTest{}
			switch {
			case p.at(token.KwFalse):
				p.next()
				r.Test = "false"
			case p.atIdent("negative") || p.atIdent("zero") || p.atIdent("nonzero") || p.atIdent("null"):
				r.Test = p.next().Text
			default:
				p.fail(p.peek(), "a result test: negative, zero, nonzero, null or false")
			}
			p.expect(token.Arrow, "'->' and an error")
			r.Err = p.expectIdent("error type")
			if p.accept(token.Dot) != nil {
				v := p.expectIdent("error variant")
				r.Variant = &v
			}
			r.Span = p.spanFrom(kw.Pos)
			r.Origin = p.parseOrigin()
			fs.Results = append(fs.Results, r)
		case "sets":
			sl := ast.SetsLen{Param: p.expectIdent("parameter name")}
			p.expect(token.Dot, "'.len'")
			p.word("len", "'len'")
			p.expect(token.Assign, "'= result'")
			p.expect(token.KwResult, "'result'")
			sl.Span = p.spanFrom(kw.Pos)
			sl.Origin = p.parseOrigin()
			fs.Sets = append(fs.Sets, sl)
		case "throws":
			v := p.expectIdent("error variant")
			fs.Throws = &v
			fs.ThrowsOrigin = p.parseOrigin()
		case "nothrow":
			fs.Nothrow = true
			fs.ThrowsOrigin = p.parseOrigin()
		case "no":
			for _, w := range []string{"library", "callbacks"} {
				p.word(w, "no library callbacks")
			}
			fs.NoCallbacks = true
			p.parseOrigin()
		case "never":
			fs.NeverBlocks = true
			fs.BlocksOrigin = p.neverBlocks()
			fs.BlocksSpan = p.spanFrom(kw.Pos)
		case "nul", "traps", "timeout":
			r := ast.ResultTest{Test: kw.Text}
			if kw.Text == "timeout" {
				n := p.expect(token.Int, "the time limit in milliseconds")
				ms, err := strconv.ParseInt(strings.ReplaceAll(n.Text, "_", ""), 10, 64)
				if err != nil || ms <= 0 || ms > 86_400_000 {
					p.fail(n, "a time limit of 1 to 86400000 milliseconds")
				}
				fs.TimeoutMs = ms
				p.word("ms", "'ms'")
			}
			p.expect(token.Arrow, "'->' and the error variant")
			r.Err = p.expectIdent("error type")
			p.expect(token.Dot, "'.' and the variant")
			v := p.expectIdent("error variant")
			r.Variant = &v
			r.Span = p.spanFrom(kw.Pos)
			r.Origin = p.parseOrigin()
			switch kw.Text {
			case "nul":
				fs.Nul = &r
			case "traps":
				fs.Traps = &r
			default:
				fs.Timeout = &r
			}
		}
		p.clauseEnd(token.RBrace)
	}
}
