// Generic types (spec 7.5): `type Pair[A, B] { first: A  second: B }`. The
// declaration is checked once with each parameter a record nothing is known
// of. `Pair[U8, Bool]` is then a type of its own, made the first time it is
// written, whose fields are those of the declaration with the parameters
// bound; past that it is a record or an enum like any other.

package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// TypeGen is a generic type.
type TypeGen struct {
	T      types.Type // the record or enum as declared, of its own parameters
	Mod    *Mod
	File   *project.SourceFile
	Decl   ast.Item
	Names  []ast.TypeParam
	Params []*types.Record
	bound  map[string]Object
	made   map[string]types.Type // nil for one that has errors
	looked bool                  // the declaration is checked, or being checked
	broken bool                  // it has errors: nothing is made of it
}

// madeOf is a type parameter given a type before the fields of every record
// were known.
type madeOf struct {
	x    ctx
	span ast.Span
	g    *TypeGen
	i    int
	t    types.Type
}

// declared are the types m declares, the generic ones included, without those
// made of them.
func (m *Mod) declared() []types.Type {
	var out []types.Type
	for _, t := range m.Types {
		if types.Origin(t) == t {
			out = append(out, t)
		}
	}
	for _, g := range m.typeGens {
		out = append(out, g.T)
	}
	return out
}

func (c *checker) declareGeneric(m *Mod, f *project.SourceFile, d ast.Item, names []ast.TypeParam, t types.Type) {
	g := &TypeGen{T: t, Mod: m, File: f, Decl: d, Names: names, bound: map[string]Object{}, made: map[string]types.Type{}}
	if c.typeGens == nil {
		c.typeGens = map[types.Type]*TypeGen{}
	}
	c.typeGens[t] = g
	m.typeGens = append(m.typeGens, g)
}

// checkGenericType checks the declaration of g for every type at once.
func (c *checker) checkGenericType(g *TypeGen) {
	if g.looked {
		return
	}
	g.looked = true
	making := c.making
	c.making = 0 // its errors are its own, not those of a type that uses it
	defer func() { c.making = making }()
	mark := len(c.diags.Items)
	x := ctx{m: g.Mod, f: g.File}
	at := g.Names[0].Span
	if e, ok := g.T.(*types.Enum); ok && e.IsError {
		c.errorf(diag.CheckGeneric, g.File, at, "an error is not generic: every caller handles the same one")
	}
	if g.File.IsContract {
		c.errorf(diag.CheckGeneric, g.File, at, "a type of a contract is not generic: it states what one C type is")
	}
	g.Params = c.typeParams(x, g.Names, g.bound)
	m := types.MadeOf(g.T)
	for _, p := range g.Params {
		m.Args = append(m.Args, asItself(p))
	}
	x.bound = g.bound
	c.fillType(x, g.Decl, g.T)
	if len(c.diags.Items) == mark {
		for i, p := range g.Params {
			if !slices.ContainsFunc(heldBy(g.T), func(t types.Type) bool { return mentions(t, p) }) && (p.Sample == 0 || !namesIt(g.Decl, p.Name)) {
				c.errorf(diag.CheckGeneric, g.File, g.Names[i].Span, "nothing in %s holds a %s", g.Decl.ItemName().Name, p.Name)
			}
		}
	}
	g.broken = g.broken || len(c.diags.Items) > mark
}

// namesIt reports whether d has name in an expression, as in Int in 0..N.
func namesIt(d ast.Item, name string) bool {
	yes := false
	ast.Walk(d, func(x any) {
		if n, ok := x.(*ast.Name); ok && n.Name == name {
			yes = true
		}
	})
	return yes
}

// heldBy are the types of the fields or of the values of the variants of t.
func heldBy(t types.Type) []types.Type {
	var out []types.Type
	switch t := t.(type) {
	case *types.Record:
		for _, f := range t.Fields {
			out = append(out, f.Type)
		}
	case *types.Enum:
		for _, v := range t.Variants {
			out = append(out, v.Payload...)
		}
	}
	return out
}

