// Package format implements `blaise fmt`.
//
// The formatter keeps the author's line breaks and rewrites everything else:
// indentation, spacing between tokens, blank lines and the alignment of field
// types. A file is formatted when Format returns it unchanged.
//
// Rules:
//   - Indentation is two spaces per open bracket, counted once per line:
//     several brackets opened on one line indent the next line by one level.
//   - A line starting with `else` that continues the previous statement, or
//     with a function clause keyword, is indented one more level.
//   - Runs of blank lines become one. Blank lines are removed at the start and
//     end of the file, after a line that opens a bracket, before a line that
//     closes one, and before continuation and clause lines.
//   - In `type` and `table` bodies, the types of consecutive fields are aligned.
//     In a `match`, the `->` of arms that start consecutive lines are aligned.
//     Nothing else is aligned: `=` and trailing comments are not.
//   - Tokens are separated by one space, except around `.`, `..`, `..=`,
//     inside brackets, before `,` `:` `?`, after prefix `-` and `!`, before the
//     `(` of a call and the `[` of an index or type arguments, and inside the
//     bars of `else |e|`. A trailing comment is preceded by one space.
package format

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/token"
)

const indentUnit = "  "

type line struct {
	toks   []*token.Token
	indent int
	text   string
	blank  bool
}

// Format returns the canonical text of a parsed file. The file must have
// parsed without errors.
func Format(f *ast.File) string {
	lines := splitLines(f.Tokens)
	computeIndent(lines)
	for _, l := range lines {
		if !l.blank {
			l.text = renderLine(l.toks)
		}
	}
	align(lines, fieldType)
	align(lines, armArrow)
	return assemble(lines)
}

func splitLines(toks []token.Token) []*line {
	var lines []*line
	cur := &line{}
	for i := range toks {
		t := &toks[i]
		switch t.Kind {
		case token.EOF:
			if len(cur.toks) > 0 {
				lines = append(lines, cur)
			}
			return lines
		case token.Newline:
			cur.blank = len(cur.toks) == 0
			lines = append(lines, cur)
			cur = &line{}
		default:
			cur.toks = append(cur.toks, t)
		}
	}
	return lines
}

func isOpener(k token.Kind) bool {
	return k == token.LParen || k == token.LBrack || k == token.LBrace
}

func isCloser(k token.Kind) bool {
	return k == token.RParen || k == token.RBrack || k == token.RBrace
}

// computeIndent assigns each line its indentation level. Each open bracket
// records the level its contents get: the level of the line it opened on,
// plus one.
func computeIndent(lines []*line) {
	var stack []int
	top := func() int {
		if len(stack) == 0 {
			return 0
		}
		return stack[len(stack)-1]
	}
	for _, l := range lines {
		if l.blank {
			continue
		}
		j := 0
		for j < len(l.toks) && isCloser(l.toks[j].Kind) {
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			j++
		}
		l.indent = top()
		if r := l.toks[0].Role; r == token.RoleCont || r == token.RoleClause {
			l.indent++
		}
		for _, t := range l.toks[j:] {
			switch {
			case isOpener(t.Kind):
				stack = append(stack, l.indent+1)
			case isCloser(t.Kind):
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
			}
		}
	}
}

// RenderTokens renders a token sequence on one line with canonical spacing,
// dropping comments and newlines. Roles must already be set.
func RenderTokens(toks []token.Token) string {
	var ptrs []*token.Token
	for i := range toks {
		if toks[i].Kind != token.Comment && toks[i].Kind != token.Newline {
			ptrs = append(ptrs, &toks[i])
		}
	}
	return renderLine(ptrs)
}

func renderLine(toks []*token.Token) string {
	var b strings.Builder
	binderOpen := false
	for i, t := range toks {
		if i > 0 && spaceBetween(toks[i-1], t, binderOpen) {
			b.WriteByte(' ')
		}
		if t.Kind == token.Pipe && t.Role == token.RoleBinder {
			binderOpen = !binderOpen
		}
		b.WriteString(t.Text)
	}
	return b.String()
}

