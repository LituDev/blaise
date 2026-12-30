// Package token defines the lexical tokens of Blaise.
package token

import "github.com/LituDev/blaise/internal/diag"

type Kind int

const (
	EOF Kind = iota
	Newline
	Comment // "//" or "///" to end of line; text includes the slashes

	Ident // any identifier; case is checked by the naming rules, not the lexer
	Int
	Float
	Text

	// punctuation
	LParen   // (
	RParen   // )
	LBrack   // [
	RBrack   // ]
	LBrace   // {
	RBrace   // }
	Comma    // ,
	Colon    // :
	Dot      // .
	DotDot   // ..
	DotDotEq // ..=
	Arrow    // ->
	Question // ?
	Assign   // =
	PlusEq   // +=
	MinusEq  // -=
	StarEq   // *=
	Plus     // +
	Minus    // -
	Star     // *
	Slash    // /
	Percent  // %
	Amp      // &
	Pipe     // |
	Caret    // ^
	Shl      // <<
	Shr      // >>
	AndAnd   // &&
	OrOr     // ||
	Bang     // !
	Eq       // ==
	Ne       // !=
	Lt       // <
	Le       // <=
	Gt       // >
	Ge       // >=
	LArrow   // <- of a send arm in a select

	keywordStart
	KwBreak
	KwConst
	KwContinue
	KwElse
	KwEnum
	KwError
	KwExpect
	KwFail
	KwFalse
	KwFn
	KwFor
	KwGo
	KwIf
	KwImport
	KwIn
	KwInout
	KwIs
	KwLet
	KwMatch
	KwNone
	KwOld
	KwOr
	KwReads
	KwRecurses
	KwRequires
	KwEnsures
	KwResult
	KwReturn
	KwSelect
	KwSet
	KwSink
	KwSome
	KwState
	KwTable
	KwTrue
	KwType
	KwUse
	KwVar
	KwWhile
	KwWrites
	keywordEnd
)

var Keywords = map[string]Kind{
	"break": KwBreak, "const": KwConst, "continue": KwContinue,
	"else": KwElse, "enum": KwEnum,
	"error": KwError, "expect": KwExpect, "fail": KwFail,
	"false": KwFalse, "fn": KwFn, "for": KwFor, "go": KwGo, "if": KwIf,
	"import": KwImport, "in": KwIn, "inout": KwInout, "is": KwIs, "let": KwLet,
	"match": KwMatch, "none": KwNone, "old": KwOld, "or": KwOr,
	"reads": KwReads, "recurses": KwRecurses,
	"requires": KwRequires, "ensures": KwEnsures, "result": KwResult,
	"return": KwReturn, "select": KwSelect, "set": KwSet, "sink": KwSink, "some": KwSome,
	"state": KwState, "table": KwTable, "true": KwTrue, "type": KwType,
	"use": KwUse, "var": KwVar, "while": KwWhile,
	"writes": KwWrites,
}

func (k Kind) IsKeyword() bool { return k > keywordStart && k < keywordEnd }

var names = map[Kind]string{
	EOF: "end of file", Newline: "end of line", Comment: "comment",
	Ident: "identifier", Int: "integer", Float: "float", Text: "text",
	LParen: "(", RParen: ")", LBrack: "[", RBrack: "]", LBrace: "{", RBrace: "}",
	Comma: ",", Colon: ":", Dot: ".", DotDot: "..", DotDotEq: "..=", Arrow: "->",
	Question: "?", Assign: "=", PlusEq: "+=", MinusEq: "-=", StarEq: "*=",
	Plus: "+", Minus: "-", Star: "*", Slash: "/", Percent: "%", Amp: "&",
	Pipe: "|", Caret: "^", Shl: "<<", Shr: ">>", AndAnd: "&&", OrOr: "||",
	Bang: "!", Eq: "==", Ne: "!=", Lt: "<", Le: "<=", Gt: ">", Ge: ">=", LArrow: "<-",
}

func (k Kind) String() string {
	if s, ok := names[k]; ok {
		return s
	}
	for s, kk := range Keywords {
		if kk == k {
			return s
		}
	}
	return "?"
}

// Role is set by the parser on tokens whose spacing depends on syntax.
// The formatter reads it; the lexer leaves it zero.
type Role uint8

const (
	RoleNone       Role = iota
	RoleUnary           // prefix - or !
	RoleCall            // ( of a call, constructor, variant or pattern
	RoleIndex           // [ of an index, slice or type arguments
	RoleColumn          // . of a column reference in a predicate (.name)
	RoleBinder          // | around an else binding
	RoleFieldColon      // : of a field in a type or table body (aligned)
	RoleClause          // first token of a function clause line
	RoleCont            // first token of an else continuation line
	RoleArmArrow        // -> of a match arm (aligned)
)

type Token struct {
	Kind Kind
	Text string // exact source text
	Pos  diag.Pos
	End  diag.Pos
	Role Role
	// Spaced is true when whitespace preceded the token on the same line.
	Spaced bool
}

func (t *Token) Range() diag.Range { return diag.Range{Start: t.Pos, End: t.End} }
