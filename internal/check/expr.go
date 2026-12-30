package check

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// invalid is the type of an expression that already produced an error. It
// converts to anything silently, so one mistake gives one diagnostic.
var invalid = &types.Capability{Name: "<invalid>"}

func bad() val { return val{t: invalid} }

// expr checks e, giving it the expected type want when that guides its
// meaning (literals, variants, none, env.parse...). The result is not yet
// converted to want; see value.
func (fc *fnCtx) expr(e ast.Expr, want types.Type) val {
	var v val
	fc.inOrder(readTogether(e), func() { v = fc.expr0(e, want) })
	fc.ran(e)
	if v.t == nil {
		v.t = invalid
	}
	fc.c.info.Types[e] = v.t
	fc.c.refuseBare(fc.x.f, e.ExprSpan(), v.t)
	switch e.(type) {
	case *ast.ArrayLit:
		ct, ok := v.t.(*types.Coll)
		fc.temporary(v.t, ok && (ct.Kind == types.KindList))
	case *ast.Call, *ast.Slice, *ast.RecordLit, *ast.IfExpr, *ast.MatchExpr, *ast.BlockExpr, *ast.Handled:
		fc.temporary(v.t, false)
	}
	return v
}

// value checks e as a value of type want (nil when unconstrained).
func (fc *fnCtx) value(e ast.Expr, want types.Type) val {
	var v val
	if types.Lent(want) {
		v = fc.lent(e, want.(*types.Coll))
	} else {
		v = fc.expr(e, want)
	}
	if r, ok := v.t.(*types.Result); ok {
		fc.errorf(diag.CheckUnhandled, e.ExprSpan(), "%s can fail and must be handled here", exprString(e)).Expected = "?, else fail ... or else |e| ... after a " + r.String()
		return bad()
	}
	return fc.convert(e, v, want)
}

func (fc *fnCtx) expr0(e ast.Expr, want types.Type) val {
	switch x := e.(type) {
	case *ast.IntLit:
		n, ok := ParseInt(x.Text)
		if !ok {
			fc.errorf(diag.CheckLiteral, x.Span, "malformed integer literal")
			return bad()
		}
		if isFloat(want) {
			return val{t: want, smt: fpLit(x, want)}
		}
		return val{t: types.RangeOf(n, n), smt: smtInt(n), untyped: true}
	case *ast.FloatLit:
		if isFloat(want) {
			return val{t: want, smt: fpLit(x, want)}
		}
		return val{t: types.F64, smt: fpLit(x, types.F64)}
	case *ast.TextLit:
		s := DecodeText(x.Text)
		return val{t: &types.Text{Max: int64(len(s))}, len: fmt.Sprint(len(s))}
	case *ast.BoolLit:
		return val{t: types.Bool, smt: fmt.Sprint(x.Value)}
	case *ast.NoneLit:
		if o, ok := want.(*types.Optional); ok {
			return val{t: o, some: "false"}
		}
		return val{t: types.None, some: "false"}
	case *ast.ResultRef:
		fc.errorf(diag.CheckType, x.Span, "result is only available in an ensures clause")
		return bad()
	case *ast.OldExpr:
		fc.errorf(diag.CheckType, x.Span, "old() is only available in an ensures clause")
		return bad()
	case *ast.ColumnRef:
		return fc.column(x)
	case *ast.Name:
		return fc.name(x, want)
	case *ast.Paren:
		return fc.expr(x.X, want)
	case *ast.SomeExpr:
		var inner types.Type
		if o, ok := want.(*types.Optional); ok {
			inner = o.Elem
		}
		v := fc.value(x.X, inner)
		if v.t == invalid {
			return v
		}
		fc.c.passedOnly(fc.x.f, x.Span, v.t, "an optional")
		r := v.content(&types.Optional{Elem: v.t})
		r.some = "true"
		return r
	case *ast.Unary:
		return fc.unary(x, want)
	case *ast.Binary:
		return fc.binary(x, want)
	case *ast.Member:
		return fc.member(x, want)
	case *ast.Call:
		return fc.call(x, want)
	case *ast.Index:
		return fc.index(x)
	case *ast.Slice:
		return fc.slice(x)
	case *ast.RecordLit:
		return fc.recordLit(x, want)
	case *ast.ArrayLit:
		return fc.arrayLit(x, want)
	case *ast.TupleLit:
		fc.errorf(diag.CheckType, x.Span, "tuples are only used in Env.of")
		return bad()
	case *ast.RangeExpr:
		fc.errorf(diag.CheckType, x.Span, "a range is only used in a for loop")
		return bad()
	case *ast.IfExpr:
		v, _ := fc.ifExpr(x, want, false)
		return v
	case *ast.MatchExpr:
		v, _ := fc.matchExpr(x, want, false)
		return v
	case *ast.BlockExpr:
		v, _ := fc.blockValue(x.Block, want, false)
		return v
	case *ast.LeaveExpr:
		fc.stmt(x.Stmt)
		return val{t: types.Never}
	case *ast.FnLit:
		fc.errorf(diag.CheckGeneric, x.Span, "a function is written only where one is passed: it is not a value")
		return bad()
	case *ast.Handled:
		v, _ := fc.handled(x, want, false)
		return v
	case *ast.GoExpr:
		return fc.goExpr(x)
	}
	fc.errorf(diag.CheckUnsupported, e.ExprSpan(), "expression not supported yet")
	return bad()
}

