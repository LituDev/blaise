// Package types defines the semantic types of Blaise.
package types

import (
	"fmt"
	"math/big"
	"slices"
	"strings"
)

type Type interface {
	String() string
}

// ---------------------------------------------------------------- integers

var (
	I64Min = new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 63))
	U64Max = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1))
	I64Max = new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 63), big.NewInt(1))
)

// Int is the integer range Lo..=Hi. Name is set for the named fixed-width
// types (U8 ... I64) and kept by values declared with them; arithmetic
// results have no name.
type Int struct {
	Lo, Hi *big.Int
	Name   string
	// Mode is IntWrap for Wrap[U8] ... Wrap[U64], whose + - * | ^ << are
	// modulo 2^n, and IntCount for Count, a U64 that any amount up to a
	// U32 is added to without a proof. Both are stored as their Name.
	Mode IntMode
}

type IntMode int

const (
	IntPlain IntMode = iota
	IntWrap
	IntCount
)

// WrapOf is Wrap[name] for an unsigned named type.
func WrapOf(name string) *Int {
	t := Named(name)
	if t == nil || t.Lo.Sign() < 0 {
		return nil
	}
	t.Mode = IntWrap
	return t
}

// CountType is Count.
func CountType() *Int {
	t := Named("U64")
	t.Mode = IntCount
	return t
}

func NewInt(lo, hi int64) *Int { return &Int{Lo: big.NewInt(lo), Hi: big.NewInt(hi)} }

func RangeOf(lo, hi *big.Int) *Int {
	return &Int{Lo: new(big.Int).Set(lo), Hi: new(big.Int).Set(hi)}
}

func (t *Int) String() string {
	switch t.Mode {
	case IntWrap:
		return "Wrap[" + t.Name + "]"
	case IntCount:
		return "Count"
	}
	if t.Name != "" {
		return t.Name
	}
	return fmt.Sprintf("Int in %s..=%s", t.Lo, t.Hi)
}

// Fits64 reports whether the range lies within I64 or within U64.
func (t *Int) Fits64() bool {
	return (t.Lo.Cmp(I64Min) >= 0 && t.Hi.Cmp(I64Max) <= 0) || (t.Lo.Sign() >= 0 && t.Hi.Cmp(U64Max) <= 0)
}

func (t *Int) Contains(o *Int) bool { return t.Lo.Cmp(o.Lo) <= 0 && t.Hi.Cmp(o.Hi) >= 0 }

// Width is the bit width of the named type, or of the smallest unsigned
// named type covering the range.
func (t *Int) Width() int {
	if w, ok := namedWidth[t.Name]; ok {
		return w
	}
	for _, w := range []int{8, 16, 32, 64} {
		if t.Hi.Cmp(new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(w)), big.NewInt(1))) <= 0 {
			return w
		}
	}
	return 64
}

var namedWidth = map[string]int{"U8": 8, "U16": 16, "U32": 32, "U64": 64, "I8": 8, "I16": 16, "I32": 32, "I64": 64}

// Named returns the named fixed-width type, or nil.
func Named(name string) *Int {
	w, ok := namedWidth[name]
	if !ok {
		return nil
	}
	one := big.NewInt(1)
	if name[0] == 'U' {
		return &Int{Lo: big.NewInt(0), Hi: new(big.Int).Sub(new(big.Int).Lsh(one, uint(w)), one), Name: name}
	}
	lo := new(big.Int).Neg(new(big.Int).Lsh(one, uint(w-1)))
	hi := new(big.Int).Sub(new(big.Int).Lsh(one, uint(w-1)), one)
	return &Int{Lo: lo, Hi: hi, Name: name}
}

// NamedFor returns the named type of the given width and signedness.
func NamedFor(width int, signed bool) *Int {
	p := "U"
	if signed {
		p = "I"
	}
	return Named(fmt.Sprintf("%s%d", p, width))
}

// Hull is the smallest range containing both.
func Hull(a, b *Int) *Int {
	r := &Int{Lo: minBig(a.Lo, b.Lo), Hi: maxBig(a.Hi, b.Hi)}
	if a.Name == b.Name {
		r.Name = a.Name
	}
	return r
}

func minBig(a, b *big.Int) *big.Int {
	if a.Cmp(b) <= 0 {
		return new(big.Int).Set(a)
	}
	return new(big.Int).Set(b)
}

func maxBig(a, b *big.Int) *big.Int {
	if a.Cmp(b) >= 0 {
		return new(big.Int).Set(a)
	}
	return new(big.Int).Set(b)
}

