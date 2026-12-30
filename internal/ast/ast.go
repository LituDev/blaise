// Package ast defines the syntax tree produced by the parser.
package ast

import (
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/token"
)

// Span is the source extent of a node.
type Span struct {
	Start diag.Pos
	End   diag.Pos
}

func (s Span) Range() diag.Range { return diag.Range{Start: s.Start, End: s.End} }

// Ident is a name with its position.
type Ident struct {
	Name string
	Span Span
}

// File is one parsed source file.
type File struct {
	Path   string
	Tokens []token.Token // all tokens, comments included, with roles set
	Uses   []*Use
	Items  []Item
	Lines  int
	// Import is the header of a .contract file, whose items are in Items.
	Import *ImportDecl
}

type Use struct {
	Path []Ident
	Span Span
}

// ---------------------------------------------------------------- items

type Item interface {
	ItemSpan() Span
	ItemName() *Ident // nil for example and test blocks
}

type Doc struct{ Lines []string }

type ConstDecl struct {
	Doc   Doc
	Name  Ident
	Type  Type
	Value Expr
	Span  Span
}

type Field struct {
	Name Ident
	Type Type
	// CName is `= "member"` after a field of a C struct whose member has another
	// name, raw text; or "".
	CName string
}

// TypeParam is one of `[T, K: Key + Ordered, max N]` after the name of a
// function or a type.
type TypeParam struct {
	Ident
	Max    bool    // a capacity
	Bounds []Ident // what a type must have
}

type TypeDecl struct {
	Doc    Doc
	Name   Ident
	Types  []TypeParam // the type parameters, `type Pair[A, B] { ... }`
	Fields []Field
	Owned  *OwnedSpec // `= owned "C" release "f"`, in a contract
	// CStruct is the C type of a record declared `= struct "C" { ... }` in
	// a contract (raw text literal, quotes included); its fields are the
	// members of that C struct.
	CStruct string
	Span    Span
}

// OwnedSpec is a foreign handle type. CType and Release are raw text
// literals, quotes included.
type OwnedSpec struct {
	CType, Release string
	// NeverBlocks is `never blocks` after the release function: see ForeignSpec.
	NeverBlocks  bool
	BlocksOrigin *Origin
}

type Variant struct {
	Name    Ident
	Payload []Type
	Code    Expr // `= code`, in a contract
}

// EnumDecl covers both enum and error declarations.
type EnumDecl struct {
	Doc      Doc
	IsError  bool
	Name     Ident
	Types    []TypeParam // the type parameters
	Variants []Variant
	Span     Span
}

type TableDecl struct {
	Doc      Doc
	Name     Ident
	Row      Ident
	Capacity Expr
	Columns  []Field
	HasBody  bool
	Span     Span
}

type StateDecl struct {
	Doc   Doc
	Name  Ident
	Type  Type
	Value Expr
	Span  Span
}

type ParamMode int

const (
	ModeLet ParamMode = iota
	ModeInout
	ModeSink
	ModeSet
)

type Param struct {
	Label *Ident // external label, if declared
	Name  Ident
	Mode  ParamMode
	Type  Type
}

type ClauseKind int

const (
	ClauseRequires ClauseKind = iota
	ClauseEnsures
	ClauseReads
	ClauseWrites
	ClauseRecurses
)

type Clause struct {
	Kind    ClauseKind
	Expr    Expr      // requires, ensures
	Targets [][]Ident // reads, writes
	Depth   Expr      // recurses
	Else    Ident     // recurses
	Origin  *Origin   // contracts only: where the clause came from
	Span    Span
}

// Origin is the `from type|annotation|docs|inferred` tail of a contract
// clause: it records whether the fact is checked by the C types, stated
// by an annotation, read from the documentation or guessed by a tool.
type Origin struct {
	Name string
	Span Span
}

type FnDecl struct {
	Doc     Doc
	Name    Ident
	Types   []TypeParam // the type parameters of a generic function (spec 7.4)
	Params  []Param
	Result  Type  // nil when nothing is returned
	Error   *Type // the `or E` part
	Clauses []Clause
	Body    *Block // nil in a .api.blz
	// HeaderText is the canonical text of the first line: name, parameters
	// and return type. Used to compare .api.blz and .blz signatures.
	HeaderText string
	HeadSpan   Span
	Span       Span
	Foreign    *ForeignSpec // a foreign function, in a contract
}

