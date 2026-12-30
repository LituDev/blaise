// Package gbnf reads a grammar in the GBNF notation used for constrained
// generation (llama.cpp and the tools that follow it) and recognizes text
// with it. It exists to test docs/blaise.gbnf against real source files:
// the grammar a model is constrained by must accept every valid program.
//
// The subset read: `name ::= alternatives`, `|`, grouping, `*`, `+`, `?`,
// literals in double quotes, character classes `[...]` with ranges and
// `^`, and `#` comments. Classes match bytes, so keep them to ASCII.
package gbnf

import (
	"fmt"
	"slices"
	"strings"
)

// Grammar is a GBNF grammar rewritten into plain productions.
type Grammar struct {
	names    []string         // nonterminal names; generated ones start with '_'
	ids      map[string]int   // rule name -> nonterminal
	prods    []prod           // every production
	byLHS    [][]int          // nonterminal -> its productions
	nullable []bool           // nonterminal derives the empty string
	root     int              // the start symbol
	pending  map[string][]pos // rule names used before they are defined
}

type prod struct {
	lhs int
	rhs []sym
}

// sym is a nonterminal (term == nil) or a set of bytes.
type sym struct {
	nt   int
	term *[256]bool
}

type pos struct{ line, col int }

// Parse reads a grammar. root names the start rule.
func Parse(src, root string) (*Grammar, error) {
	g := &Grammar{ids: map[string]int{}, pending: map[string][]pos{}}
	p := &reader{src: src, line: 1, col: 1, g: g}
	if err := p.rules(); err != nil {
		return nil, err
	}
	for name, uses := range g.pending {
		return nil, fmt.Errorf("%d:%d: rule %s is used but never defined", uses[0].line, uses[0].col, name)
	}
	r, ok := g.ids[root]
	if !ok {
		return nil, fmt.Errorf("no rule named %s", root)
	}
	g.root = r
	g.byLHS = make([][]int, len(g.names))
	for i, pr := range g.prods {
		g.byLHS[pr.lhs] = append(g.byLHS[pr.lhs], i)
	}
	for i, ps := range g.byLHS {
		if len(ps) == 0 {
			return nil, fmt.Errorf("rule %s has no alternatives", g.names[i])
		}
	}
	g.computeNullable()
	return g, nil
}

func (g *Grammar) nonterminal(name string) int {
	if id, ok := g.ids[name]; ok {
		return id
	}
	g.ids[name] = len(g.names)
	g.names = append(g.names, name)
	return g.ids[name]
}

func (g *Grammar) fresh() int {
	g.names = append(g.names, fmt.Sprintf("_%d", len(g.names)))
	return len(g.names) - 1
}

func (g *Grammar) add(lhs int, rhs ...sym) {
	g.prods = append(g.prods, prod{lhs, rhs})
}

func (g *Grammar) computeNullable() {
	g.nullable = make([]bool, len(g.names))
	for changed := true; changed; {
		changed = false
		for _, pr := range g.prods {
			if g.nullable[pr.lhs] {
				continue
			}
			if !slices.ContainsFunc(pr.rhs, func(s sym) bool { return s.term != nil || !g.nullable[s.nt] }) {
				g.nullable[pr.lhs] = true
				changed = true
			}
		}
	}
}

// reader parses GBNF source.
type reader struct {
	src       string
	i         int
	line, col int
	g         *Grammar
	defined   map[string]bool
}

func (p *reader) errorf(format string, args ...any) error {
	return fmt.Errorf("%d:%d: %s", p.line, p.col, fmt.Sprintf(format, args...))
}

func (p *reader) advance(n int) {
	for k := 0; k < n && p.i < len(p.src); k++ {
		if p.src[p.i] == '\n' {
			p.line++
			p.col = 1
		} else {
			p.col++
		}
		p.i++
	}
}

// at reports whether the next byte is c.
func (p *reader) at(c byte) bool { return p.i < len(p.src) && p.src[p.i] == c }

// take advances past c, if it is next.
func (p *reader) take(c byte) bool {
	if !p.at(c) {
		return false
	}
	p.advance(1)
	return true
}

// space skips blanks, newlines and comments.
func (p *reader) space() {
	for p.i < len(p.src) {
		switch p.src[p.i] {
		case ' ', '\t', '\r', '\n':
			p.advance(1)
		case '#':
			for p.i < len(p.src) && p.src[p.i] != '\n' {
				p.advance(1)
			}
		default:
			return
		}
	}
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
}

func (p *reader) name() string {
	start := p.i
	for p.i < len(p.src) && isNameByte(p.src[p.i]) {
		p.advance(1)
	}
	return p.src[start:p.i]
}

// atRuleStart reports whether the input is at `name ::=`.
func (p *reader) atRuleStart() bool {
	j := p.i
	for j < len(p.src) && isNameByte(p.src[j]) {
		j++
	}
	if j == p.i {
		return false
	}
	for j < len(p.src) && (p.src[j] == ' ' || p.src[j] == '\t') {
		j++
	}
	return strings.HasPrefix(p.src[j:], "::=")
}

