// Expressions, patterns, conversions and error handling.

package emit

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// into evaluates e and stores its value in target, converted to t. With no
// target, e is evaluated for its effects.
func (f *fnEm) into(e ast.Expr, target string, t types.Type) {
	switch x := e.(type) {
	case *ast.BlockExpr:
		f.openBlock()
		f.blockInto(x.Block, target, t)
		f.close()
		return
	case *ast.LeaveExpr:
		f.stmt(x.Stmt)
		return
	case *ast.IfExpr:
		f.ifExpr(x, target, t)
		return
	case *ast.MatchExpr:
		f.matchExpr(x, target, t)
		return
	}
	s := f.expr(e)
	et := f.info.Types[e]
	if target == "" || isNever(et) || isUnit(et) {
		if s != "" {
			f.line("(void)(%s);", s)
		}
		return
	}
	f.assign(target, f.conv(s, et, t, f.info.Checked[e]))
}

// blockInto emits a block's statements; its last expression statement is
// the block's value.
func (f *fnEm) blockInto(b *ast.Block, target string, t types.Type) {
	for i, s := range b.Stmts {
		if es, ok := s.(*ast.ExprStmt); ok && i == len(b.Stmts)-1 && target != "" {
			f.into(es.X, target, t)
			continue
		}
		f.stmt(s)
	}
}

func (f *fnEm) ifExpr(x *ast.IfExpr, target string, t types.Type) {
	binds := f.cond(x.Cond, f.openIf)
	binds()
	f.blockInto(x.Then, target, t)
	if x.Else == nil {
		f.close()
		return
	}
	f.orElse("")
	switch el := any(x.Else).(type) {
	case *ast.BlockExpr:
		f.blockInto(el.Block, target, t)
	case *ast.IfExpr:
		f.ifExpr(el, target, t)
	default:
		f.into(x.Else, target, t)
	}
	f.close()
}

func (f *fnEm) matchExpr(x *ast.MatchExpr, target string, t types.Type) {
	s, st := f.subject(x.X), f.info.Types[x.X]
	for i, a := range x.Arms {
		test, binds := f.pat(a.Pat, s, st)
		if i == 0 {
			f.openIf(unparen(test))
		} else {
			f.orElse(unparen(test))
		}
		binds()
		f.into(a.Body, target, t)
	}
	f.orElse("")
	f.line("bz::trap(\"no match arm\");")
	f.close()
}