// ForeignSpec is the body of a foreign function (spec 14).
type ForeignSpec struct {
	Template     string // raw text literal, quotes included
	TemplateSpan Span
	Results      []ResultTest
	Sets         []SetsLen
	Throws       *Ident // throws V
	Nothrow      bool
	// NoCallbacks is `no library callbacks`: it calls none of the functions that
	// the library was given to call `during library`.
	NoCallbacks  bool
	Nul          *ResultTest // `nul -> E.V`: text passed with $t.cstr holds a zero byte
	Traps        *ResultTest // `traps -> E.V`: a process library failed
	Timeout      *ResultTest // `timeout N ms -> E.V`: a process library took longer than N ms
	TimeoutMs    int64
	ThrowsOrigin *Origin // origin of the throws or nothrow clause
	// NeverBlocks is `never blocks`: it waits for nothing and is soon done, so a
	// light task may call it.
	NeverBlocks  bool
	BlocksOrigin *Origin
	BlocksSpan   Span
}

// CallbackDecl is `callback Name(params) -> R = "<C function pointer type>"`
// in a contract: the type of a foreign function's parameter that takes a
// Blaise function.
type CallbackDecl struct {
	Doc       Doc
	Name      Ident
	Params    []Param
	Result    Type   // nil when nothing is returned
	CType     string // raw text literal, quotes included
	CTypeSpan Span
	Parts     []CallbackPart
	// When says when C calls it: "call", "library" or "thread", or "" when
	// nothing is said and it may be at any time.
	When     string
	WhenSpan Span
	Span     Span
}

// CallbackPart is `name = "<C++>"`, `name.ptr = "<C++>"` or `name.len = "<C++>"`:
// what a parameter is made of, with $1 for the first thing C passes.
type CallbackPart struct {
	Param    Ident
	Part     string // "", "ptr" or "len"
	Text     string // raw text literal, quotes included
	TextSpan Span
	Span     Span
}

// ResultTest is `result <test> -> E` or `-> E.V`.
type ResultTest struct {
	Test    string // negative, zero, nonzero, null, false
	Err     Ident
	Variant *Ident
	Origin  *Origin
	Span    Span
}

// SetsLen is `sets p.len = result`.
type SetsLen struct {
	Param  Ident
	Origin *Origin
	Span   Span
}

// TestDecl covers `example` and `test` blocks.
type TestDecl struct {
	IsExample bool
	Name      string
	Body      *Block
	Span      Span
}

// ImportDecl is the header of a .contract file (spec 14). Header and Links
// are raw text literals, quotes included.
type ImportDecl struct {
	Lang   string
	Header string
	Links  []string
	Span   Span
}

func (d *ConstDecl) ItemSpan() Span    { return d.Span }
func (d *TypeDecl) ItemSpan() Span     { return d.Span }
func (d *EnumDecl) ItemSpan() Span     { return d.Span }
func (d *TableDecl) ItemSpan() Span    { return d.Span }
func (d *StateDecl) ItemSpan() Span    { return d.Span }
func (d *FnDecl) ItemSpan() Span       { return d.Span }
func (d *CallbackDecl) ItemSpan() Span { return d.Span }
func (d *TestDecl) ItemSpan() Span     { return d.Span }

func (d *ConstDecl) ItemName() *Ident    { return &d.Name }
func (d *TypeDecl) ItemName() *Ident     { return &d.Name }
func (d *EnumDecl) ItemName() *Ident     { return &d.Name }
func (d *TableDecl) ItemName() *Ident    { return &d.Name }
func (d *StateDecl) ItemName() *Ident    { return &d.Name }
func (d *FnDecl) ItemName() *Ident       { return &d.Name }
func (d *CallbackDecl) ItemName() *Ident { return &d.Name }
func (d *TestDecl) ItemName() *Ident     { return nil }

