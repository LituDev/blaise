// Package lexer turns Blaise source into tokens. Comments and newlines are
// kept as tokens because the formatter needs them; the parser skips comments.
package lexer

import (
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

type lexer struct {
	file  string
	src   string
	off   int
	line  int
	col   int
	diags *diag.List
	toks  []token.Token
	space bool
}

// Lex returns the tokens of src, ending with EOF. Errors go to diags; the
// lexer always continues to the end of the input.
func Lex(file, src string, diags *diag.List) []token.Token {
	l := &lexer{file: file, src: src, line: 1, col: 1, diags: diags}
	if !utf8.ValidString(src) {
		// Report the first bad byte and continue on the replacement text.
		for i := 0; i < len(src); {
			r, n := utf8.DecodeRuneInString(src[i:])
			if r == utf8.RuneError && n == 1 {
				p := posAt(src, i)
				diags.Errorf(diag.LexBadUTF8, file, diag.Range{Start: p, End: diag.Pos{Line: p.Line, Col: p.Col + 1}}, "source is not valid UTF-8")
				break
			}
			i += n
		}
		l.src = strings.ToValidUTF8(src, "�")
	}
	l.run()
	return l.toks
}

func posAt(src string, off int) diag.Pos {
	line, col := 1, 1
	for i := 0; i < off; i++ {
		if src[i] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	return diag.Pos{Line: line, Col: col}
}

func (l *lexer) pos() diag.Pos { return diag.Pos{Line: l.line, Col: l.col} }

func (l *lexer) peek(n int) byte {
	if l.off+n < len(l.src) {
		return l.src[l.off+n]
	}
	return 0
}

func (l *lexer) advance(n int) {
	for i := 0; i < n && l.off < len(l.src); i++ {
		if l.src[l.off] == '\n' {
			l.line++
			l.col = 1
		} else {
			l.col++
		}
		l.off++
	}
}

func (l *lexer) emit(k token.Kind, start int, startPos diag.Pos) {
	l.toks = append(l.toks, token.Token{Kind: k, Text: l.src[start:l.off], Pos: startPos, End: l.pos(), Spaced: l.space})
	l.space = false
}

func (l *lexer) errAt(code string, p diag.Pos, msg string) {
	l.diags.Errorf(code, l.file, diag.Range{Start: p, End: l.pos()}, "%s", msg)
}

var puncts = []struct {
	s string
	k token.Kind
}{
	// longest first
	{"..=", token.DotDotEq},
	{"..", token.DotDot}, {"->", token.Arrow}, {"+=", token.PlusEq}, {"-=", token.MinusEq},
	{"*=", token.StarEq}, {"<<", token.Shl}, {">>", token.Shr}, {"&&", token.AndAnd},
	{"||", token.OrOr}, {"==", token.Eq}, {"!=", token.Ne}, {"<=", token.Le}, {"<-", token.LArrow}, {">=", token.Ge},
	{"(", token.LParen}, {")", token.RParen}, {"[", token.LBrack}, {"]", token.RBrack},
	{"{", token.LBrace}, {"}", token.RBrace}, {",", token.Comma}, {":", token.Colon},
	{".", token.Dot}, {"?", token.Question}, {"=", token.Assign}, {"+", token.Plus},
	{"-", token.Minus}, {"*", token.Star}, {"/", token.Slash}, {"%", token.Percent},
	{"&", token.Amp}, {"|", token.Pipe}, {"^", token.Caret}, {"!", token.Bang},
	{"<", token.Lt}, {">", token.Gt},
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

func isWord(c byte) bool { return isLetter(c) || isDigit(c) }

// while takes the bytes that are in a set, and says how many there were.
func (l *lexer) while(in func(byte) bool) (n int) {
	for l.off+n < len(l.src) && in(l.src[l.off+n]) {
		n++
	}
	l.advance(n)
	return n
}

func (l *lexer) run() {
	for l.off < len(l.src) {
		c := l.src[l.off]
		start, sp := l.off, l.pos()
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.advance(1)
			l.space = true
		case c == '\n':
			l.advance(1)
			l.toks = append(l.toks, token.Token{Kind: token.Newline, Text: "\n", Pos: sp, End: l.pos()})
			l.space = false
		case c == '/' && l.peek(1) == '/':
			l.while(func(c byte) bool { return c != '\n' })
			// Trailing whitespace is not part of the comment.
			end := l.off
			for end > start && (l.src[end-1] == ' ' || l.src[end-1] == '\t' || l.src[end-1] == '\r') {
				end--
			}
			l.toks = append(l.toks, token.Token{Kind: token.Comment, Text: l.src[start:end], Pos: sp, End: diag.Pos{Line: sp.Line, Col: sp.Col + end - start}, Spaced: l.space})
			l.space = false
		case c == ';':
			l.advance(1)
			l.errAt(diag.LexSemicolon, sp, "semicolons are not used; put one statement per line")
			l.space = true
		case isLetter(c):
			l.while(isWord)
			k := token.Ident
			if kw, ok := token.Keywords[l.src[start:l.off]]; ok {
				k = kw
			}
			l.emit(k, start, sp)
		case isDigit(c):
			l.number(start, sp)
		case c == '"':
			l.text(start, sp)
		default:
			matched := false
			for _, p := range puncts {
				if strings.HasPrefix(l.src[l.off:], p.s) {
					l.advance(len(p.s))
					l.emit(p.k, start, sp)
					matched = true
					break
				}
			}
			if !matched {
				_, n := utf8.DecodeRuneInString(l.src[l.off:])
				l.advance(n)
				l.errAt(diag.LexBadChar, sp, "character "+quoteChar(l.src[start:l.off])+" is not allowed here")
				l.space = true
			}
		}
	}
	l.toks = append(l.toks, token.Token{Kind: token.EOF, Pos: l.pos(), End: l.pos()})
}

func quoteChar(s string) string { return "'" + s + "'" }

func (l *lexer) number(start int, sp diag.Pos) {
	isHex := l.src[l.off] == '0' && (l.peek(1) == 'x' || l.peek(1) == 'X')
	isBin := l.src[l.off] == '0' && (l.peek(1) == 'b' || l.peek(1) == 'B')
	kind := token.Int
	var digits string
	if isHex || isBin {
		l.advance(2)
		ds := l.off
		l.while(isWord)
		digits = l.src[ds:l.off]
		ok := digits != ""
		for i := 0; i < len(digits); i++ {
			d := digits[i]
			switch {
			case d == '_':
			case isBin && (d == '0' || d == '1'):
			case isHex && (isDigit(d) || d >= 'a' && d <= 'f' || d >= 'A' && d <= 'F'):
			default:
				ok = false
			}
		}
		if !ok || !goodSeparators(digits) {
			l.errAt(diag.LexBadNumber, sp, "malformed number "+l.src[start:l.off])
		} else {
			base := 16
			if isBin {
				base = 2
			}
			l.checkWidth(digits, base, sp, l.src[start:l.off])
		}
		l.emit(kind, start, sp)
		return
	}
	digit := func(c byte) bool { return isDigit(c) || c == '_' }
	l.while(digit)
	// A '.' followed by a digit makes a float; '..' is a range operator.
	if l.peek(0) == '.' && isDigit(l.peek(1)) {
		kind = token.Float
		l.advance(1)
		l.while(digit)
	}
	bad := l.while(isWord) > 0
	text := l.src[start:l.off]
	for _, part := range strings.Split(text, ".") {
		if !goodSeparators(part) {
			bad = true
		}
	}
	if bad {
		l.errAt(diag.LexBadNumber, sp, "malformed number "+text)
	} else if kind == token.Int {
		l.checkWidth(text, 10, sp, text)
	}
	l.emit(kind, start, sp)
}

// maxLit is the largest integer literal: 2^127-1. Arithmetic is done in
// 128 bits, so a literal past it could only be written down by wrapping it.
var maxLit = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 127), big.NewInt(1))