// pat returns the C++ test of pattern p against subject s of type t, and
// a function declaring its bindings.
func (f *fnEm) pat(p ast.Pattern, s string, t types.Type) (string, func()) {
	none := func() {}
	switch x := p.(type) {
	case *ast.WildcardPat:
		return "true", none
	case *ast.BindPat:
		return "true", func() {
			v := f.info.Defs[&x.Name]
			if isOwned(v.Type) && !strings.HasPrefix(s, "std::move(") { // lent: there is no copy
				f.decl("const "+ctype(v.Type)+"& ", v.Type, ctype(v.Type), f.name(v), s, refPlace)
				return
			}
			ref := refNone
			if _, isView := v.Type.(*types.View); isView {
				ref = refPlace
			}
			f.decl(ctype(v.Type)+" ", v.Type, ctype(v.Type), f.name(v), f.conv(s, t, v.Type, false), ref)
		}
	case *ast.LitPat:
		l := f.expr(x.Lit)
		if _, ok := t.(*types.Int); ok {
			return fmt.Sprintf("(bz::I(%s) == bz::I(%s))", s, l), none
		}
		return fmt.Sprintf("(%s == %s)", s, l), none
	case *ast.RangePat:
		var parts []string
		if x.Lo != nil {
			parts = append(parts, fmt.Sprintf("bz::I(%s) >= bz::I(%s)", s, f.expr(x.Lo)))
		}
		if x.Hi != nil {
			op := "<"
			if x.Inclusive {
				op = "<="
			}
			parts = append(parts, fmt.Sprintf("bz::I(%s) %s bz::I(%s)", s, op, f.expr(x.Hi)))
		}
		if len(parts) == 0 {
			return "true", none
		}
		return "(" + strings.Join(parts, " && ") + ")", none
	case *ast.SomePat:
		ot, _ := t.(*types.Optional)
		var elem types.Type
		if ot != nil {
			elem = ot.Elem
		}
		of := "(*" + s + ")"
		if f.fresh[s] && isOwned(elem) { // released at the end of the block
			of = moved(of)
		}
		inner, binds := f.pat(x.Inner, of, elem)
		return fmt.Sprintf("(%s.has_value() && %s)", s, inner), binds
	case *ast.NonePat:
		return fmt.Sprintf("(!%s.has_value())", s), none
	case *ast.VariantPat:
		vo := f.info.Pats[p]
		en := vo.Enum
		vn := en.Variants[vo.Index].Name
		if !en.HasPayload() {
			return fmt.Sprintf("(%s == %s::%s_)", s, ctype(en), vn), none
		}
		tests := []string{fmt.Sprintf("%s.v.index() == %d", s, vo.Index)}
		var binds []func()
		for j, a := range x.Args {
			sub := fmt.Sprintf("std::get<%d>(std::get<%d>(%s.v))", j, vo.Index, s)
			tst, b := f.pat(a, sub, en.Variants[vo.Index].Payload[j])
			if tst != "true" {
				tests = append(tests, tst)
			}
			binds = append(binds, b)
		}
		return "(" + strings.Join(tests, " && ") + ")", func() {
			for _, b := range binds {
				b()
			}
		}
	}
	return "false", none
}

// value evaluates e converted to t; with t nil, to the type the checker
// recorded for it, if any.
func (f *fnEm) value(e ast.Expr, t types.Type) string {
	if types.Lent(t) {
		return f.lent(e, t)
	}
	s := f.expr(e)
	if isOwned(f.info.Types[e]) {
		s = once(s)
	}
	if t == nil {
		t = f.info.Want[e]
	}
	if t == nil {
		return s
	}
	return f.conv(s, f.info.Types[e], t, f.info.Checked[e])
}

// conv converts the C++ value s of type from to type to.
func (f *fnEm) conv(s string, from, to types.Type, checked bool) string {
	if to == nil || from == nil || isNever(from) || isUnit(to) {
		return s
	}
	switch tt := to.(type) {
	case *types.Int:
		if _, ok := from.(*types.Int); !ok {
			return s
		}
		if checked {
			return fmt.Sprintf("bz::conv<%s>(bz::I(%s), %s, %s)", intType(tt), s, lit(tt.Lo), lit(tt.Hi))
		}
		return fmt.Sprintf("static_cast<%s>(%s)", intType(tt), s)
	case *types.Optional:
		if from == types.Type(types.None) {
			return ctype(to) + "()"
		}
		if fo, ok := from.(*types.Optional); ok {
			if types.Identical(fo, tt) {
				return s
			}
			return fmt.Sprintf("%s(%s)", ctype(to), s)
		}
		return fmt.Sprintf("%s(%s)", ctype(to), f.conv(s, from, tt.Elem, checked))
	case *types.Text, *types.Coll:
		if types.Identical(from, to) {
			return s
		}
		if listLike(to) && check.OffStack(f.fn, to) {
			// The wider copy is too large for the stack: it is kept in
			// static storage, which one activation at most uses.
			tmp := f.newTmp()
			f.declStatic(to, tmp)
			f.line("%s.take(%s);", tmp, s)
			return tmp
		}
		return fmt.Sprintf("%s(%s)", ctype(to), s)
	}
	return s
}

// listLike reports whether t is text, a list or a stack: what a wider copy
// or a literal can be built into in place (take, set, assign).
func listLike(t types.Type) bool {
	switch x := t.(type) {
	case *types.Text:
		return true
	case *types.Coll:
		return x.Kind == types.KindList
	}
	return false
}