// Head gives the word that starts an item, and the doc comment over it.
func Head(it Item) (word string, doc Doc) {
	switch d := it.(type) {
	case *ConstDecl:
		return "const", d.Doc
	case *TypeDecl:
		return "type", d.Doc
	case *EnumDecl:
		if d.IsError {
			return "error", d.Doc
		}
		return "enum", d.Doc
	case *TableDecl:
		return "table", d.Doc
	case *StateDecl:
		return "state", d.Doc
	case *FnDecl:
		return "fn", d.Doc
	case *CallbackDecl:
		return "callback", d.Doc
	}
	if it.(*TestDecl).IsExample {
		return "example", doc
	}
	return "test", doc
}

// ---------------------------------------------------------------- types

type Type interface{ TypeSpan() Span }

// RangeType is `Int in Lo..Hi` or `Int in Lo..=Hi`.
type RangeType struct {
	Lo, Hi    Expr
	Inclusive bool
	Optional  bool
	Span      Span
}

// TypeArg is a type, a size expression, or `max size`.
type TypeArg struct {
	Type Type // set for a type argument
	Size Expr // set for a size, with or without max
	Max  bool
}

// NamedType is `[module.]Name[args]?`.
type NamedType struct {
	Module   *Ident
	Name     Ident
	Args     []TypeArg
	Optional bool
	Span     Span
}

// FnType is `fn(T, T) -> Bool`, the type of a parameter that takes a
// function.
type FnType struct {
	Params []Type
	Result Type // nil when nothing is returned
	Error  Type // what it can fail with, or nil
	Span   Span
}

func (t *RangeType) TypeSpan() Span { return t.Span }
func (t *FnType) TypeSpan() Span    { return t.Span }
func (t *NamedType) TypeSpan() Span { return t.Span }

// ---------------------------------------------------------------- statements

type Stmt interface{ StmtSpan() Span }

type Block struct {
	Stmts []Stmt
	Span  Span
}

type LetStmt struct {
	Name  Ident // "_" for a discard
	Type  Type
	Value Expr
	Span  Span
}

type VarStmt struct {
	Name  Ident
	Type  Type
	Value Expr // may be nil
	Span  Span
}

type AssignStmt struct {
	Op     token.Kind
	Target Expr
	Value  Expr
	Span   Span
}

type ReturnStmt struct {
	Value Expr
	Span  Span
}

type FailStmt struct {
	Value Expr // nil inside example/test
	Span  Span
}

type BreakStmt struct{ Span Span }
type ContinueStmt struct{ Span Span }

type ExpectStmt struct {
	Cond Expr
	Span Span
}

type ForStmt struct {
	Key  *Ident // `for id, row in t`
	Var  Ident
	Edit bool
	Iter Expr
	Body *Block
	Span Span
}

// ParallelStmt is `parallel for part in split(...) { ... } in order |v| { ... }`
// (spec 9.1). In Body, what a part has (part.x, part.at) is a Name with a dot in
// it, which no other name has.
type ParallelStmt struct {
	Var    Ident
	Args   []SplitArg
	Size   Expr
	Body   *Block
	Binder *Ident // of Order
	Order  *Block // the second block, or nil
	Span   Span
}

// SplitArg is a list, or the range of numbers, that split cuts.
type SplitArg struct {
	Label *Ident
	Value Expr
	Name  string // what a part calls its piece; "" for a range
}

type WhileStmt struct {
	Cond Cond
	Body *Block
	Span Span
}

type ExprStmt struct {
	X    Expr
	Span Span
}

// SelectKind is the form of a select arm (spec 13.5).
type SelectKind int

const (
	SelectRecv    SelectKind = iota // c -> |v| body
	SelectSend                      // c <- x -> body
	SelectClosed                    // c closed -> body
	SelectTimeout                   // timeout -> body
	SelectReady                     // conn ready -> body
)

type SelectArm struct {
	Kind   SelectKind
	Chan   Expr   // the channel, or the socket; nil for timeout
	Binder *Ident // the value received
	Value  *Name  // the variable sent
	Body   Expr   // an expression, *BlockExpr or *LeaveExpr
	Span   Span
}

// SelectStmt waits until one of several channels or sockets can be used.
type SelectStmt struct {
	Within Expr
	Arms   []SelectArm
	Span   Span
}