// ---------------------------------------------------------------- scalars

type Basic int

const (
	Bool Basic = iota
	F32
	F64
	Unit  // the value of a statement or a function with no result
	Never // the type of an expression that always leaves: fail, return, ...
	None  // the type of `none` before an expected type gives it one
)

func (b Basic) String() string {
	return [...]string{"Bool", "F32", "F64", "()", "Never", "none"}[b]
}

// ---------------------------------------------------------------- collections

type CollKind int

const (
	KindList CollKind = iota // List[T, max N]; Bytes is List[U8, max N]
	KindArray
	KindQueue
)

type Coll struct {
	Kind CollKind
	Elem Type
	Cap  int64 // N
	// CapOf is the capacity parameter Cap stands for, or nil.
	CapOf *Record
	// Grow marks a List written with no max (spec 4.3.1): it lives on the
	// heap and has one owner. Its Cap is GrowMax, which no length passes.
	Grow bool
	// Lent marks a View[T] (spec 4.3.2), a let parameter that reads the
	// elements of any list, array, slice or text where they are. Grow is set
	// too: a view is kept nowhere and copied nowhere, as a growable list is.
	Lent bool
	// Edit marks a View taken inout: its elements can be changed, its
	// length cannot.
	Edit bool
}

// GrowMax is the most elements a growable list holds: its length fits
// every integer type that holds a length.
const GrowMax = 1<<31 - 1

// GrowList is List[T], and ViewOf is View[T].
func GrowList(elem Type) *Coll { return &Coll{Kind: KindList, Elem: elem, Cap: GrowMax, Grow: true} }

func ViewOf(elem Type) *Coll {
	return &Coll{Kind: KindList, Elem: elem, Cap: GrowMax, Grow: true, Lent: true}
}

// Lent reports whether t is a View[T].
func Lent(t Type) bool {
	c, ok := t.(*Coll)
	return ok && c.Lent
}

// Edited reports whether t is a View[T] taken inout.
func Edited(t Type) bool {
	c, ok := t.(*Coll)
	return ok && c.Edit
}

// Growable reports whether t is a growable list, or a view, which is moved
// and copied no more than one.
func Growable(t Type) bool {
	c, ok := t.(*Coll)
	return ok && c.Grow
}

func (c *Coll) String() string {
	switch c.Kind {
	case KindArray:
		return fmt.Sprintf("Array[%s, %s]", c.Elem, capText(c.Cap, c.CapOf))
	case KindQueue:
		return fmt.Sprintf("Queue[%s, max %s]", c.Elem, capText(c.Cap, c.CapOf))
	}
	if c.Lent {
		return fmt.Sprintf("View[%s]", c.Elem)
	}
	if i, ok := c.Elem.(*Int); ok && i.Name == "U8" && i.Mode != IntWrap {
		if c.Grow {
			return "Bytes"
		}
		return fmt.Sprintf("Bytes[max %s]", capText(c.Cap, c.CapOf))
	}
	if c.Grow {
		return fmt.Sprintf("List[%s]", c.Elem)
	}
	return fmt.Sprintf("List[%s, max %s]", c.Elem, capText(c.Cap, c.CapOf))
}

// Text is UTF-8 text of at most Max bytes.
type Text struct {
	Max   int64
	MaxOf *Record // the capacity parameter Max stands for, or nil
}

func (t *Text) String() string {
	return fmt.Sprintf("Text[max %s]", capText(t.Max, t.MaxOf))
}

// ---------------------------------------------------------------- declared types

type Field struct {
	Name  string
	Type  Type
	CName string // the C struct's member, where its name is another
}

// Member is what C calls the field.
func (f Field) Member() string {
	if f.CName != "" {
		return f.CName
	}
	return f.Name
}

type Record struct {
	Module string // dotted module path; "" for built-ins
	Name   string
	Fields []Field
	CType  string // the C struct of a contract record (spec 14), or ""
	// Param is set for a type parameter while the body of its function is
	// checked for every type at once: a record nothing is known of.
	Param bool
	// Has is what a type parameter is declared to have.
	Has Bound
	// Sample is the capacity a capacity parameter has while its declaration
	// is checked, and 0 for a type parameter. Each has another.
	Sample int64
	// AsError is what `E: Error` stands for while its declaration is checked.
	AsError *Enum
	Made
}

// Bound is a set of what a type parameter is known to have.
type Bound uint8