// longLit is the length above which a list literal is built from an array:
// List::set takes its elements as arguments, and a compiler accepts only so
// many (clang folds at most 2,048).
const longLit = 64

// fillList emits place = [a, b, ...] for a list or a queue, and reports whether t
// is one. No temporary list is made: it would cost a store-forwarding stall under
// GCC. Every element is read before any is written, as List::set does.
func (f *fnEm) fillList(place string, x *ast.ArrayLit, t types.Type) bool {
	ct, ok := t.(*types.Coll)
	if !ok || ct.Kind == types.KindArray {
		return false
	}
	if len(x.Elems) == 0 {
		f.line("%s.len = 0;", place)
		return true
	}
	store := "static const"
	var els []string
	for _, el := range x.Elems {
		if _, ok := el.(*ast.IntLit); !ok {
			store = "const"
		}
		els = append(els, f.value(el, ct.Elem))
	}
	if len(els) <= longLit || !listLike(ct) {
		f.line("%s.set(%s);", place, strings.Join(els, ", "))
		return true
	}
	arr := f.newTmp()
	made := fmt.Sprintf("%s %s %s[] = {%s};", store, ctype(ct.Elem), arr, strings.Join(els, ", "))
	taken := fmt.Sprintf("%s.assign(%s, %d);", place, arr, len(els))
	if f.mayWait() { // no wait may come between the two
		f.line("{ %s %s }", made, taken)
		return true
	}
	f.line("%s", made)
	f.line("%s", taken)
	return true
}

func (f *fnEm) hoist(call string, t types.Type) string {
	if isUnit(t) || isNever(t) {
		f.line("%s;", call)
		return ""
	}
	tmp := f.newValue()
	f.decl("auto ", t, ctype(t), tmp, call, refNone)
	return tmp
}

// expr returns e as a C++ expression, emitting the statements it needs
// first. Integers may come back as their storage type or as __int128;
// every consumer converts.
func (f *fnEm) expr(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.IntLit:
		v, _ := check.ParseInt(x.Text)
		return lit(v)
	case *ast.FloatLit:
		s := strings.ReplaceAll(x.Text, "_", "")
		if f.info.Types[e] == types.Type(types.F32) {
			return "static_cast<float>(" + s + ")"
		}
		return s
	case *ast.TextLit:
		s := check.DecodeText(x.Text)
		n := int64(len(s))
		if t, ok := f.info.Types[e].(*types.Text); ok && t.Max > n {
			n = t.Max
		}
		return fmt.Sprintf("bz::Text<%d>(%s)", n, cstr(s))
	case *ast.BoolLit:
		return strconv.FormatBool(x.Value)
	case *ast.NoneLit:
		return "std::nullopt"
	case *ast.Name:
		if f.info.Moves[x] {
			return moved(f.ref(e))
		}
		return f.ref(e)
	case *ast.ColumnRef:
		if len(f.rows) == 0 {
			return "/* column outside a predicate */ 0"
		}
		return f.rows[len(f.rows)-1] + "." + x.Name.Name + "_"
	case *ast.Paren:
		return "(" + f.expr(x.X) + ")"
	case *ast.GoExpr:
		return f.goExpr(x)
	case *ast.SomeExpr:
		ot := f.info.Types[e].(*types.Optional)
		return fmt.Sprintf("%s(%s)", ctype(ot), f.value(x.X, ot.Elem))
	case *ast.Unary:
		s := f.expr(x.X)
		if x.Op.String() == "!" {
			return "(!" + s + ")"
		}
		if _, ok := f.info.Types[x.X].(*types.Int); ok {
			return "(-bz::I(" + s + "))"
		}
		return "(-" + s + ")"
	case *ast.Binary:
		return f.binary(x)
	case *ast.Member:
		return f.member(x)
	case *ast.Call:
		return f.call(x)
	case *ast.Index:
		// Proven by the checker: bz::at tests it only where proofs are checked.
		return fmt.Sprintf("bz::at(%s, static_cast<std::size_t>(%s))", f.expr(x.X), f.value(x.Idx, nil))
	case *ast.Slice:
		return f.slice(x)
	case *ast.RecordLit:
		rt := f.info.Records[x]
		tmp := f.newValue()
		f.variable(rt, tmp, "")
		for _, fi := range x.Fields {
			ft, _ := rt.Field(fi.Name.Name)
			if f.fieldInPlace(tmp+"."+fi.Name.Name+"_", fi.Value, ft) {
				continue
			}
			f.assign(tmp+"."+fi.Name.Name+"_", f.value(fi.Value, ft))
		}
		return tmp
	case *ast.ArrayLit:
		return f.arrayLit(x)
	case *ast.IfExpr, *ast.MatchExpr, *ast.BlockExpr:
		t := f.info.Types[e]
		if isUnit(t) || isNever(t) {
			f.into(e, "", nil)
			return ""
		}
		tmp := f.newValue()
		f.variable(t, tmp, "")
		f.into(e, tmp, t)
		return tmp
	case *ast.Handled:
		return f.handled(x)
	case *ast.LeaveExpr:
		f.stmt(x.Stmt)
		return ""
	}
	return fmt.Sprintf("/* unsupported %T */ 0", e)
}