// ---------------------------------------------------------------- names

func (fc *fnCtx) name(x *ast.Name, want types.Type) val {
	if v := fc.scope.find(x.Name); v != nil {
		fc.c.info.Refs[x] = v
		if fc.st.uninit[v] {
			fc.errorf(diag.CheckUninit, x.Span, "%s is used before it is initialised", x.Name)
		}
		if fc.st.moved[v] {
			switch {
			case holdsGrow(v.Type):
				fc.errorf(diag.CheckMoved, x.Span, "%s was moved; a growable list has one owner", x.Name)
			case holdsOwned(v.Type):
				fc.errorf(diag.CheckMoved, x.Span, "%s was moved; an owned handle has one owner and cannot be copied", x.Name)
			default:
				fc.errorf(diag.CheckMoved, x.Span, "%s was moved; use copy(...) where it was moved to keep using it", x.Name).Expected = "copy(" + x.Name + ")"
			}
		}
		if _, ok := v.Type.(*types.View); ok {
			fc.useView(v, x.Span.End)
		}
		return fc.varVal(v)
	}
	if so := fc.stateRef(x); so != nil {
		fc.access(so, false, x.Span, "reading "+so.Name)
		if so.Type == nil {
			return bad()
		}
		// What is known of a state lasts until a function that may write
		// it is called (callEffects) or a loop that may change it begins.
		v := fc.varVal(fc.stateVar(so))
		v.declared = true
		return v
	}
	if to := fc.tableRef(x); to != nil {
		fc.errorf(diag.CheckType, x.Span, "table %s is not a value; use one of its operations", x.Name)
		return bad()
	}
	// A variant of the expected enum wins over a type of the same name
	// (the built-in error Full has a variant Full).
	if en, ok := want.(*types.Enum); ok {
		if i, ok := en.Variant(x.Name); ok {
			return fc.variantValue(x, &VariantObj{Enum: en, Index: i}, x.Span)
		}
	}
	switch o := fc.c.lookup(fc.x, x.Name).(type) {
	case *Const:
		fc.c.info.Refs[x] = o
		return fc.constVal(o)
	case *Func:
		fc.errorf(diag.CheckType, x.Span, "%s is a function; call it", x.Name)
		return bad()
	case *TypeObj, *Builtin:
		fc.errorf(diag.CheckType, x.Span, "%s is not a value", x.Name)
		return bad()
	}
	if vo := fc.findVariant(x.Name, want); vo != nil {
		if vo = fc.settle(vo, want, nil, x.Span); vo == nil {
			return bad()
		}
		return fc.variantValue(x, vo, x.Span)
	}
	fc.errorf(diag.CheckUnknown, x.Span, "unknown name %s", x.Name).Expected = useFor(x.Name)
	return bad()
}

func (fc *fnCtx) constVal(k *Const) val {
	v := val{t: k.Type, declared: true}
	switch t := k.Type.(type) {
	case *types.Int:
		if k.Int != nil {
			v.smt = smtInt(k.Int)
		}
	case types.Basic:
		if t == types.Bool {
			v.smt = fmt.Sprint(k.Bool)
		}
		// A float constant is a literal: the solver knows its value.
		if t == types.F32 || t == types.F64 {
			if f, err := strconv.ParseFloat(k.Float, 64); err == nil {
				v.smt = fpBits(f, t)
			}
		}
	case *types.Text:
		v.len = fmt.Sprint(len(k.Text))
	case *types.Record:
		v.fields = map[string]val{}
		for _, fk := range k.Fields {
			name := fk.Name[strings.LastIndex(fk.Name, ".")+1:]
			v.fields[name] = fc.constVal(fk)
		}
	case *types.Coll:
		// The solver knows the elements by their type alone, but that every
		// reading of one constant gives the same ones.
		return fc.symVal("const "+k.Mod.Name+"."+k.Name, t)
	}
	return v
}