const (
	Equal   Bound = 1 << iota // == and !=
	Ordered                   // < and the rest
	Number                    // + - * /
	Hashed                    // hash_of
	Fails                     // it is an error type
)

// Bounds are the names a declaration uses, each with all it says.
var Bounds = map[string]Bound{
	"Equal": Equal, "Ordered": Equal | Ordered, "Number": Equal | Ordered | Number, "Key": Equal | Hashed, "Error": Fails,
}

// ParamHas reports whether t is a type parameter that has b.
func ParamHas(t Type, b Bound) bool {
	r, ok := t.(*Record)
	return ok && r.Param && r.Has&b == b
}

// Satisfies reports whether t has all of b.
func Satisfies(t Type, b Bound) bool {
	if r, ok := t.(*Record); ok && r.Param {
		return r.Has&b == b
	}
	if e, ok := t.(*Enum); b&Fails != 0 && (!ok || !e.IsError) {
		return false
	}
	if b&Ordered != 0 && !hasOrder(t) || b&Number != 0 && !isNumber(t) || b&Hashed != 0 && !Hashable(t) {
		return false
	}
	return b&Equal == 0 || Comparable(t)
}

func isNumber(t Type) bool {
	_, ok := t.(*Int)
	return ok || t == Type(F32) || t == Type(F64)
}

func hasOrder(t Type) bool {
	switch t := t.(type) {
	case *Int:
		return t.Mode != IntWrap
	case *Text:
		return true
	}
	return isNumber(t)
}

// Hashable reports whether hash_of is defined for t: equal values have to
// have equal hashes, which floats do not (0.0 and -0.0).
func Hashable(t Type) bool {
	switch x := t.(type) {
	case *Int, *Text, *RowId:
		return true
	case Basic:
		return x == Bool
	case *Coll:
		if x.Kind == KindQueue {
			return false
		}
	case *Record:
		if x.Param {
			return x.Has&Hashed != 0
		}
	case *Optional, *Enum:
	default:
		return false
	}
	return !slices.ContainsFunc(Parts(t), func(p Type) bool { return !Hashable(p) })
}

// Size is what a capacity parameter stands for: N, or while a declaration is
// checked the capacity parameter Of.
type Size struct {
	N  int64
	Of *Record
}

func (s *Size) String() string { return "max " + capText(s.N, s.Of) }

func capText(n int64, of *Record) string {
	if of != nil {
		return of.Name
	}
	return fmt.Sprint(n)
}

// Made says what a type was made of, when it is `Pair[U8, Bool]` of a generic
// `type Pair[A, B]`.
type Made struct {
	Of   Type   // the generic type, or nil
	Args []Type // what its parameters are; of the generic type, themselves
	Inst int    // tells apart the types made of one
}

func (m *Made) args() string {
	if len(m.Args) == 0 {
		return ""
	}
	var as []string
	for _, a := range m.Args {
		as = append(as, a.String())
	}
	return "[" + strings.Join(as, ", ") + "]"
}

// Symbol names a type apart from the others of its module.
func (m *Made) Symbol(name string) string {
	if m.Of == nil {
		return name
	}
	return fmt.Sprintf("g%d_%s", m.Inst, name) // no type is declared in lower case
}

// Origin is the declared type t is: the generic one, when t was made of one.
func Origin(t Type) Type {
	if m := MadeOf(t); m != nil && m.Of != nil {
		return m.Of
	}
	return t
}

// MadeOf gives what t was made of, or nil for a type that is never generic.
func MadeOf(t Type) *Made {
	switch t := t.(type) {
	case *Record:
		return &t.Made
	case *Enum:
		return &t.Made
	}
	return nil
}

func (r *Record) String() string { return qual(r.Module, r.Name) + r.args() }

func (r *Record) Field(name string) (Type, bool) {
	for _, f := range r.Fields {
		if f.Name == name {
			return f.Type, true
		}
	}
	return nil, false
}

type Variant struct {
	Name    string
	Payload []Type
	Code    *big.Int // the foreign result code mapped to this variant, in a contract
}

// Enum covers enum and error declarations.
type Enum struct {
	// ParamOf is the type parameter `E: Error` this stands for while a
	// generic function is checked: an error nothing is known of.
	ParamOf  *Record
	Module   string
	Name     string
	IsError  bool
	Variants []Variant
	Made
}

func (e *Enum) String() string { return qual(e.Module, e.Name) + e.args() }

