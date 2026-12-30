package parser

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

// ---------------------------------------------------------------- expressions

func (p *parser) parseExpr() ast.Expr {
	x := p.parseBinary(0)
	start := x.ExprSpan().Start
	if q := p.accept(token.Question); q != nil {
		return &ast.Handled{X: x, Kind: ast.HandlePropagate, Span: p.spanFrom(start)}
	}
	// `else` may start the next line, except after an if expression, whose
	// own else must stay on the line of its closing brace.
	if _, isIf := x.(*ast.IfExpr); !isIf && p.peek().Kind == token.Newline && p.peekPastNL().Kind == token.KwElse {
		p.skipNewlines()
		p.peek().Role = token.RoleCont
	}
	if !p.at(token.KwElse) {
		return x
	}
	p.next()
	h := &ast.Handled{X: x, Kind: ast.HandleElse}
	if p.at(token.Pipe) {
		h.Binder = p.binder("'|'", "a name for the error")
	}
	p.free(func() { h.Expr = p.branch() })
	h.Span = p.spanFrom(start)
	return h
}

type binOp struct {
	prec int
	cmp  bool
	bit  bool
}

var binOps = map[token.Kind]binOp{
	token.OrOr:   {prec: 1},
	token.AndAnd: {prec: 2},
	token.Eq:     {prec: 3, cmp: true}, token.Ne: {prec: 3, cmp: true},
	token.Lt: {prec: 3, cmp: true}, token.Le: {prec: 3, cmp: true},
	token.Gt: {prec: 3, cmp: true}, token.Ge: {prec: 3, cmp: true},
	token.Pipe:  {prec: 4, bit: true},
	token.Caret: {prec: 5, bit: true},
	token.Amp:   {prec: 6, bit: true},
	token.Shl:   {prec: 7}, token.Shr: {prec: 7},
	token.Plus: {prec: 8}, token.Minus: {prec: 8},
	token.Star: {prec: 9}, token.Slash: {prec: 9}, token.Percent: {prec: 9},
}

func isBitExpr(x ast.Expr) bool {
	b, ok := x.(*ast.Binary)
	return ok && binOps[b.Op].bit
}

func isCmpExpr(x ast.Expr) bool {
	b, ok := x.(*ast.Binary)
	return ok && binOps[b.Op].cmp
}

// parseBinary is precedence climbing over binOps. minPrec 0 parses everything.
func (p *parser) parseBinary(minPrec int) ast.Expr {
	x := p.parseUnary()
	for {
		t := p.peek()
		op, ok := binOps[t.Kind]
		if !ok || op.prec <= minPrec {
			return x
		}
		p.next()
		y := p.parseBinary(op.prec)
		if op.cmp {
			if isCmpExpr(x) || isCmpExpr(y) {
				p.errorAt(diag.SynChainedCompare, t.Range(), "comparisons do not chain; combine them with && or ||", "")
			}
			if isBitExpr(x) || isBitExpr(y) {
				p.errorAt(diag.SynBitCompare, t.Range(), "'&', '|' and '^' beside a comparison need parentheses", "")
			}
		}
		x = &ast.Binary{Op: t.Kind, X: x, Y: y, Span: ast.Span{Start: x.ExprSpan().Start, End: p.prevEnd}}
	}
}

func (p *parser) parseUnary() ast.Expr {
	t := p.peek()
	if t.Kind == token.Minus || t.Kind == token.Bang {
		p.next()
		t.Role = token.RoleUnary
		x := p.parseUnary()
		return &ast.Unary{Op: t.Kind, X: x, Span: p.spanFrom(t.Pos)}
	}
	return p.parsePostfix(p.parsePrimary())
}

// endsInTypeName reports whether x is `Name` or `a.Name` with an uppercase
// last segment, which may start a record literal.
func endsInTypeName(x ast.Expr) bool {
	switch e := x.(type) {
	case *ast.Name:
		return isUpper(e.Name)
	case *ast.Member:
		return isUpper(e.Name.Name)
	}
	return false
}

func (p *parser) parsePostfix(x ast.Expr) ast.Expr {
	start := x.ExprSpan().Start
	for {
		t := p.peek()
		switch t.Kind {
		case token.Dot:
			p.next()
			name := p.expectIdent("a field or member name")
			if n, ok := x.(*ast.Name); ok && slices.Contains(p.parts, n.Name) {
				x = &ast.Name{Ident: ast.Ident{Name: n.Name + "." + name.Name, Span: p.spanFrom(start)}}
				continue
			}
			x = &ast.Member{X: x, Name: name, Span: p.spanFrom(start)}
		case token.LParen:
			p.next()
			t.Role = token.RoleCall
			x = &ast.Call{Fn: x, Args: p.parseArgs(), Span: p.spanFrom(start)}
		case token.LBrack:
			p.next()
			t.Role = token.RoleIndex
			x = p.parseIndex(x, start)
		case token.LBrace:
			if p.noRecord || !endsInTypeName(x) {
				return x
			}
			x = p.parseRecord(x, start)
		case token.Question:
			// f(x)? + 1 passes on the failure of f(x). The ? after anything
			// but a call belongs to a whole expression, or to a type.
			if _, isCall := x.(*ast.Call); !isCall {
				return x
			}
			p.next()
			x = &ast.Handled{X: x, Kind: ast.HandlePropagate, Span: p.spanFrom(start)}
		default:
			return x
		}
	}
}

