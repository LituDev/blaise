// Package parser is a hand-written recursive-descent parser for Blaise.
//
// Newlines end statements. They are skipped inside ( ) and [ ] and inside
// record literals, and a line that starts with `else` or a function clause
// keyword continues the line before it.
//
// Errors are recovered at statement level (skip to the end of the line) and at
// item level (skip to the next line that starts in column 1), so one run
// reports every independent error. At most one syntax error is reported per
// line, to avoid cascades.
package parser

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/lexer"
	"github.com/LituDev/blaise/internal/token"
)

type bailout struct{}

type parser struct {
	file     string
	toks     []token.Token
	i        int
	skipNL   []bool // top: whether newlines are insignificant here
	noRecord bool   // in a condition: `Name {` starts a block, not a record
	prevEnd  diag.Pos
	diags    *diag.List
	errLines map[int]bool
	contract bool     // parsing a .contract file
	parts    []string // the variables of the parallel loops whose body this is
}

// ParseFile lexes and parses one source file.
func ParseFile(path, src string, diags *diag.List) *ast.File {
	p, f := start(path, src, diags)
	p.parseFile(f)
	return f
}

// ParseContract lexes and parses a .contract file (spec 14): one import
// whose items become the file's items.
func ParseContract(path, src string, diags *diag.List) *ast.File {
	p, f := start(path, src, diags)
	p.contract = true
	p.guard(0, func() { p.parseContract(f) })
	return f
}

func start(path, src string, diags *diag.List) (*parser, *ast.File) {
	toks := lexer.Lex(path, src, diags)
	f := &ast.File{Path: path, Tokens: toks, Lines: strings.Count(src, "\n")}
	if src != "" && !strings.HasSuffix(src, "\n") {
		f.Lines++
	}
	return &parser{file: path, toks: toks, skipNL: []bool{false}, diags: diags, errLines: map[int]bool{}}, f
}

// ---------------------------------------------------------------- cursor

func (p *parser) skippingNL() bool { return p.skipNL[len(p.skipNL)-1] }

func (p *parser) trivia() {
	for {
		k := p.toks[p.i].Kind
		if k == token.Comment || (k == token.Newline && p.skippingNL()) {
			p.i++
			continue
		}
		return
	}
}

func (p *parser) peek() *token.Token {
	p.trivia()
	return &p.toks[p.i]
}

// peekNext returns the significant token after peek under the current
// newline mode.
func (p *parser) peekNext() *token.Token {
	p.trivia()
	j := p.i
	if p.toks[j].Kind != token.EOF {
		j++
	}
	for p.toks[j].Kind == token.Comment || p.toks[j].Kind == token.Newline && p.skippingNL() {
		j++
	}
	return &p.toks[j]
}

// peekPastNL returns the next token that is not a comment or newline.
func (p *parser) peekPastNL() *token.Token {
	j := p.i
	for p.toks[j].Kind == token.Comment || p.toks[j].Kind == token.Newline {
		j++
	}
	return &p.toks[j]
}

// after is the token that follows t.
func (p *parser) after(t *token.Token) *token.Token {
	for j := p.i; j+1 < len(p.toks); j++ {
		if &p.toks[j] == t {
			return &p.toks[j+1]
		}
	}
	return t
}

func (p *parser) skipNewlines() {
	for {
		k := p.toks[p.i].Kind
		if k == token.Comment || k == token.Newline {
			p.i++
			continue
		}
		return
	}
}

func (p *parser) next() *token.Token {
	t := p.peek()
	if t.Kind != token.EOF {
		p.i++
	}
	p.prevEnd = t.End
	return t
}

func (p *parser) at(k token.Kind) bool { return p.peek().Kind == k }

func (p *parser) atIdent(name string) bool {
	t := p.peek()
	return t.Kind == token.Ident && t.Text == name
}

// word takes name, a word that is a keyword only here.
func (p *parser) word(name, what string) {
	if !p.atIdent(name) {
		p.fail(p.peek(), what)
	}
	p.next()
}

// clauseEnd wants the end of the line after a clause, or what closes or opens there.
func (p *parser) clauseEnd(or token.Kind) {
	if !p.at(token.Newline) && !p.at(token.EOF) && !p.at(or) {
		p.fail(p.peek(), "end of line after the clause")
	}
}

func (p *parser) accept(k token.Kind) *token.Token {
	if p.at(k) {
		return p.next()
	}
	return nil
}

func (p *parser) expect(k token.Kind, what string) *token.Token {
	if p.at(k) {
		return p.next()
	}
	if k == token.RParen || k == token.RBrack || k == token.RBrace {
		p.unclosed(k)
	}
	p.fail(p.peek(), "expected "+what)
	return nil
}