func (e *Enum) Variant(name string) (int, bool) {
	for i, v := range e.Variants {
		if v.Name == name {
			return i, true
		}
	}
	return -1, false
}

func (e *Enum) HasPayload() bool {
	for _, v := range e.Variants {
		if len(v.Payload) > 0 {
			return true
		}
	}
	return false
}

func qual(mod, name string) string {
	if mod == "" {
		return name
	}
	parts := strings.Split(mod, ".")
	return parts[len(parts)-1] + "." + name
}

// ---------------------------------------------------------------- wrappers

type Optional struct{ Elem Type }

func (o *Optional) String() string { return o.Elem.String() + "?" }

// Result is `T or E`. It is not a value type: it exists only as the type
// of an expression that must be handled where it appears. Val is Unit for
// `or E` alone.
type Result struct {
	Val Type
	Err *Enum
}

func (r *Result) String() string {
	if r.Val == Unit {
		return "or " + r.Err.String()
	}
	return r.Val.String() + " or " + r.Err.String()
}

// Capability is one of the System capabilities, or System itself.
type Capability struct{ Name string }

// Owned is a foreign handle declared in a contract (spec 14): one owner,
// released once when the owner goes out of scope. CType and Release are the
// C++ texts from the contract.
type Owned struct {
	Module, Name   string
	CType, Release string
	NeverBlocks    bool // releasing one waits for nothing
}

func (o *Owned) String() string { return qual(o.Module, o.Name) }

// Callback is the type of a foreign function's parameter that takes a
// Blaise function (spec 14). CType is the C function pointer type.
type Callback struct {
	Module, Name string
	Params       []Type
	Inout        []bool // the parameters that C lends to be written
	Result       Type   // Unit when nothing is returned
	CType        string
	// Exprs and Lens are the C++ for each parameter, and for the length of a view:
	// "" for what C passes in its place.
	Exprs, Lens []string
	When        string // "call", "library", "thread", or "" for any time
}

func (c *Callback) String() string { return qual(c.Module, c.Name) }

// Func is the type of a parameter that takes a function, `fn(T, T) -> Bool`.
// No value has it: a call names the function, and the callee is compiled for
// it.
type Func struct {
	Params []Type
	Result Type  // Unit when nothing is returned
	Err    *Enum // what it can fail with, or nil
}

func (f *Func) String() string {
	var ps []string
	for _, p := range f.Params {
		ps = append(ps, p.String())
	}
	s := "fn(" + strings.Join(ps, ", ") + ")"
	if f.Result != Type(Unit) {
		s += " -> " + f.Result.String()
	}
	if f.Err != nil {
		if f.Result == Type(Unit) {
			s += " ->"
		}
		s += " or " + f.Err.String()
	}
	return s
}

func (c *Capability) String() string { return c.Name }

// ---------------------------------------------------------------- tables

// Table is a fixed-capacity collection of rows (spec 10). Row is the row
// type, a record whose fields are the columns; Id is the type of its IDs.
type Table struct {
	Module string
	Name   string
	Row    *Record
	Id     *RowId
	Cap    int64
}

func (t *Table) String() string { return qual(t.Module, t.Name) }

// RowId names one row of one table: a slot index and a generation.
type RowId struct {
	Table *Table
	Name  string // the declared name, Row + "Id"
}

func (r *RowId) String() string { return qual(r.Table.Module, r.Name) }

// View is a row view returned by get, edit, at and edit_at, or bound by a
// table loop. It is a projection of the row, not a value (spec 10.1).
type View struct {
	Table   *Table
	Mutable bool
}

func (v *View) String() string {
	if v.Mutable {
		return "edit view of " + v.Table.String()
	}
	return "view of " + v.Table.String()
}

// ---------------------------------------------------------------- tasks

// Chan is `Chan[T, max N]` (spec 13.4): a row ID into the runtime's table
// of channels of this type, copied, compared and stored like one.
type Chan struct {
	Elem  Type
	Cap   int64
	CapOf *Record // the capacity parameter Cap stands for, or nil
}

func (c *Chan) String() string {
	return fmt.Sprintf("Chan[%s, max %s]", c.Elem, capText(c.Cap, c.CapOf))
}

// TaskType is the type of a running task, `Task`, or of a group of at most Max
// of them, `Tasks[max N]` (spec 13.2): one owner, joined before its scope ends.
type TaskType struct {
	Max   int64   // 0 for a Task
	MaxOf *Record // the capacity parameter Max stands for, or nil
}