// fieldInPlace writes the value e into the field at place of a new record,
// where it can be made there and not beside it: an array filled with one value,
// and a list with nothing in it, which a new one is.
func (f *fnEm) fieldInPlace(place string, e ast.Expr, t types.Type) bool {
	if !types.Identical(f.info.Types[e], t) {
		return false
	}
	switch x := e.(type) {
	case *ast.ArrayLit:
		return len(x.Elems) == 0 && listLike(t)
	case *ast.Call:
		ct, isColl := t.(*types.Coll)
		if ci := f.info.Calls[x]; ci != nil && ci.Builtin == "filled" && isColl {
			f.line("%s.fill(%s);", place, f.value(ci.Args[0], ct.Elem))
			return true
		}
	}
	return false
}

// arrayLit returns the array literal x as a C++ expression. A list that
// lives off the stack, or a long one, is filled into a temporary; any
// other is built in place.
func (f *fnEm) arrayLit(x *ast.ArrayLit) string {
	ct, ok := f.info.Types[x].(*types.Coll)
	if !ok {
		return "{}"
	}
	if listLike(ct) && (check.OffStack(f.fn, ct) || len(x.Elems) > longLit) {
		tmp := f.newTmp()
		if check.OffStack(f.fn, ct) {
			f.declStatic(ct, tmp)
		} else {
			f.declBare(ct, ctype(ct), tmp)
		}
		f.fillList(tmp, x, ct)
		return tmp
	}
	if len(x.Elems) == 0 {
		return ctype(ct) + "{}"
	}
	var els []string
	for _, el := range x.Elems {
		els = append(els, f.value(el, ct.Elem))
	}
	return fmt.Sprintf("%s::of(%s)", ctype(ct), strings.Join(els, ", "))
}

// ref renders a resolved name: a variable, a constant or a variant.
func (f *fnEm) ref(e ast.Expr) string {
	switch o := f.info.Refs[e].(type) {
	case *check.Var:
		return f.name(o)
	case *check.Const:
		if o.Decl == nil && o.Int != nil {
			return lit(o.Int) // what a capacity parameter is
		}
		return constName(o)
	case *check.VariantObj:
		return variantValue(o)
	case *check.TableObj:
		return tableName(o)
	case *check.StateObj:
		return stateName(o)
	}
	return "/* unresolved */ 0"
}

func variantValue(vo *check.VariantObj) string {
	n := vo.Enum.Variants[vo.Index].Name
	if vo.Enum.HasPayload() {
		return fmt.Sprintf("%s::mk_%s()", ctype(vo.Enum), n)
	}
	return fmt.Sprintf("%s::%s_", ctype(vo.Enum), n)
}