var openerOf = map[token.Kind]token.Kind{token.RParen: token.LParen, token.RBrack: token.LBrack, token.RBrace: token.LBrace}

// unclosed handles a missing closing bracket found on a later line than its
// opener: the error goes on the opener, and parsing resumes at the start of
// the line where the closer was expected, so that line is not lost.
func (p *parser) unclosed(closer token.Kind) {
	t := p.peek()
	depth := 0
	open := -1
	for j := p.i - 1; j >= 0; j-- {
		k := p.toks[j].Kind
		if k == token.RParen || k == token.RBrack || k == token.RBrace {
			depth++
		} else if k == token.LParen || k == token.LBrack || k == token.LBrace {
			if depth == 0 {
				if k == openerOf[closer] {
					open = j
				}
				break
			}
			depth--
		}
	}
	if open < 0 || p.toks[open].Pos.Line >= t.Pos.Line {
		return
	}
	o := &p.toks[open]
	p.errorAt(diag.SynUnclosed, o.Range(), "'"+o.Text+"' is not closed on this line", "'"+closer.String()+"'")
	// Resume at the newline before the unexpected token; syncStmt consumes it.
	j := p.i
	for j > open && p.toks[j].Kind != token.Newline {
		j--
	}
	p.i = j
	panic(bailout{})
}

// ---------------------------------------------------------------- shapes

func (p *parser) push(skip bool) { p.skipNL = append(p.skipNL, skip) }
func (p *parser) pop()           { p.skipNL = p.skipNL[:len(p.skipNL)-1] }

// inHead runs parse in the head of an if, a match or a loop, where `Name {`
// starts the block and not a record; free, where it may be a record again.
func (p *parser) inHead(parse func()) { p.withRecords(false, parse) }
func (p *parser) free(parse func())   { p.withRecords(true, parse) }

func (p *parser) withRecords(ok bool, parse func()) {
	saved := p.noRecord
	p.noRecord = !ok
	parse()
	p.noRecord = saved // guard does this when parse fails
}

// inside runs parse on what is in brackets, whose opener has been read, and
// takes the closing one, which want describes.
func (p *parser) inside(end token.Kind, want string, parse func()) {
	p.push(true)
	p.free(parse)
	p.expect(end, want)
	p.pop()
}

// list is inside for `one, one`: it may be empty, or end with a comma.
func (p *parser) list(end token.Kind, want string, one func()) {
	p.inside(end, want, func() {
		for !p.at(end) {
			one()
			if p.accept(token.Comma) == nil {
				return
			}
		}
	})
}

// commas parses `one, one`: one at least, and none after the last comma.
func (p *parser) commas(one func()) {
	one()
	for p.accept(token.Comma) != nil {
		one()
	}
}

// opens takes the parenthesis that what describes, as after the name in a call.
func (p *parser) opens(what string) *token.Token {
	t := p.expect(token.LParen, what)
	t.Role = token.RoleCall
	return t
}

// lines parses each line of `{ ... }`, whose opener has been read, with one, and
// goes on with the next after an error. It reports whether the end is there.
func (p *parser) lines(open *token.Token, one func()) (closed bool) {
	p.push(false)
	p.free(func() {
		for {
			p.skipNewlines()
			if closed = p.accept(token.RBrace) != nil; closed {
				return
			}
			if p.at(token.EOF) {
				p.errorAt(diag.SynUnclosed, open.Range(), "'{' is not closed", "'}'")
				return
			}
			ok := p.guard(len(p.skipNL), func() {
				one()
				p.endOfLine()
			})
			if !ok {
				p.syncStmt()
			}
		}
	})
	p.pop()
	return closed
}

// allLines is lines for what is given up when its end is missing.
func (p *parser) allLines(open *token.Token, one func()) {
	if !p.lines(open, one) {
		panic(bailout{})
	}
}

// binder parses `|name|`.
func (p *parser) binder(what, of string) *ast.Ident {
	p.expect(token.Pipe, what).Role = token.RoleBinder
	b := p.expectIdent(of)
	p.expect(token.Pipe, "'|'").Role = token.RoleBinder
	return &b
}

// label takes the `name:` of an argument, or gives nil when there is none.
func (p *parser) label() *ast.Ident {
	if p.peek().Kind != token.Ident || p.peekNext().Kind != token.Colon {
		return nil
	}
	l := ident(p.next())
	p.next()
	return &l
}

// upTo gives lo, or the range when `..` or `..=` and its end follow.
func (p *parser) upTo(lo ast.Expr) ast.Expr {
	op := p.peek()
	if op.Kind != token.DotDot && op.Kind != token.DotDotEq {
		return lo
	}
	p.next()
	hi := p.parseBinary(0)
	return &ast.RangeExpr{Lo: lo, Hi: hi, Inclusive: op.Kind == token.DotDotEq, Span: p.spanFrom(lo.ExprSpan().Start)}
}