// spaceBetween decides whether one space separates prev and cur.
// binderOpen is true between the bars of `else |e|`.
func spaceBetween(prev, cur *token.Token, binderOpen bool) bool {
	if cur.Kind == token.Comment {
		return true
	}
	switch cur.Kind {
	case token.Comma, token.RParen, token.RBrack, token.Question, token.Colon, token.DotDot, token.DotDotEq:
		return false
	case token.LParen:
		if cur.Role == token.RoleCall {
			return false
		}
	case token.LBrack:
		if cur.Role == token.RoleIndex {
			return false
		}
	case token.RBrace:
		return prev.Kind != token.LBrace
	case token.Dot:
		if cur.Role != token.RoleColumn {
			return false
		}
	case token.Pipe:
		if cur.Role == token.RoleBinder && binderOpen {
			return false
		}
	}
	switch prev.Kind {
	case token.LParen, token.LBrack, token.Dot, token.DotDot, token.DotDotEq:
		return false
	case token.Minus, token.Bang:
		if prev.Role == token.RoleUnary {
			return false
		}
	case token.Pipe:
		if prev.Role == token.RoleBinder && binderOpen {
			return false
		}
	}
	return true
}

// fieldType returns the index of the type on a line that is a field, or -1.
func fieldType(l *line) int {
	if !l.blank && len(l.toks) >= 3 && l.toks[0].Kind == token.Ident &&
		l.toks[1].Kind == token.Colon && l.toks[1].Role == token.RoleFieldColon {
		return 2
	}
	return -1
}

// align pads what is before a token on consecutive lines of one indentation, so that
// these tokens line up. at gives the index of the token, or -1.
func align(lines []*line, at func(*line) int) {
	for i := 0; i < len(lines); {
		if at(lines[i]) < 0 {
			i++
			continue
		}
		first := i
		width := 0
		for ; i < len(lines) && at(lines[i]) >= 0 && lines[i].indent == lines[first].indent; i++ {
			lines[i].text = renderLine(lines[i].toks[:at(lines[i])])
			width = max(width, len(lines[i].text))
		}
		for _, l := range lines[first:i] {
			l.text += strings.Repeat(" ", width-len(l.text)+1) + renderLine(l.toks[at(l):])
		}
	}
}

// opensBracket reports whether l leaves a bracket open, ignoring the closers
// it starts with.
func opensBracket(l *line) bool {
	depth := 0
	j := 0
	for j < len(l.toks) && isCloser(l.toks[j].Kind) {
		j++
	}
	for _, t := range l.toks[j:] {
		switch {
		case isOpener(t.Kind):
			depth++
		case isCloser(t.Kind):
			depth--
		}
	}
	return depth > 0
}

func assemble(lines []*line) string {
	var out []string
	var prev *line
	pendingBlank := false
	for _, l := range lines {
		if l.blank {
			pendingBlank = prev != nil
			continue
		}
		if pendingBlank {
			first := l.toks[0]
			drop := opensBracket(prev) || isCloser(first.Kind) ||
				first.Role == token.RoleCont || first.Role == token.RoleClause
			if !drop {
				out = append(out, "")
			}
			pendingBlank = false
		}
		out = append(out, strings.Repeat(indentUnit, l.indent)+l.text)
		prev = l
	}
	if len(out) == 0 {
		return ""
	}
	return strings.Join(out, "\n") + "\n"
}

// armArrow returns the index of the arm arrow on a line that starts a match
// arm, or -1.
func armArrow(l *line) int {
	if l.blank {
		return -1
	}
	depth := 0
	for i, t := range l.toks {
		switch {
		case isOpener(t.Kind):
			depth++
		case isCloser(t.Kind):
			depth--
		case t.Kind == token.Arrow && t.Role == token.RoleArmArrow && depth == 0:
			return i
		}
	}
	return -1
}

// Lines is src with its lines ended as Format ends them. Windows, and Git there, may
// end them with CR and LF, which says nothing of how a file is laid out.
func Lines(src string) string { return strings.ReplaceAll(src, "\r\n", "\n") }