func (f *fnEm) member(x *ast.Member) string {
	switch f.info.Refs[x].(type) {
	case *check.Var, *check.Const, *check.VariantObj:
		return f.ref(x)
	}
	if to, ok := f.info.Refs[x.X].(*check.TableObj); ok {
		if x.Name.Name == "cap" {
			return lit(big.NewInt(to.T.Cap))
		}
		return tableName(to) + ".len"
	}
	base := f.expr(x.X)
	name := x.Name.Name
	switch t := f.info.Types[x.X].(type) {
	case *types.Coll:
		switch name {
		case "len":
			return base + ".len"
		case "cap":
			return lit(big.NewInt(t.Cap))
		}
	case *types.Text:
		switch name {
		case "len":
			return base + ".len"
		case "cap":
			return lit(big.NewInt(t.Max))
		}
	}
	return base + "." + name + "_"
}

// rootVar is the local variable that a place is in (xs, xs.f, xs[i].f ...), or nil.
func (f *fnEm) rootVar(e ast.Expr) *check.Var {
	v, _ := f.info.Root(e).(*check.Var)
	return v
}

// place renders a location that is written: whatever changes a variable, by an
// assignment or in any other way, names it through here.
func (f *fnEm) place(e ast.Expr) string {
	if v := f.rootVar(e); v != nil {
		f.changed = append(f.changed, v)
	}
	switch x := e.(type) {
	case *ast.Paren:
		return f.place(x.X)
	case *ast.Name:
		return f.ref(x)
	case *ast.Member:
		return f.place(x.X) + "." + x.Name.Name + "_"
	case *ast.Index:
		return fmt.Sprintf("bz::at(%s, %s)", f.place(x.X), f.size(x.Idx))
	}
	return f.expr(e)
}

var arith = map[string]bool{"+": true, "-": true, "*": true, "/": true, "%": true, "&": true, "|": true, "^": true, ">>": true}

var compare = map[string]bool{"==": true, "!=": true, "<": true, "<=": true, ">": true, ">=": true}

func (f *fnEm) binary(x *ast.Binary) string {
	op := x.Op.String()
	if op == "&&" || op == "||" {
		return f.shortCircuit(x, op)
	}
	l, r := f.operand(x.X), f.operand(x.Y)
	lt, rt := f.info.Types[x.X], f.info.Types[x.Y]
	_, lInt := lt.(*types.Int)
	_, rInt := rt.(*types.Int)
	ints := lInt && rInt
	if wt := f.info.WrapOps[x]; wt != nil {
		o := map[string]string{"+": "Add", "-": "Sub", "*": "Mul"}[op]
		return fmt.Sprintf("bz::modular<%s>(bz::Op::%s, bz::I(%s), bz::I(%s))", intType(wt), o, l, r)
	}
	if f.info.CountAdds[x] {
		return fmt.Sprintf("bz::count_add(bz::I(%s), bz::I(%s))", l, r)
	}
	switch {
	case ints && (op == "<<" || op == ">>") && shift64(op, lt, rt, f.info.Types[x]):
		s := fmt.Sprintf("(bz::U(%s) %s bz::U(%s))", l, op, r)
		if it := f.info.Types[x].(*types.Int); op == "<<" && it.Mode == types.IntWrap && it.Hi.Cmp(maxU64) < 0 {
			s = fmt.Sprintf("(%s & %sULL)", s, it.Hi)
		}
		return s
	case ints && op == "<<":
		if it, ok := f.info.Types[x].(*types.Int); ok && it.Mode == types.IntWrap {
			return fmt.Sprintf("((bz::I(%s) << bz::I(%s)) & %s)", l, r, lit(it.Hi))
		}
		return fmt.Sprintf("(bz::I(%s) << bz::I(%s))", l, r)
	case ints && compare[op] && narrowOK(op, lt, rt, nil),
		ints && arith[op] && narrowOK(op, lt, rt, f.info.Types[x]):
		return fmt.Sprintf("(bz::L(%s) %s bz::L(%s))", l, op, r)
	case ints && unsignedOK(op, lt, rt):
		return fmt.Sprintf("(bz::U(%s) %s bz::U(%s))", l, op, r)
	case ints && (arith[op] || compare[op]):
		return fmt.Sprintf("(bz::I(%s) %s bz::I(%s))", l, op, r)
	case compare[op]:
		if rt == types.Type(types.None) {
			r = "std::nullopt"
		}
		return fmt.Sprintf("(%s %s %s)", l, op, r)
	}
	return fmt.Sprintf("(%s %s %s)", l, op, r)
}