func (p *reader) rules() error {
	p.defined = map[string]bool{}
	for {
		p.space()
		if p.i >= len(p.src) {
			return nil
		}
		if !p.atRuleStart() {
			return p.errorf("expected a rule: name ::= ...")
		}
		name := p.name()
		if p.defined[name] {
			return p.errorf("rule %s is defined twice", name)
		}
		p.defined[name] = true
		delete(p.g.pending, name)
		p.space()
		p.advance(3) // ::=
		lhs := p.g.nonterminal(name)
		if err := p.alternatives(lhs); err != nil {
			return err
		}
	}
}

// alternatives parses `seq | seq ...` and adds a production to lhs for each.
func (p *reader) alternatives(lhs int) error {
	for {
		seq, err := p.sequence()
		if err != nil {
			return err
		}
		p.g.add(lhs, seq...)
		p.space()
		if !p.take('|') {
			return nil
		}
	}
}

func (p *reader) sequence() ([]sym, error) {
	var out []sym
	for {
		p.space()
		if p.i >= len(p.src) || p.atRuleStart() {
			return out, nil
		}
		c := p.src[p.i]
		if c == '|' || c == ')' {
			return out, nil
		}
		atom, err := p.atom()
		if err != nil {
			return nil, err
		}
		if p.i < len(p.src) {
			switch p.src[p.i] {
			case '*', '+', '?':
				atom = []sym{{nt: p.repeat(atom, p.src[p.i])}}
				p.advance(1)
			}
		}
		out = append(out, atom...)
	}
}

// repeat makes a nonterminal for atom*, atom+ or atom?. Repetition is left
// recursive, which suits an Earley recognizer.
func (p *reader) repeat(atom []sym, op byte) int {
	g := p.g
	n := g.fresh()
	self := sym{nt: n}
	switch op {
	case '*':
		g.add(n)
		g.add(n, append([]sym{self}, atom...)...)
	case '+':
		g.add(n, atom...)
		g.add(n, append([]sym{self}, atom...)...)
	case '?':
		g.add(n)
		g.add(n, atom...)
	}
	return n
}

// atom parses one literal, class, group or rule name, as a symbol sequence.
func (p *reader) atom() ([]sym, error) {
	c := p.src[p.i]
	switch {
	case c == '"':
		return p.literal()
	case c == '[':
		set, err := p.class()
		if err != nil {
			return nil, err
		}
		return []sym{{term: set}}, nil
	case c == '(':
		p.advance(1)
		n := p.g.fresh()
		if err := p.alternatives(n); err != nil {
			return nil, err
		}
		p.space()
		if !p.take(')') {
			return nil, p.errorf("expected ')'")
		}
		return []sym{{nt: n}}, nil
	case isNameByte(c):
		at := pos{p.line, p.col}
		name := p.name()
		if !p.defined[name] {
			p.g.pending[name] = append(p.g.pending[name], at)
		}
		return []sym{{nt: p.g.nonterminal(name)}}, nil
	}
	return nil, p.errorf("unexpected %q", c)
}

// escape reads the character after a backslash.
func (p *reader) escape() (byte, error) {
	p.advance(1)
	if p.i >= len(p.src) {
		return 0, p.errorf("escape at end of input")
	}
	c := p.src[p.i]
	p.advance(1)
	switch c {
	case 'n':
		return '\n', nil
	case 't':
		return '\t', nil
	case 'r':
		return '\r', nil
	case '\\', '"', ']', '[', '-', '^':
		return c, nil
	}
	return 0, p.errorf("unknown escape \\%c", c)
}

func (p *reader) literal() ([]sym, error) {
	p.advance(1)
	var out []sym
	for {
		if p.i >= len(p.src) || p.src[p.i] == '\n' {
			return nil, p.errorf("literal not closed")
		}
		if p.take('"') {
			return out, nil
		}
		c := p.src[p.i]
		if c == '\\' {
			var err error
			if c, err = p.escape(); err != nil {
				return nil, err
			}
		} else {
			p.advance(1)
		}
		var set [256]bool
		set[c] = true
		out = append(out, sym{term: &set})
	}
}

func (p *reader) class() (*[256]bool, error) {
	p.advance(1)
	var set [256]bool
	negate := p.take('^')
	char := func() (byte, error) {
		if p.src[p.i] == '\\' {
			return p.escape()
		}
		c := p.src[p.i]
		p.advance(1)
		return c, nil
	}
	for !p.take(']') {
		if p.i >= len(p.src) {
			return nil, p.errorf("class not closed")
		}
		lo, err := char()
		if err != nil {
			return nil, err
		}
		hi := lo
		if p.i+1 < len(p.src) && p.src[p.i] == '-' && p.src[p.i+1] != ']' {
			p.advance(1)
			if hi, err = char(); err != nil {
				return nil, err
			}
		}
		for c := int(lo); c <= int(hi); c++ {
			set[c] = true
		}
	}
	if negate {
		for c := range set {
			set[c] = !set[c]
		}
	}
	return &set, nil
}