// typeWith is the declared type t as n writes it, with its arguments. It is
// nil when it reported why there is none.
func (c *checker) typeWith(x ctx, n *ast.NamedType, t types.Type) types.Type {
	g := c.typeGens[t]
	if g == nil {
		if len(n.Args) > 0 {
			c.errorf(diag.CheckType, x.f, n.Span, "%s takes no arguments", n.Name.Name)
		}
		return t
	}
	c.info.TypeRefs[n] = t
	var names []string
	for _, id := range g.Names {
		if id.Max {
			names = append(names, "max "+id.Name)
		} else {
			names = append(names, id.Name)
		}
	}
	form := n.Name.Name + "[" + strings.Join(names, ", ") + "]"
	if len(n.Args) != len(g.Names) {
		c.errorf(diag.CheckType, x.f, n.Span, "%s is written %s", n.Name.Name, form)
		return nil
	}
	var with []types.Type
	for i, a := range n.Args {
		if g.Names[i].Max && a.Max {
			k, of := c.sizeArg(x, a.Size)
			with = append(with, &types.Size{N: k, Of: of})
			continue
		}
		if a.Type == nil || g.Names[i].Max {
			c.errorf(diag.CheckType, x.f, n.Span, "%s is written %s", n.Name.Name, form)
			return nil
		}
		with = append(with, c.resolveType(x, a.Type))
	}
	return c.makeType(x, n.Span, g, with)
}

// makeType gives g with its parameters being with, making it the first time
// it is asked for, or nil when it cannot be.
func (c *checker) makeType(x ctx, span ast.Span, g *TypeGen, with []types.Type) types.Type {
	c.checkGenericType(g)
	own, open := true, false
	var key []string
	for i, t := range with {
		if t == nil || t == types.Type(invalid) {
			return nil
		}
		if !c.canStandFor(x, span, g, i, t) {
			return nil
		}
		if !c.fieldsResolved {
			c.madeEarly = append(c.madeEarly, madeOf{x, span, g, i, t})
		}
		own = own && isItself(t, g.Params[i])
		open = open || isOpen(t)
		key = append(key, typeKey(t))
	}
	if g.broken {
		return nil
	}
	if own {
		return g.T // in its own declaration
	}
	k := strings.Join(key, ", ")
	if t, ok := g.made[k]; ok {
		return t
	}
	c.insts++
	made := types.Made{Of: g.T, Args: with, Inst: c.insts}
	var t types.Type
	switch o := g.T.(type) {
	case *types.Record:
		t = &types.Record{Module: o.Module, Name: o.Name, Made: made}
	case *types.Enum:
		t = &types.Enum{Module: o.Module, Name: o.Name, Made: made}
	}
	if c.making >= maxNesting {
		c.errorf(diag.CheckGeneric, x.f, span, "each holds one of a larger type, without end")
		return nil
	}
	g.made[k] = t
	in := ctx{m: g.Mod, f: g.File, bound: map[string]Object{}}
	for i, id := range g.Names {
		in.bound[id.Name] = binding(g.Params[i], with[i])
	}
	mark := len(c.diags.Items)
	c.making++
	c.fillType(in, g.Decl, t)
	c.making--
	if len(c.diags.Items) > mark {
		first := c.diags.Items[mark]
		c.diags.Items = c.diags.Items[:mark]
		g.made[k] = nil
		if c.making > 0 {
			c.diags.Items = append(c.diags.Items, first)
		} else {
			c.errorf(diag.CheckGeneric, x.f, span, "there is no %s: %s", t, first.Message)
		}
		return nil
	}
	if !open {
		g.Mod.Types = append(g.Mod.Types, t)
	}
	return t
}

// canStandFor reports whether parameter i of g can be t.
func (c *checker) canStandFor(x ctx, span ast.Span, g *TypeGen, i int, t types.Type) bool {
	why := standsFor(g.Params[i], t)
	if why == "" {
		return true
	}
	c.errorf(diag.CheckGeneric, x.f, span, "%s of %s cannot be %s: %s", g.Names[i].Name, g.Decl.ItemName().Name, t, why)
	return false
}

// checkMadeOf looks again at what was given to type parameters before every
// record had its fields, which may hold what has one owner.
func (c *checker) checkMadeOf() {
	said := map[ast.Span]bool{}
	for _, m := range c.madeEarly {
		if !said[m.span] && !c.canStandFor(m.x, m.span, m.g, m.i, m.t) {
			said[m.span] = true
		}
	}
	c.madeEarly = nil
}

// isOpen reports whether t has a type parameter in it.
func isOpen(t types.Type) bool {
	yes := false
	eachParam(t, func(*types.Record) { yes = true })
	return yes
}