func (p *parser) parseArgs() []ast.Arg {
	var args []ast.Arg
	// The checker refuses a label on the first argument but for the
	// deadline of recv and join (spec 6.2).
	p.list(token.RParen, "')' or ','", func() {
		a := ast.Arg{Label: p.label()}
		a.Value = p.parseExpr()
		args = append(args, a)
	})
	return args
}

func (p *parser) parseIndex(x ast.Expr, start diag.Pos) ast.Expr {
	var idx ast.Expr
	var s *ast.Slice
	p.inside(token.RBrack, "']'", func() {
		idx = p.parseBinary(0)
		op := p.peek()
		if op.Kind != token.DotDot && op.Kind != token.DotDotEq {
			return
		}
		p.next()
		s = &ast.Slice{X: x, Lo: idx, Inclusive: op.Kind == token.DotDotEq}
		if !p.at(token.RBrack) {
			s.Hi = p.parseBinary(0)
		} else if s.Inclusive {
			p.fail(p.peek(), "an upper bound after '..='")
		}
	})
	if s != nil {
		s.Span = p.spanFrom(start)
		return s
	}
	return &ast.Index{X: x, Idx: idx, Span: p.spanFrom(start)}
}

func (p *parser) parseRecord(typ ast.Expr, start diag.Pos) ast.Expr {
	p.next() // {
	r := &ast.RecordLit{Type: typ}
	p.list(token.RBrace, "'}' or ','", func() {
		f := ast.FieldInit{Name: p.expectIdent("a field name")}
		if p.accept(token.Colon) != nil {
			f.Value = p.parseExpr()
		}
		r.Fields = append(r.Fields, f)
	})
	r.Span = p.spanFrom(start)
	return r
}

func (p *parser) parsePrimary() ast.Expr {
	t := p.peek()
	sp := ast.Span{Start: t.Pos, End: t.End}
	switch t.Kind {
	case token.Int, token.Float, token.Text, token.KwTrue, token.KwFalse:
		return p.parseLiteral()
	case token.KwNone:
		p.next()
		return &ast.NoneLit{Span: sp}
	case token.KwResult:
		p.next()
		return &ast.ResultRef{Span: sp}
	case token.KwFn:
		return p.parseFnLit()
	case token.KwSome, token.KwOld:
		p.next()
		p.opens("'('")
		var x ast.Expr
		p.inside(token.RParen, "')'", func() { x = p.parseExpr() })
		if t.Kind == token.KwSome {
			return &ast.SomeExpr{X: x, Span: p.spanFrom(t.Pos)}
		}
		return &ast.OldExpr{X: x, Span: p.spanFrom(t.Pos)}
	case token.Ident:
		if p.atIdent("heavy") && p.peekNext().Kind == token.Ident {
			return p.parseHeavy()
		}
		p.next()
		return &ast.Name{Ident: ident(t)}
	case token.Dot:
		p.next()
		t.Role = token.RoleColumn
		n := p.expectIdent("a column name")
		return &ast.ColumnRef{Name: n, Span: p.spanFrom(t.Pos)}
	case token.LBrack:
		p.next()
		a := &ast.ArrayLit{}
		p.list(token.RBrack, "']' or ','", func() { a.Elems = append(a.Elems, p.parseExpr()) })
		a.Span = p.spanFrom(t.Pos)
		return a
	case token.LParen:
		p.next()
		var elems []ast.Expr
		tuple := false
		p.inside(token.RParen, "')'", func() {
			elems = append(elems, p.parseExpr())
			for p.accept(token.Comma) != nil {
				tuple = true
				if p.at(token.RParen) {
					return
				}
				elems = append(elems, p.parseExpr())
			}
		})
		if tuple {
			return &ast.TupleLit{Elems: elems, Span: p.spanFrom(t.Pos)}
		}
		return &ast.Paren{X: elems[0], Span: p.spanFrom(t.Pos)}
	case token.KwIf:
		return p.parseIf()
	case token.KwMatch:
		return p.parseMatch()
	case token.KwGo:
		p.next()
		kind := p.goKind(t)
		x := p.parsePostfix(p.parsePrimary())
		// In go heavy f(x)? it is the start of the task that can fail.
		h, tries := x.(*ast.Handled)
		if tries {
			x = h.X
		}
		c, ok := x.(*ast.Call)
		if !ok {
			p.errorAt(diag.SynUnexpected, x.ExprSpan().Range(), "go starts a call of a function", "go "+kind.String()+" f(...)")
			panic(bailout{})
		}
		task := &ast.GoExpr{Kind: kind, Call: c, Span: ast.Span{Start: t.Pos, End: c.Span.End}}
		if in := p.peek(); in.Kind == token.KwIn && !tries {
			p.next()
			task.In = p.parsePostfix(p.parsePrimary())
			// And in go heavy f(x) in g? the start is what the ? is of.
			if h, ok := task.In.(*ast.Handled); ok {
				task.In, tries = h.X, true
			}
			task.Span.End = task.In.ExprSpan().End
		}
		if tries {
			return &ast.Handled{X: task, Kind: ast.HandlePropagate, Span: p.spanFrom(t.Pos)}
		}
		return task
	}
	p.fail(t, "an expression")
	return nil
}