// checkWidth rejects an integer literal larger than maxLit.
func (l *lexer) checkWidth(digits string, base int, sp diag.Pos, text string) {
	v, ok := new(big.Int).SetString(strings.ReplaceAll(digits, "_", ""), base)
	if ok && v.Cmp(maxLit) > 0 {
		l.errAt(diag.LexBadNumber, sp, "integer "+text+" is larger than 2^127-1, the widest value arithmetic is done in")
	}
}

// goodSeparators rejects a leading, trailing or doubled '_'.
func goodSeparators(s string) bool {
	return s != "" && s[0] != '_' && s[len(s)-1] != '_' && !strings.Contains(s, "__")
}

func (l *lexer) text(start int, sp diag.Pos) {
	l.advance(1)
	for {
		if l.off >= len(l.src) || l.src[l.off] == '\n' {
			l.errAt(diag.LexUnterminated, sp, "text literal is not closed on this line")
			l.emit(token.Text, start, sp)
			return
		}
		c := l.src[l.off]
		if c == '"' {
			l.advance(1)
			l.emit(token.Text, start, sp)
			return
		}
		if c == '$' && l.peek(1) == '{' {
			l.errAt(diag.LexInterpolation, l.pos(), "text literals have no interpolation; turn a value into text with describe(x) and write the parts separately")
		}
		if c == '\\' {
			ep := l.pos()
			switch l.peek(1) {
			case 'n', 'r', 't', '\\', '"':
				l.advance(2)
			case 'u':
				l.advance(2)
				ok := l.peek(0) == '{'
				if ok {
					l.advance(1)
					n := l.while(isHexDigit)
					ok = n >= 1 && n <= 6 && l.peek(0) == '}'
					if l.peek(0) == '}' {
						l.advance(1)
					}
				}
				if !ok {
					l.errAt(diag.LexBadEscape, ep, `\u needs the form \u{1F600}`)
				}
			default:
				l.advance(1)
				if l.off < len(l.src) && l.src[l.off] != '\n' {
					_, n := utf8.DecodeRuneInString(l.src[l.off:])
					l.advance(n)
				}
				l.errAt(diag.LexBadEscape, ep, `unknown escape; use \n \r \t \\ \" or \u{...}`)
			}
			continue
		}
		_, n := utf8.DecodeRuneInString(l.src[l.off:])
		l.advance(n)
	}
}

func isHexDigit(c byte) bool { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