// shortCircuit is x && y or x || y, whose right side may need statements of its
// own, and may wait.
func (f *fnEm) shortCircuit(x *ast.Binary, op string) string {
	l := f.value(x.X, types.Bool)
	at := f.li.cur
	in := f.li.newBlock(at)
	f.li.cur = in
	r := f.value(x.Y, types.Bool)
	f.li.cur = at
	if len(in.nodes) == 0 {
		return fmt.Sprintf("(%s %s %s)", l, op, r)
	}
	t := f.newTmp()
	f.decl("bool ", nil, "bool", t, l, refNone)
	test := t
	if op == "||" {
		test = "!" + t
	}
	f.openIf(test)
	f.li.cur.nodes = in.nodes
	for _, n := range in.nodes {
		for _, b := range n.blocks() {
			b.up = f.li.cur
		}
	}
	f.assign(t, r)
	f.close()
	return t
}

func (f *fnEm) handled(x *ast.Handled) string {
	hi := f.info.Handled[x]
	s := f.expr(x.X)
	r := s
	if !isIdent(bareRef(s)) {
		r = f.newTmp()
		var from types.Type = &types.Result{Val: hi.Val, Err: hi.Err}
		if hi.Optional {
			from = &types.Optional{Elem: hi.Val}
		}
		f.decl("auto ", from, ctype(from), r, s, refNone)
	}
	okC, valC, errC := r+".ok()", r+".val()", r+".err()"
	if hi.Optional {
		okC, valC = r+".has_value()", "(*"+r+")"
	}
	if isTmp(r) && isOwned(hi.Val) {
		valC = moved(valC)
	}
	succ := valC
	if isUnit(hi.Val) {
		succ = ""
	}
	if hi.Never {
		f.line("if (!%s) bz::never();", okC)
	}
	if x.Kind == ast.HandlePropagate {
		f.failReturn("!"+okC, errC, x.Span)
		return f.isPlace(succ)
	}
	bindErr := func() {
		// A fallback or a leave that looks at no error is a site (spec 15.1).
		switch hi.Site {
		case check.SiteFallback:
			f.line("bz::replaced(%s, %s);", f.site(x.Span, "Fallback"), errC)
		case check.SiteLeave:
			f.line("bz::replaced(%s, %s);", f.site(x.Span, "Leave"), errC)
		}
		if hi.Binder != nil {
			f.variable(hi.Binder.Type, f.name(hi.Binder), errC)
		}
	}
	t := f.info.Types[x]
	_, isView := t.(*types.View) // a view cannot be copied out; its else branch always leaves
	if isView || isNever(f.info.Types[x.Expr]) || isUnit(t) || isNever(t) {
		f.openIf("!" + okC)
		bindErr()
		f.into(x.Expr, "", nil)
		f.close()
		return f.isPlace(succ)
	}
	res := f.newValue()
	f.variable(t, res, "")
	f.openIf(okC)
	f.assign(res, f.conv(valC, hi.Val, t, false))
	f.orElse("")
	bindErr()
	f.into(x.Expr, res, t)
	f.close()
	return res
}
