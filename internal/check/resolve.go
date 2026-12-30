// Resolution of declared types, constants and record fields.

package check

import (
	"fmt"
	"math/big"
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

func (c *checker) resolveConsts(m *Mod) {
	for _, k := range m.Consts {
		c.resolveConst(k)
	}
}

func (c *checker) resolveConst(k *Const) {
	if k.state == 2 {
		return
	}
	f := k.File
	if k.state == 1 {
		c.errorf(diag.CheckDecl, f, k.Decl.Name.Span, "constant %s is defined in terms of itself", k.Name)
		k.Type = types.Named("I64")
		k.Int = big.NewInt(0)
		k.state = 2
		return
	}
	k.state = 1
	x := ctx{m: k.Mod, f: f}
	k.Type = c.resolveType(x, k.Decl.Type)
	switch k.Type.(type) {
	case *types.Record, *types.Coll:
		if c.fieldsResolved {
			break
		}
		// A record's fields may be sized by integer constants, so constants
		// that are or hold records wait for the fields (check.go resolves
		// them again).
		k.state = 0
		return
	}
	c.constValue(x, f, k, k.Decl.Value)
	k.state = 2
}

// constValue sets the value of constant k, whose type is set, from e: an
// integer expression, a float or Bool literal, a text literal, or a record or
// an array literal of k's type whose every part is itself such a value.
func (c *checker) constValue(x ctx, f *project.SourceFile, k *Const, e ast.Expr) {
	switch t := k.Type.(type) {
	case *types.Int:
		v, ok := c.constInt(x, e)
		if !ok {
			v = new(big.Int).Set(t.Lo)
		} else if v.Cmp(t.Lo) < 0 || v.Cmp(t.Hi) > 0 {
			c.errorf(diag.CheckLiteral, f, e.ExprSpan(), "value %s is outside %s", v, t).Expected = t.String()
		}
		k.Int = v
	case types.Basic:
		if t == types.F32 || t == types.F64 {
			k.Float = c.constFloat(f, e)
			break
		}
		if t != types.Bool {
			c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a constant is an integer, a float, Bool, text, or a record or an array of them, not %s", t)
			break
		}
		b, ok := e.(*ast.BoolLit)
		if !ok {
			c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a Bool constant must be true or false")
		} else {
			k.Bool = b.Value
		}
	case *types.Text:
		lit, ok := e.(*ast.TextLit)
		if !ok {
			c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a text constant must be a text literal")
			break
		}
		k.Text = DecodeText(lit.Text)
		if int64(len(k.Text)) > t.Max {
			c.errorf(diag.CheckLiteral, f, lit.Span, "text of %d bytes does not fit %s", len(k.Text), t)
		}
	case *types.Record:
		c.constRecord(x, f, k, t, e)
	case *types.Coll:
		c.constArray(x, f, k, t, e)
	default:
		if k.Type != nil {
			c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a constant is an integer, a float, Bool, text, or a record or an array of them, not %s", k.Type)
		}
	}
}

// constRecord reads the record literal e as the value of constant k of
// record type t: every field once, each a constant value of its type.
func (c *checker) constRecord(x ctx, f *project.SourceFile, k *Const, t *types.Record, e ast.Expr) {
	lit, ok := e.(*ast.RecordLit)
	if !ok {
		c.errorf(diag.CheckDecl, f, e.ExprSpan(), "a record constant must be a record literal of %s", t)
		return
	}
	if to, ok := c.constTypeOf(x, lit.Type).(*TypeObj); !ok || to.T != types.Origin(t) {
		c.errorf(diag.CheckDecl, f, lit.Type.ExprSpan(), "a constant of type %s must be a %s literal", t, t)
		return
	}
	given := map[string]ast.Expr{}
	for _, fi := range lit.Fields {
		if _, ok := t.Field(fi.Name.Name); !ok {
			c.errorf(diag.CheckUnknown, f, fi.Name.Span, "%s has no field %s", t, fi.Name.Name)
			continue
		}
		if fi.Value == nil {
			c.errorf(diag.CheckDecl, f, fi.Name.Span, "a field of a constant takes a value: %s: ...", fi.Name.Name)
			continue
		}
		if _, dup := given[fi.Name.Name]; dup {
			c.errorf(diag.CheckDecl, f, fi.Name.Span, "field %s is given twice", fi.Name.Name)
			continue
		}
		given[fi.Name.Name] = fi.Value
	}
	for _, fd := range t.Fields {
		v, ok := given[fd.Name]
		if !ok {
			c.errorf(diag.CheckDecl, f, lit.Span, "the constant gives no value for field %s", fd.Name)
			continue
		}
		sub := &Const{Name: k.Name + "." + fd.Name, Mod: k.Mod, Type: fd.Type, state: 2}
		c.constValue(x, f, sub, v)
		k.Fields = append(k.Fields, sub)
	}
}

// passedOnly reports a capability where a value would be kept (spec 12): a function that
// is given one says so in its parameters, and what reads them there would miss it.
func (c *checker) passedOnly(f *project.SourceFile, sp ast.Span, t types.Type, where string) {
	if isCapability(t) {
		c.errorf(diag.CheckCapability, f, sp, "a capability cannot be stored in %s", where)
	}
}

// resolveType converts a written type.
func (c *checker) resolveType(x ctx, t ast.Type) types.Type {
	viewOK := c.viewOK
	c.viewOK = false // for the types inside this one
	rt := c.resolveType1(x, t)
	c.refuseBare(x.f, t.TypeSpan(), rt)
	c.written = append(c.written, written{rt, x.f, t.TypeSpan()})
	if types.Lent(rt) && !viewOK {
		c.errorf(diag.CheckType, x.f, t.TypeSpan(), "a View can only be a parameter, read or inout; it does not outlive the call")
	}
	switch r := rt.(type) {
	case *types.Callback:
		if !x.f.IsContract {
			c.errorf(diag.CheckForeign, x.f, t.TypeSpan(), "%s is a callback type: pass a function by name where a foreign function takes one", r)
		}
	case *types.Coll:
		c.passedOnly(x.f, t.TypeSpan(), r.Elem, "a list or an array")
		c.oneOwner(x.f, t.TypeSpan(), r.Elem,
			fmt.Sprintf("a %s can only be a local, a parameter or a result", r.Elem),
			"a growable list cannot be an element; it can only be a local, a parameter or a result",
			"an owned handle cannot be an element; it can only be a local, a parameter or a result")
	case *types.Optional:
		c.passedOnly(x.f, t.TypeSpan(), r.Elem, "an optional")
		c.oneOwner(x.f, t.TypeSpan(), r.Elem,
			fmt.Sprintf("a %s cannot be optional; go gives a Task or a TaskError", r.Elem),
			"a growable list cannot be optional; an empty one costs nothing",
			"an owned handle cannot be optional; use a result with an error instead")
	}
	return rt
}

func (c *checker) resolveType1(x ctx, t ast.Type) types.Type {
	switch t := t.(type) {
	case *ast.RangeType:
		lo, ok1 := c.constInt(x, t.Lo)
		hi, ok2 := c.constInt(x, t.Hi)
		if !ok1 || !ok2 {
			return wrapOpt(types.Named("I64"), t.Optional)
		}
		if !t.Inclusive {
			hi = new(big.Int).Sub(hi, big.NewInt(1))
		}
		r := types.RangeOf(lo, hi)
		// A refused range checks the rest as I64: the code after it must
		// not reason about an empty range (a fuzz finding divided by its
		// bound) or one no C++ type holds.
		if lo.Cmp(hi) > 0 {
			c.errorf(diag.CheckRange, x.f, t.Span, "empty range %s..=%s", lo, hi)
			return wrapOpt(types.Named("I64"), t.Optional)
		}
		if !r.Fits64() {
			c.errorf(diag.CheckRange, x.f, t.Span, "range %s..=%s does not fit I64 or U64", lo, hi)
			return wrapOpt(types.Named("I64"), t.Optional)
		}
		return wrapOpt(r, t.Optional)
	case *ast.FnType:
		c.errorf(diag.CheckGeneric, x.f, t.Span, "a function is only the whole type of a parameter: it is not a value, and cannot be kept or returned")
		return invalid
	case *ast.NamedType:
		var base types.Type
		if t.Module != nil {
			o, dep := c.lookupIn(x, t.Module.Name, t.Name.Name)
			if dep == nil {
				c.noModule(x, *t.Module)
				return wrapOpt(invalid, t.Optional)
			}
			to, ok := o.(*TypeObj)
			if !ok {
				c.errorf(diag.CheckUnknown, x.f, t.Name.Span, "%s has no public type %s", t.Module.Name, t.Name.Name)
				return wrapOpt(invalid, t.Optional)
			}
			base = c.typeWith(x, t, to.T)
		} else {
			base = c.resolveNamed(x, t)
		}
		if base == nil {
			return wrapOpt(invalid, t.Optional)
		}
		if c.making == 0 {
			c.info.TypeRefs[t] = types.Origin(base)
		}
		return wrapOpt(base, t.Optional)
	}
	return invalid
}

func wrapOpt(t types.Type, opt bool) types.Type {
	if opt {
		return &types.Optional{Elem: t}
	}
	return t
}

func (c *checker) resolveNamed(x ctx, t *ast.NamedType) types.Type {
	name := t.Name.Name
	args := t.Args
	wantArgs := func(n int, form string) bool {
		if len(args) != n {
			c.errorf(diag.CheckType, x.f, t.Span, "%s is written %s", name, form)
			return false
		}
		return true
	}
	maxArg := func(a ast.TypeArg, form string) (int64, *types.Record) {
		if a.Size == nil || !a.Max {
			c.errorf(diag.CheckType, x.f, t.Span, "%s is written %s", name, form)
			return 1, nil
		}
		return c.sizeArg(x, a.Size)
	}
	typeArg := func(a ast.TypeArg, form string) types.Type {
		if a.Type == nil {
			c.errorf(diag.CheckType, x.f, t.Span, "%s is written %s", name, form)
			return invalid
		}
		return c.resolveType(x, a.Type)
	}
	switch name {
	case "Wrap":
		if !wantArgs(1, "Wrap[U8], Wrap[U16], Wrap[U32] or Wrap[U64]") {
			return nil
		}
		if n, ok := args[0].Type.(*ast.NamedType); ok && len(n.Args) == 0 {
			if w := types.WrapOf(n.Name.Name); w != nil {
				return w
			}
		}
		c.errorf(diag.CheckType, x.f, t.Span, "Wrap takes an unsigned fixed-width type: Wrap[U8], Wrap[U16], Wrap[U32] or Wrap[U64]")
		return nil
	case "Count":
		if !wantArgs(0, "Count") {
			return nil
		}
		return types.CountType()
	case "Secret":
		c.errorf(diag.CheckType, x.f, t.Span, "there is no Secret: keep a secret in Text and do not print it").Expected = "Text[max N]"
		return nil
	case "Text":
		if !wantArgs(1, "Text[max N]") {
			return nil
		}
		n, of := maxArg(args[0], "Text[max N]")
		return &types.Text{Max: n, MaxOf: of}
	case "Bytes":
		if len(args) == 0 {
			c.prog.Heap = true
			return types.GrowList(types.Named("U8"))
		}
		if !wantArgs(1, "Bytes[max N]") {
			return nil
		}
		n, of := maxArg(args[0], "Bytes[max N]")
		return &types.Coll{Kind: types.KindList, Elem: types.Named("U8"), Cap: n, CapOf: of}
	case "View":
		if !wantArgs(1, "View[T]") {
			return nil
		}
		return types.ViewOf(typeArg(args[0], "View[T]"))
	case "Stack":
		c.errorf(diag.CheckType, x.f, t.Span, "there is no Stack: a List pushes and pops at its end").Expected = "List[T, max N]"
		return nil
	case "List", "Queue":
		form := name + "[T, max N]"
		if name == "List" && len(args) == 1 && args[0].Type != nil {
			c.prog.Heap = true
			return types.GrowList(typeArg(args[0], "List[T]"))
		}
		if !wantArgs(2, form) {
			return nil
		}
		kind := map[string]types.CollKind{"List": types.KindList, "Queue": types.KindQueue}[name]
		elem := typeArg(args[0], form)
		n, of := maxArg(args[1], form)
		return &types.Coll{Kind: kind, Elem: elem, Cap: n, CapOf: of}
	case "Chan":
		return c.resolveChan(x, t)
	case "Tasks":
		return c.resolveTasks(x, t)
	case "Array":
		if !wantArgs(2, "Array[T, N]") {
			return nil
		}
		var n int64 = 1
		var of *types.Record
		size := args[1].Size
		// The parser reads a bare name there as a type; one that names a
		// constant is the length (Array[F64, POOL]).
		if nt, ok := args[1].Type.(*ast.NamedType); ok && size == nil && nt.Module == nil && len(nt.Args) == 0 && !nt.Optional {
			if _, isConst := c.lookup(x, nt.Name.Name).(*Const); isConst {
				size = &ast.Name{Ident: nt.Name}
			}
		}
		if size == nil || args[1].Max {
			c.errorf(diag.CheckType, x.f, t.Span, "Array is written Array[T, N]")
		} else {
			n, of = c.sizeArg(x, size)
		}
		return &types.Coll{Kind: types.KindArray, Elem: typeArg(args[0], "Array[T, N]"), Cap: n, CapOf: of}
	}
	o := c.lookup(x, name)
	to, ok := o.(*TypeObj)
	if !ok {
		c.errorf(diag.CheckUnknown, x.f, t.Name.Span, "unknown type %s", name)
		return nil
	}
	return c.typeWith(x, t, to.T)
}

// once reports a field, column or variant whose name its declaration
// already gave: the emitted struct or enum could not hold both.
func (c *checker) once(f *project.SourceFile, name ast.Ident, seen map[string]bool, what string) {
	if seen[name.Name] {
		c.errorf(diag.CheckDecl, f, name.Span, "%s %s is declared twice", what, name.Name)
	}
	seen[name.Name] = true
}

func (c *checker) resolveFields(m *Mod) {
	for _, f := range m.Files {
		x := ctx{m: m, f: f}
		for _, it := range f.AST.Items {
			switch d := it.(type) {
			case *ast.TypeDecl, *ast.EnumDecl:
				to, ok := m.Scope[d.ItemName().Name].(*TypeObj)
				if !ok {
					continue
				}
				if g := c.typeGens[to.T]; g != nil {
					c.checkGenericType(g)
					continue
				}
				switch t := to.T.(type) {
				case *types.Record:
					if t.Fields == nil {
						c.fillType(x, d, t)
					}
				case *types.Enum:
					if t.Variants == nil {
						c.fillType(x, d, t)
					}
				}
			case *ast.CallbackDecl:
				if to, ok := m.Scope[d.Name.Name].(*TypeObj); ok {
					if cb, ok := to.T.(*types.Callback); ok && cb.Result == nil {
						c.resolveCallback(x, d, cb)
					}
				}
			case *ast.TableDecl:
				to, ok := m.Scope[d.Name.Name].(*TableObj)
				if !ok || to.Decl != d {
					continue
				}
				to.T.Cap = c.constSize(x, d.Capacity)
				to.T.Row.Fields = []types.Field{}
				seen := map[string]bool{}
				for _, fd := range d.Columns {
					c.once(f, fd.Name, seen, "column")
					ft := c.resolveType(x, fd.Type)
					c.passedOnly(f, fd.Name.Span, ft, "a table")
					to.T.Row.Fields = append(to.T.Row.Fields, types.Field{Name: fd.Name.Name, Type: ft})
				}
			case *ast.StateDecl:
				so, ok := m.Scope[d.Name.Name].(*StateObj)
				if !ok || so.Decl != d {
					continue
				}
				so.Type = c.resolveType(x, d.Type)
				if _, ok := so.Type.(*types.Record); !ok && !so.IsChan() && so.Type != invalid {
					c.errorf(diag.CheckDecl, f, d.Type.TypeSpan(), "a state is a record or a channel; %s is neither", so.Type)
				}
			}
		}
	}
}

// fillType resolves the fields of the record, or the variants of the enum, t
// as d declares them.
func (c *checker) fillType(x ctx, d ast.Item, t types.Type) {
	f, seen := x.f, map[string]bool{}
	switch d := d.(type) {
	case *ast.TypeDecl:
		r := t.(*types.Record)
		r.Fields = []types.Field{}
		for _, fd := range d.Fields {
			c.once(f, fd.Name, seen, "field")
			ft := c.resolveType(x, fd.Type)
			c.passedOnly(f, fd.Name.Span, ft, "a record")
			r.Fields = append(r.Fields, types.Field{Name: fd.Name.Name, Type: ft, CName: DecodeText(fd.CName)})
		}
	case *ast.EnumDecl:
		e := t.(*types.Enum)
		e.Variants = []types.Variant{}
		for _, v := range d.Variants {
			c.once(f, v.Name, seen, "variant")
			var payload []types.Type
			for _, pt := range v.Payload {
				payload = append(payload, c.resolveType(x, pt))
				c.passedOnly(f, pt.TypeSpan(), payload[len(payload)-1], "a variant")
			}
			tv := types.Variant{Name: v.Name.Name, Payload: payload}
			if v.Code != nil {
				if !f.IsContract {
					c.errorf(diag.CheckDecl, f, v.Name.Span, "a variant has a code only in a contract")
				} else if k, ok := c.constInt(x, v.Code); ok {
					tv.Code = k
				}
			}
			e.Variants = append(e.Variants, tv)
		}
	}
}

// checkRecursiveTypes rejects a record or an enum that contains itself by
// value: C++ cannot lay it out. Types made of a generic one are looked at
// only when nothing else is wrong, since it is mostly the generic type, or
// what they were made with, that contains itself.
func (c *checker) checkRecursiveTypes(live []*Mod) {
	for _, m := range live {
		c.recursiveTypes(m, m.declared())
	}
	if !c.selfContained {
		for _, m := range live {
			c.recursiveTypes(m, m.Types)
		}
	}
}

func (c *checker) recursiveTypes(m *Mod, all []types.Type) {
	said := map[string]bool{}
	for _, t := range all {
		var name string
		switch r := t.(type) {
		case *types.Record:
			name = r.Name
		case *types.Enum:
			name = r.Name
		default:
			continue
		}
		if said[name] || !slices.ContainsFunc(types.Parts(t), func(p types.Type) bool { return types.Holds(p, func(u types.Type) bool { return u == t }) }) {
			continue
		}
		said[name] = true
		c.selfContained = true
		if f, it := m.declaration(name); it != nil {
			c.errorf(diag.CheckDecl, f, it.ItemName().Span, "type %s contains itself", name)
		}
	}
}