func (fc *fnCtx) variantValue(e ast.Expr, vo *VariantObj, sp ast.Span) val {
	fc.c.info.Refs[e] = vo
	if len(vo.Enum.Variants[vo.Index].Payload) > 0 {
		fc.errorf(diag.CheckArgs, sp, "%s takes %d values", vo.Enum.Variants[vo.Index].Name, len(vo.Enum.Variants[vo.Index].Payload))
		return bad()
	}
	return val{t: vo.Enum}
}

// findVariant resolves an unqualified variant name: first in the expected
// enum, then as the only variant of that name among the enums visible here.
func (fc *fnCtx) findVariant(name string, want types.Type) *VariantObj {
	if o, ok := want.(*types.Optional); ok {
		want = o.Elem
	}
	if en, ok := want.(*types.Enum); ok {
		if i, ok := en.Variant(name); ok {
			return &VariantObj{Enum: en, Index: i}
		}
	}
	var found []*VariantObj
	consider := func(t types.Type) {
		if en, ok := t.(*types.Enum); ok {
			if i, ok := en.Variant(name); ok {
				found = append(found, &VariantObj{Enum: en, Index: i})
			}
		}
	}
	for _, t := range fc.x.m.Types {
		if types.Origin(t) == t {
			consider(t)
		}
	}
	for _, g := range fc.x.m.typeGens {
		consider(g.T)
	}
	if len(found) == 1 {
		return found[0]
	}
	if len(found) == 0 {
		for _, en := range BuiltinEnums {
			consider(en)
		}
		if len(found) == 1 {
			return found[0]
		}
	}
	return nil
}

// ---------------------------------------------------------------- members

var systemFields = map[string]*types.Capability{
	"env": EnvCap, "args": ArgsCap, "clock": ClockCap, "net": NetCap, "fs": FsCap,
	"stdout": OutCap, "stderr": OutCap,
}

// qualified resolves mod.name and Type.Variant. It returns nil when X is a
// value.
func (fc *fnCtx) qualified(x *ast.Member) Object {
	n, ok := x.X.(*ast.Name)
	if !ok || fc.scope.find(n.Name) != nil {
		return nil
	}
	if _, isImport := fc.x.m.Imports[fc.x.f][n.Name]; isImport {
		o, dep := fc.c.lookupIn(fc.x, n.Name, x.Name.Name)
		if o == nil {
			fc.errorf(diag.CheckUnknown, x.Name.Span, "%s has no public item %s", dep.Name, x.Name.Name)
			return &Builtin{Name: "<error>"}
		}
		return o
	}
	if to, ok := fc.c.lookup(fc.x, n.Name).(*TypeObj); ok {
		if en, ok := to.T.(*types.Enum); ok {
			if i, ok := en.Variant(x.Name.Name); ok {
				return &VariantObj{Enum: en, Index: i}
			}
			fc.errorf(diag.CheckUnknown, x.Name.Span, "%s has no variant %s", en, x.Name.Name)
			return &Builtin{Name: "<error>"}
		}
		return &Builtin{Name: n.Name + "." + x.Name.Name}
	}
	return nil
}