// typeKey is the same for two types when they are one type. The name of a
// type is not: it leaves out most of the path of its module, and U8 is also
// Int in 0..=255.
func typeKey(t types.Type) string {
	if r := capParam(t); r != nil {
		if _, ok := t.(*types.Enum); ok {
			return fmt.Sprintf("%p", r)
		}
		switch o := t.(type) {
		case *types.Coll:
			c := *o
			c.CapOf = nil
			t = &c
		case *types.Text:
			t = &types.Text{Max: o.Max}
		case *types.Chan:
			t = &types.Chan{Elem: o.Elem, Cap: o.Cap}
		case *types.Size:
			t = &types.Size{N: o.N}
		}
		return fmt.Sprintf("%p:%s", r, typeKey(t))
	}
	switch t := t.(type) {
	case *types.Int:
		return fmt.Sprintf("%d:%s..%s", t.Mode, t.Lo, t.Hi)
	case *types.Coll:
		return fmt.Sprintf("%d:%d:%t:%t:%t[%s]", t.Kind, t.Cap, t.Grow, t.Lent, t.Edit, typeKey(t.Elem))
	case *types.Optional:
		return typeKey(t.Elem) + "?"
	case *types.Chan:
		return fmt.Sprintf("Chan:%d[%s]", t.Cap, typeKey(t.Elem))
	case *types.Record, *types.Enum, *types.RowId, *types.Owned:
		return fmt.Sprintf("%p", t)
	}
	return t.String()
}

// ---------------------------------------------------------------- values

// literalOf finds the type of the literal x of the generic record g: the one
// expected here, or the one its fields say.
func (fc *fnCtx) literalOf(x *ast.RecordLit, g *TypeGen, want types.Type) *types.Record {
	var held []types.Type
	var given []ast.Expr
	for i := range x.Fields {
		fi := &x.Fields[i]
		if fi.Value == nil {
			fi.Value = &ast.Name{Ident: fi.Name}
		}
		if ft, ok := g.T.(*types.Record).Field(fi.Name.Name); ok {
			held, given = append(held, ft), append(given, fi.Value)
		}
	}
	var missing []string
	for _, f := range g.T.(*types.Record).Fields {
		if !slices.ContainsFunc(x.Fields, func(fi ast.FieldInit) bool { return fi.Name.Name == f.Name }) {
			missing = append(missing, f.Name)
		}
	}
	if len(missing) > 0 {
		fc.checkArgs(given)
		fc.errorf(diag.CheckType, x.Span, "missing fields: %s", strings.Join(missing, ", "))
		return nil
	}
	r, _ := fc.madeFor(g, want, held, given, x.Type.ExprSpan()).(*types.Record)
	return r
}

// settle gives the variant vo of the enum the value is of, when vo names one
// of a generic enum: the enum expected here, or the one its values say. It is
// nil when it reported that nothing says it.
func (fc *fnCtx) settle(vo *VariantObj, want types.Type, args []ast.Arg, span ast.Span) *VariantObj {
	g := fc.c.typeGens[vo.Enum]
	if g == nil {
		return vo
	}
	payload := vo.Enum.Variants[vo.Index].Payload
	var given []ast.Expr
	for _, a := range args {
		given = append(given, a.Value)
	}
	n := min(len(payload), len(given))
	en, ok := fc.madeFor(g, want, payload[:n], given[:n], span).(*types.Enum)
	if !ok {
		return nil
	}
	return &VariantObj{Enum: en, Index: vo.Index}
}

// madeFor finds which type made of g a value is, that is given for want and
// holds given, declared as held.
func (fc *fnCtx) madeFor(g *TypeGen, want types.Type, held []types.Type, given []ast.Expr, span ast.Span) types.Type {
	if o, ok := want.(*types.Optional); ok {
		want = o.Elem
	}
	if want != nil && types.Origin(want) == g.T {
		return want
	}
	if g.broken {
		fc.checkArgs(given)
		return nil
	}
	found := map[*types.Record]types.Type{}
	for i, h := range held {
		if unknown(h, found) {
			learn(h, fc.typeOf(given[i], ast.ModeLet), found)
		}
	}
	var with []types.Type
	for _, p := range g.Params {
		if found[p] == nil {
			mark := len(fc.c.diags.Items)
			fc.checkArgs(given)
			if len(fc.c.diags.Items) == mark {
				fc.errorf(diag.CheckGeneric, span, "nothing here says what %s of %s is", p.Name, g.Decl.ItemName().Name).Expected = "a declared type"
			}
			return nil
		}
		with = append(with, found[p])
	}
	return fc.c.makeType(fc.x, span, g, with)
}