func (t *TaskType) String() string {
	if t.Max == 0 {
		return "Task"
	}
	return fmt.Sprintf("Tasks[max %s]", capText(t.Max, t.MaxOf))
}

// Task is the one task type.
var Task = &TaskType{}

// ---------------------------------------------------------------- relations

// Parts are the types of the values that a value of t is made of. A channel is not made
// of what is sent through it, nor an ID of its row.
func Parts(t Type) []Type {
	var out []Type
	switch t := t.(type) {
	case *Optional:
		return []Type{t.Elem}
	case *Coll:
		return []Type{t.Elem}
	case *Result:
		return []Type{t.Val}
	case *Record:
		for _, f := range t.Fields {
			out = append(out, f.Type)
		}
	case *Enum:
		for _, v := range t.Variants {
			out = append(out, v.Payload...)
		}
	}
	return out
}

// Holds reports whether t, or a type that a value of t is made of, is one. Types are
// looked at once each, for one that contains itself is refused later.
func Holds(t Type, is func(Type) bool) bool {
	seen := map[Type]bool{}
	var in func(Type) bool
	in = func(u Type) bool {
		if u == nil || seen[u] {
			return false
		}
		seen[u] = true
		return is(u) || slices.ContainsFunc(Parts(u), in)
	}
	return in(t)
}

// Alike reports whether what holds a can stand where one that holds b is wanted, as it
// is: they are identical, and an integer wraps in both or in none (spec 4.1.1).
func Alike(a, b Type) bool {
	x, ok1 := a.(*Int)
	y, ok2 := b.(*Int)
	if ok1 && ok2 && (x.Mode == IntWrap) != (y.Mode == IntWrap) {
		return false
	}
	return Identical(a, b)
}

// Identical compares types structurally. Int ranges must be equal; of what holds
// integers, whether they wrap too.
func Identical(a, b Type) bool {
	switch x := a.(type) {
	case *Int:
		y, ok := b.(*Int)
		return ok && x.Lo.Cmp(y.Lo) == 0 && x.Hi.Cmp(y.Hi) == 0
	case Basic:
		y, ok := b.(Basic)
		return ok && x == y
	case *Coll:
		y, ok := b.(*Coll)
		return ok && x.Kind == y.Kind && x.Cap == y.Cap && x.Grow == y.Grow && x.Lent == y.Lent && x.Edit == y.Edit && Alike(x.Elem, y.Elem)
	case *Text:
		y, ok := b.(*Text)
		return ok && x.Max == y.Max
	case *Optional:
		y, ok := b.(*Optional)
		return ok && Alike(x.Elem, y.Elem)
	case *Capability:
		y, ok := b.(*Capability)
		return ok && x.Name == y.Name
	case *View:
		y, ok := b.(*View)
		return ok && x.Table == y.Table && x.Mutable == y.Mutable
	case *TaskType:
		y, ok := b.(*TaskType)
		return ok && x.Max == y.Max
	case *Chan:
		y, ok := b.(*Chan)
		return ok && x.Cap == y.Cap && Alike(x.Elem, y.Elem)
	}
	return a == b // records, enums: by identity
}

// Comparable reports whether == is defined (spec 4.4).
func Comparable(t Type) bool { return comparable(t, false) }

// comparable is Comparable, where floats says that a float inside a record
// is compared too, as those an enum carries are.
func comparable(t Type, floats bool) bool {
	switch x := t.(type) {
	case *Int, *RowId, *Chan, *Text:
		return true
	case Basic:
		return x == Bool || isNumber(x)
	case *Coll:
		if x.Kind == KindQueue {
			return false
		}
	case *Record:
		if x.Param {
			return x.Has&Equal != 0
		}
		if !floats && slices.ContainsFunc(x.Fields, func(f Field) bool { return f.Type == Type(F32) || f.Type == Type(F64) }) {
			return false
		}
	case *Enum:
		floats = true
	case *Optional:
	default:
		return false
	}
	return !slices.ContainsFunc(Parts(t), func(p Type) bool { return !comparable(p, floats) })
}

// Copyable reports whether a value is copied freely (spec 6): scalars and
// enums without payload, and row IDs. Everything else moves or needs copy().
func Copyable(t Type) bool {
	switch x := t.(type) {
	case *Int, Basic, *Capability, *RowId, *Chan:
		return true
	case *Enum:
		return !x.HasPayload()
	case *Optional:
		return Copyable(x.Elem)
	}
	return false
}