func (fc *fnCtx) member(x *ast.Member, want types.Type) val {
	if o := fc.qualified(x); o != nil {
		switch o := o.(type) {
		case *Const:
			fc.c.info.Refs[x] = o
			return fc.constVal(o)
		case *VariantObj:
			if o = fc.settle(o, want, nil, x.Span); o == nil {
				return bad()
			}
			return fc.variantValue(x, o, x.Span)
		case *Builtin:
			if o.Name != "<error>" {
				fc.errorf(diag.CheckType, x.Span, "%s is not a value", o.Name)
			}
			return bad()
		}
		fc.errorf(diag.CheckType, x.Span, "%s is not a value", exprString(x))
		return bad()
	}
	if to := fc.tableRef(x.X); to != nil {
		return fc.tableMember(x, to)
	}
	base := fc.expr(x.X, nil)
	name := x.Name.Name
	if base.t == invalid {
		return bad()
	}
	switch bt := base.t.(type) {
	case *types.Result:
		fc.errorf(diag.CheckUnhandled, x.X.ExprSpan(), "%s can fail and must be handled before .%s", exprString(x.X), name)
		return bad()
	case *types.Optional:
		fc.errorf(diag.CheckUnhandled, x.X.ExprSpan(), "%s is optional and must be handled before .%s", exprString(x.X), name)
		return bad()
	case *types.Capability:
		if bt == SystemCap {
			if cp, ok := systemFields[name]; ok {
				return val{t: cp, root: base.root}
			}
		}
	case *types.View:
		if ft, ok := bt.Table.Row.Field(name); ok {
			if base.path != "" {
				v := fc.symVal(base.path+"/"+name, ft)
				v.root = base.root
				return v
			}
			v := fc.freshVal(ft)
			v.declared = true
			return v
		}
	case *types.Record:
		if ft, ok := bt.Field(name); ok {
			return fc.field(base, name, ft)
		}
	case *types.Coll:
		switch name {
		case "len":
			return val{t: lenType(bt.Kind, bt.Cap), smt: base.len, declared: true}
		case "cap":
			if bt.Grow {
				fc.errorf(diag.CheckType, x.Span, "a growable list has no cap")
				return bad()
			}
			return val{t: types.NewInt(bt.Cap, bt.Cap), smt: fmt.Sprint(bt.Cap)}
		}
	case *types.Text:
		switch name {
		case "len":
			return val{t: types.NewInt(0, bt.Max), smt: base.len, declared: true}
		case "cap":
			return val{t: types.NewInt(bt.Max, bt.Max), smt: fmt.Sprint(bt.Max)}
		}
	}
	fc.errorf(diag.CheckUnknown, x.Name.Span, "%s has no member %s", base.t, name)
	return bad()
}

// ---------------------------------------------------------------- literals

func (fc *fnCtx) recordLit(x *ast.RecordLit, want types.Type) val {
	var rt *types.Record
	switch t := x.Type.(type) {
	case *ast.Name:
		if to, ok := fc.c.lookup(fc.x, t.Name).(*TypeObj); ok {
			rt, _ = to.T.(*types.Record)
		}
	case *ast.Member:
		if n, ok := t.X.(*ast.Name); ok {
			if o, _ := fc.c.lookupIn(fc.x, n.Name, t.Name.Name); o != nil {
				if to, ok := o.(*TypeObj); ok {
					rt, _ = to.T.(*types.Record)
				}
			}
		}
	}
	if rt == nil {
		fc.errorf(diag.CheckUnknown, x.Type.ExprSpan(), "%s is not a record type", exprString(x.Type))
		return bad()
	}
	if rt.Param {
		fc.errorf(diag.CheckGeneric, x.Type.ExprSpan(), "%s may be any type, so no value of it can be built here", rt)
		return bad()
	}
	if g := fc.c.typeGens[rt]; g != nil {
		if rt = fc.literalOf(x, g, want); rt == nil {
			return bad()
		}
	}
	fc.c.info.Records[x] = rt
	given := map[string]bool{}
	fields := map[string]val{}
	for i := range x.Fields {
		fi := &x.Fields[i]
		ft, ok := rt.Field(fi.Name.Name)
		if !ok {
			fc.errorf(diag.CheckUnknown, fi.Name.Span, "%s has no field %s", rt, fi.Name.Name)
			continue
		}
		if given[fi.Name.Name] {
			fc.errorf(diag.CheckType, fi.Name.Span, "field %s is given twice", fi.Name.Name)
		}
		given[fi.Name.Name] = true
		if fi.Value == nil {
			// shorthand: a variable of the same name
			fi.Value = &ast.Name{Ident: fi.Name}
		}
		fields[fi.Name.Name] = fc.value(fi.Value, ft)
		fc.moveFrom(fi.Value)
	}
	var missing []string
	for _, f := range rt.Fields {
		if !given[f.Name] {
			missing = append(missing, f.Name)
		}
	}
	if len(missing) > 0 {
		fc.errorf(diag.CheckType, x.Span, "missing fields: %s", strings.Join(missing, ", "))
	}
	return val{t: rt, fields: fields}
}