func (s *Block) StmtSpan() Span        { return s.Span }
func (s *LetStmt) StmtSpan() Span      { return s.Span }
func (s *VarStmt) StmtSpan() Span      { return s.Span }
func (s *AssignStmt) StmtSpan() Span   { return s.Span }
func (s *ReturnStmt) StmtSpan() Span   { return s.Span }
func (s *FailStmt) StmtSpan() Span     { return s.Span }
func (s *BreakStmt) StmtSpan() Span    { return s.Span }
func (s *ContinueStmt) StmtSpan() Span { return s.Span }
func (s *ExpectStmt) StmtSpan() Span   { return s.Span }
func (s *ForStmt) StmtSpan() Span      { return s.Span }
func (s *ParallelStmt) StmtSpan() Span { return s.Span }
func (s *WhileStmt) StmtSpan() Span    { return s.Span }
func (s *ExprStmt) StmtSpan() Span     { return s.Span }
func (s *SelectStmt) StmtSpan() Span   { return s.Span }

// ---------------------------------------------------------------- expressions

type Expr interface{ ExprSpan() Span }

type IntLit struct {
	Text string
	Span Span
}
type FloatLit struct {
	Text string
	Span Span
}
type TextLit struct {
	Text string // with quotes, as written
	Span Span
}
type BoolLit struct {
	Value bool
	Span  Span
}
type NoneLit struct{ Span Span }
type ResultRef struct{ Span Span }

// Name is a reference to a value, function, constant, type or variant.
type Name struct {
	Ident
}

// ColumnRef is `.name` inside a table predicate.
type ColumnRef struct {
	Name Ident
	Span Span
}

type SomeExpr struct {
	X    Expr
	Span Span
}

type OldExpr struct {
	X    Expr
	Span Span
}

type Unary struct {
	Op   token.Kind
	X    Expr
	Span Span
}

type Binary struct {
	Op   token.Kind
	X, Y Expr
	Span Span
}

type Member struct {
	X    Expr
	Name Ident
	Span Span
}

type Arg struct {
	Label *Ident // nil for the first, positional argument
	Value Expr   // a Name equal to the label when the shorthand was used
}

type Call struct {
	Fn   Expr
	Args []Arg
	Span Span
}

type Index struct {
	X    Expr
	Idx  Expr
	Span Span
}

// Slice is x[lo..hi], x[lo..] (Hi nil) or x[lo..=hi].
type Slice struct {
	X         Expr
	Lo, Hi    Expr
	Inclusive bool
	Span      Span
}

type FieldInit struct {
	Name  Ident
	Value Expr // nil for shorthand
}

type RecordLit struct {
	Type   Expr // Name or Member (module.Type)
	Fields []FieldInit
	Span   Span
}

type ArrayLit struct {
	Elems []Expr
	Span  Span
}

type TupleLit struct {
	Elems []Expr
	Span  Span
}

type Paren struct {
	X    Expr
	Span Span
}

// RangeExpr appears only as the iterable of a for loop, or in split.
type RangeExpr struct {
	Lo, Hi    Expr
	Inclusive bool
	Span      Span
}

// Cond is a condition with an optional `is pattern`.
type Cond struct {
	X   Expr
	Pat Pattern
}

type IfExpr struct {
	Cond Cond
	Then *Block
	Else Expr // *Block or *IfExpr, or nil
	Span Span
}

type MatchArm struct {
	Pat  Pattern
	Body Expr // an expression, *BlockExpr or *LeaveExpr
	Span Span
}

type MatchExpr struct {
	X    Expr
	Arms []MatchArm
	Span Span
}

type BlockExpr struct {
	Block *Block
}

// LeaveExpr is fail, return, break or continue where an expression is
// expected: a match arm or an else branch.
type LeaveExpr struct {
	Stmt Stmt
}

// HandleKind is the form of failure handling after an expression.
type HandleKind int

const (
	HandlePropagate HandleKind = iota // ?
	HandleElse                        // else <expr | block | stmt>
)

// GoKind is the word after `go`: what the task runs on (spec 13.2).
type GoKind int

const (
	GoHeavy GoKind = iota // an operating system thread of its own
	GoLight               // the runtime's scheduler, on a stack of a fixed size
)