// parseHeavy parses `heavy f(args) within: ms`. As in `go heavy f(x)`, heavy is
// an ordinary name unless a function's name follows it.
func (p *parser) parseHeavy() ast.Expr {
	const form = "heavy f(...) within: ms"
	t := p.next()
	x := p.parsePostfix(p.parsePrimary())
	c, ok := x.(*ast.Call)
	if !ok {
		p.errorAt(diag.SynUnexpected, x.ExprSpan().Range(), "heavy runs a call of a function on a thread, and waits for it", form)
		panic(bailout{})
	}
	if !p.atIdent("within") || p.peekNext().Kind != token.Colon {
		p.fail(p.peek(), "the deadline, as in "+form)
	}
	p.next()
	p.next()
	ms := p.parseBinary(0)
	// In within: left(t)? the ? is of the whole.
	h, tries := ms.(*ast.Handled)
	if tries {
		ms = h.X
	}
	e := &ast.GoExpr{Kind: ast.GoHeavy, Call: c, Within: ms, Span: ast.Span{Start: t.Pos, End: ms.ExprSpan().End}}
	if tries {
		return &ast.Handled{X: e, Kind: ast.HandlePropagate, Span: p.spanFrom(t.Pos)}
	}
	return e
}

// goKind parses the word after the go at t. light and heavy are ordinary
// names elsewhere, so each is the kind only when the function's name
// follows it: go light(x) starts a function named light, with no kind.
func (p *parser) goKind(t *token.Token) ast.GoKind {
	if p.peekNext().Kind == token.Ident {
		switch {
		case p.atIdent("heavy"):
			p.next()
			return ast.GoHeavy
		case p.atIdent("light"):
			p.next()
			return ast.GoLight
		}
	}
	p.errorAt(diag.SynGoKind, t.Range(), "go says what the task runs on: heavy, a thread of its own, for a long calculation or C code that blocks; light, the scheduler, for one that mostly waits", "go heavy f(...) or go light f(...)")
	return ast.GoHeavy
}

// ---------------------------------------------------------------- patterns

func (p *parser) parseLiteral() ast.Expr {
	t := p.next()
	sp := ast.Span{Start: t.Pos, End: t.End}
	switch t.Kind {
	case token.Int:
		return &ast.IntLit{Text: t.Text, Span: sp}
	case token.Float:
		return &ast.FloatLit{Text: t.Text, Span: sp}
	case token.Text:
		return &ast.TextLit{Text: t.Text, Span: sp}
	case token.KwTrue, token.KwFalse:
		return &ast.BoolLit{Value: t.Kind == token.KwTrue, Span: sp}
	case token.Minus:
		t.Role = token.RoleUnary
		n := p.peek()
		if n.Kind != token.Int && n.Kind != token.Float {
			p.fail(n, "a number after '-'")
		}
		lit := p.parseLiteral()
		return &ast.Unary{Op: token.Minus, X: lit, Span: p.spanFrom(t.Pos)}
	}
	p.fail(t, "a literal")
	return nil
}

// parseFnLit parses `fn(a, b) -> value` or `fn(a) { ... }`.
func (p *parser) parseFnLit() ast.Expr {
	start := p.next().Pos
	l := &ast.FnLit{}
	p.opens("'(' and the names of the parameters")
	p.list(token.RParen, "')'", func() { l.Params = append(l.Params, p.expectIdent("a parameter name")) })
	if p.at(token.LBrace) {
		l.Body = p.parseBlock()
	} else {
		p.expect(token.Arrow, "'->' and a value, or '{' and statements")
		p.free(func() { l.Value = p.parseExpr() })
	}
	l.Span = p.spanFrom(start)
	return l
}