// branch parses what an else or an arm does: a block, a leave or a value.
func (p *parser) branch() ast.Expr {
	switch p.peek().Kind {
	case token.LBrace:
		return &ast.BlockExpr{Block: p.parseBlock()}
	case token.KwFail, token.KwReturn, token.KwBreak, token.KwContinue:
		return &ast.LeaveExpr{Stmt: p.parseLeave()}
	}
	return p.parseExpr()
}

func describe(t *token.Token) string {
	switch t.Kind {
	case token.EOF:
		return "end of file"
	case token.Newline:
		return "end of line"
	case token.Ident, token.Int, token.Float:
		return "'" + t.Text + "'"
	case token.Text:
		return "text " + t.Text
	}
	return "'" + t.Kind.String() + "'"
}

// errorAt reports a syntax error unless one was already reported on that line.
func (p *parser) errorAt(code string, r diag.Range, msg, expected string) {
	if p.errLines[r.Start.Line] {
		return
	}
	p.errLines[r.Start.Line] = true
	d := p.diags.Errorf(code, p.file, r, "%s", msg)
	d.Expected = expected
}

// fail reports an unexpected token and abandons the current statement or item.
func (p *parser) fail(t *token.Token, expected string) {
	p.errorAt(diag.SynUnexpected, t.Range(), "unexpected "+describe(t), strings.TrimPrefix(expected, "expected "))
	panic(bailout{})
}

func (p *parser) spanFrom(start diag.Pos) ast.Span { return ast.Span{Start: start, End: p.prevEnd} }

func ident(t *token.Token) ast.Ident {
	return ast.Ident{Name: t.Text, Span: ast.Span{Start: t.Pos, End: t.End}}
}

func isUpper(name string) bool { return name != "" && name[0] >= 'A' && name[0] <= 'Z' }

func (p *parser) expectIdent(what string) ast.Ident {
	t := p.peek()
	if t.Kind.IsKeyword() {
		// A keyword where a name goes, such as `var table`: say so, and go
		// on as if it were the name, to parse the rest of the declaration.
		p.errorAt(diag.SynUnexpected, t.Range(), fmt.Sprintf("%q is a keyword and cannot be a name", t.Text), "another name, such as "+t.Text+"s or my_"+t.Text)
		p.next()
		return ident(t)
	}
	if t.Kind != token.Ident {
		p.fail(t, what)
	}
	p.next()
	return ident(t)
}

// ---------------------------------------------------------------- recovery

// syncStmt skips to the end of the current statement: a newline or a '}'
// at the starting bracket depth. The '}' is not consumed.
func (p *parser) syncStmt() {
	depth := 0
	for {
		t := &p.toks[p.i]
		switch t.Kind {
		case token.EOF:
			return
		case token.Newline:
			if depth == 0 {
				p.i++
				return
			}
		case token.LParen, token.LBrack, token.LBrace:
			depth++
		case token.RParen, token.RBrack:
			if depth > 0 {
				depth--
			}
		case token.RBrace:
			if depth == 0 {
				return
			}
			depth--
		}
		p.i++
	}
}

// syncItem skips to the next line that starts in column 1 with something
// other than a brace.
func (p *parser) syncItem() {
	for {
		t := &p.toks[p.i]
		if t.Kind == token.EOF {
			return
		}
		p.i++
		if t.Kind == token.Newline {
			n := &p.toks[p.i]
			if n.Pos.Col == 1 && n.Kind != token.RBrace && n.Kind != token.LBrace && n.Kind != token.Newline {
				return
			}
		}
	}
}

func (p *parser) guard(saveDepth int, f func()) (ok bool) {
	saveNoRecord := p.noRecord
	defer func() {
		if r := recover(); r != nil {
			if _, isBail := r.(bailout); !isBail {
				panic(r)
			}
			p.skipNL = p.skipNL[:saveDepth]
			p.noRecord = saveNoRecord
			ok = false
		}
	}()
	f()
	return true
}

// endOfLine checks that a statement or item is followed by a newline, '}'
// or the end of the file.
func (p *parser) endOfLine() {
	t := &p.toks[p.i]
	for t.Kind == token.Comment {
		p.i++
		t = &p.toks[p.i]
	}
	switch t.Kind {
	case token.Newline, token.RBrace, token.EOF:
		return
	}
	p.errorAt(diag.SynMultiStmt, t.Range(), "unexpected "+describe(t)+" after the end of the statement; put one statement per line", "end of line")
	p.syncStmt()
}