func (k GoKind) String() string {
	if k == GoLight {
		return "light"
	}
	return "heavy"
}

// GoExpr is `go heavy f(args)` or `go light f(args)`: it starts a task
// (spec 13.2), and with `in g` puts it in a group. With Within it is
// `heavy f(args) within: ms`, which waits for the result of f.
type GoExpr struct {
	Kind   GoKind
	Call   *Call
	In     Expr // the group, or nil
	Within Expr // the deadline, or nil
	Span   Span
}

// FnLit is `fn(a, b) -> a.n < b.n` or `fn(x) { ... }`, a function written
// where it is passed.
type FnLit struct {
	Params []Ident
	Value  Expr   // what it gives, or nil
	Body   *Block // its statements, when it has no Value
	Span   Span
}

type Handled struct {
	X      Expr
	Kind   HandleKind
	Binder *Ident // else |err| ...
	Expr   Expr   // fallback: an expression, *BlockExpr or *LeaveExpr
	Span   Span
}

func (e *IntLit) ExprSpan() Span    { return e.Span }
func (e *FloatLit) ExprSpan() Span  { return e.Span }
func (e *TextLit) ExprSpan() Span   { return e.Span }
func (e *BoolLit) ExprSpan() Span   { return e.Span }
func (e *NoneLit) ExprSpan() Span   { return e.Span }
func (e *ResultRef) ExprSpan() Span { return e.Span }
func (e *Name) ExprSpan() Span      { return e.Span }
func (e *ColumnRef) ExprSpan() Span { return e.Span }
func (e *SomeExpr) ExprSpan() Span  { return e.Span }
func (e *OldExpr) ExprSpan() Span   { return e.Span }
func (e *Unary) ExprSpan() Span     { return e.Span }
func (e *Binary) ExprSpan() Span    { return e.Span }
func (e *Member) ExprSpan() Span    { return e.Span }
func (e *Call) ExprSpan() Span      { return e.Span }
func (e *Index) ExprSpan() Span     { return e.Span }
func (e *Slice) ExprSpan() Span     { return e.Span }
func (e *RecordLit) ExprSpan() Span { return e.Span }
func (e *ArrayLit) ExprSpan() Span  { return e.Span }
func (e *TupleLit) ExprSpan() Span  { return e.Span }
func (e *Paren) ExprSpan() Span     { return e.Span }
func (e *RangeExpr) ExprSpan() Span { return e.Span }
func (e *IfExpr) ExprSpan() Span    { return e.Span }
func (e *MatchExpr) ExprSpan() Span { return e.Span }
func (e *BlockExpr) ExprSpan() Span { return e.Block.Span }
func (e *Handled) ExprSpan() Span   { return e.Span }
func (e *GoExpr) ExprSpan() Span    { return e.Span }
func (e *FnLit) ExprSpan() Span     { return e.Span }
func (e *LeaveExpr) ExprSpan() Span { return e.Stmt.StmtSpan() }

// ---------------------------------------------------------------- patterns

type Pattern interface{ PatSpan() Span }

type WildcardPat struct{ Span Span }

type BindPat struct{ Name Ident }

type LitPat struct {
	Lit  Expr // IntLit, Unary(-IntLit), TextLit, BoolLit, FloatLit
	Span Span
}

type RangePat struct {
	Lo, Hi    Expr
	Inclusive bool
	Span      Span
}

type SomePat struct {
	Inner Pattern
	Span  Span
}

type NonePat struct{ Span Span }

type VariantPat struct {
	Module *Ident
	Type   *Ident // for Type.Variant
	Name   Ident
	Args   []Pattern
	Span   Span
}

func (p *WildcardPat) PatSpan() Span { return p.Span }
func (p *BindPat) PatSpan() Span     { return p.Name.Span }
func (p *LitPat) PatSpan() Span      { return p.Span }
func (p *RangePat) PatSpan() Span    { return p.Span }
func (p *SomePat) PatSpan() Span     { return p.Span }
func (p *NonePat) PatSpan() Span     { return p.Span }
func (p *VariantPat) PatSpan() Span  { return p.Span }
