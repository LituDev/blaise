// Standard library functions and member operations on built-in types.

package check

import (
	"fmt"
	"math/big"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

func (fc *fnCtx) builtinCall(e *ast.Call, name string, want types.Type) val {
	info := &CallInfo{Builtin: name}
	argNames := map[string][]string{
		"narrow": {"x"}, "copy": {"x"}, "describe": {"e"}, "hash_of": {"x"}, "abs": {"x"},
		"to_f32": {"x"}, "to_f64": {"x"}, "to_int": {"x"},
		"min": {"a", "b"}, "max": {"a", "b"}, "clamp": {"x", "lo", "hi"},
		"floor":   {"x"},
		"read_be": {"buf", "at"}, "read_le": {"buf", "at"},
		"write_be": {"buf", "at", "value"}, "write_le": {"buf", "at", "value"},
		"filled": {"value"},
		"bits":   {"x"}, "from_bits": {"bits"}, "utf8": {"bytes"}, "embed": {"path"},
	}
	if name == "chan" {
		info.Args = nil
		fc.c.info.Calls[e] = info
		return fc.chanCall(e, want, info)
	}
	if name == "tasks" {
		fc.c.info.Calls[e] = info
		return fc.tasksCall(e, want, info)
	}
	names, ok := argNames[name]
	if !ok {
		names = []string{"", ""}
	}
	args, ok := fc.matchArgs(e, name, names, true)
	if !ok {
		return fc.skipArgs(e)
	}
	info.Args = args
	fc.c.info.Calls[e] = info

	switch name {
	case "narrow":
		return fc.narrowCall(e, args, want, info)
	case "to_f32", "to_f64":
		return fc.toFloatCall(name, args)
	case "to_int":
		return fc.toIntCall(e, args, want, info)

	case "filled":
		return fc.filledCall(e, args, want, info)
	case "read_be", "read_le":
		return fc.readCall(e, name, args, want, info)
	case "write_be", "write_le":
		return fc.writeCall(e, name, args, info)
	case "bits", "from_bits":
		return fc.bitsCall(e, name, args, want, info)
	case "floor":
		return fc.floatCall(name, args, want, info, nil)
	case "min", "max":
		if anyFloatLit(args) {
			return fc.floatCall(name, args, want, info, nil)
		}
		return fc.minMaxCall(e, name, args, want, info)
	case "abs":
		if anyFloatLit(args) {
			return fc.floatCall(name, args, want, info, nil)
		}
		return fc.absCall(e, args, want, info)
	case "clamp":
		if anyFloatLit(args) {
			return fc.floatCall(name, args, want, info, nil)
		}
		return fc.clampCall(e, args, want, info)
	case "copy":
		v := fc.value(args[0], want)
		switch {
		case holdsGrow(v.t):
			fc.errorf(diag.CheckType, args[0].ExprSpan(), "copying a growable list can fail for want of memory; append it to a new list").Expected = "other.append(" + exprString(args[0]) + ") else ..."
		case holdsOwned(v.t):
			fc.errorf(diag.CheckForeign, args[0].ExprSpan(), "an owned handle has one owner and cannot be copied")
		}
		if isTask(v.t) {
			fc.errorf(diag.CheckTask, args[0].ExprSpan(), "a task has one owner, who joins it; it cannot be copied")
		}
		v.path, v.root = "", nil
		return v
	case "hash_of":
		v := fc.inPlace(args[0], nil)
		if v.t != invalid && !types.Hashable(v.t) {
			fc.errorf(diag.CheckType, args[0].ExprSpan(), "hash_of is not defined for %s: equal values must have equal hashes", v.t)
			return bad()
		}
		fc.c.prog.Hash = true
		return fc.freshVal(types.Named("U64"))
	case "embed":
		return fc.embedCall(args, info)
	case "utf8":
		return fc.utf8Call(args, info)
	case "describe":
		v := fc.value(args[0], nil)
		switch v.t.(type) {
		case *types.Enum, *types.Int:
		default:
			if v.t != types.Bool {
				return fc.unfit(args[0], v, "describe renders an integer, a Bool, or an enum or error value")
			}
		}
		return fc.freshVal(&types.Text{Max: 128})
	}
	fc.errorf(diag.CheckUnknown, e.Fn.ExprSpan(), "unknown function %s", name)
	return bad()
}

// wantedInt is the integer type a conversion that can fail is asked for, or nil.
func wantedInt(want types.Type) *types.Int {
	if o, ok := want.(*types.Optional); ok {
		want = o.Elem
	}
	t, _ := isInt(want)
	return t
}

// toIntCall checks to_int(x): a float cut towards zero, as the expected
// integer type, or none when it is a NaN or the result is outside the type.
func (fc *fnCtx) toIntCall(e *ast.Call, args []ast.Expr, want types.Type, info *CallInfo) val {
	t := wantedInt(want)
	x := fc.value(args[0], nil)
	if t == nil {
		fc.errorf(diag.CheckType, e.Span, "to_int needs an expected integer type").Expected = "let n: T = to_int(...) else ..."
		return bad()
	}
	if !isFloat(x.t) {
		return fc.unfit(args[0], x, "to_int converts an F32 or F64")
	}
	info.T = t
	r := fc.freshVal(t)
	r.t = &types.Result{Val: t, Err: OutOfRangeEnum}
	r.okFacts, r.errFacts = toIntFacts(x, t)
	return r
}

// toFloat is x, an integer or a float, converted to the float type to.
func (fc *fnCtx) toFloat(x val, to types.Type) val {
	if it, ok := isInt(x.t); ok {
		r := fc.freshVal(to)
		if x.smt != "" {
			for _, f := range intToFloatFacts(r.smt, it, to) {
				fc.assume(f)
			}
		}
		return r
	}
	if x.t == to || x.smt == "" {
		return fc.floatVal(to, x.smt)
	}
	if to == types.Type(types.F64) {
		return val{t: to, smt: "((_ to_fp 11 53) RNE " + x.smt + ")"} // exact
	}
	return fc.freshVal(to)
}

// narrowCall checks narrow(x) against the expected integer type.
func (fc *fnCtx) narrowCall(e *ast.Call, args []ast.Expr, want types.Type, info *CallInfo) val {
	t := wantedInt(want)
	fc.wide++
	x := fc.quantity(args[0])
	fc.wide--
	if t == nil {
		fc.errorf(diag.CheckType, e.Span, "narrow needs an expected integer type").Expected = "let x: T = narrow(...) else ..."
		return bad()
	}
	if _, ok := isInt(x.t); !ok {
		return fc.unfit(args[0], x, "narrow applies to integers")
	}
	info.T = t
	r := fc.freshVal(t)
	r.t = &types.Result{Val: t, Err: OutOfRangeEnum}
	r.okFacts = []string{fmt.Sprintf("(= %s %s)", r.smt, x.smt)}
	r.errFacts = []string{fmt.Sprintf("(or (< %s %s) (> %s %s))", x.smt, smtInt(t.Lo), x.smt, smtInt(t.Hi))}
	return r
}

// minMaxCall checks min and max of two integers.
func (fc *fnCtx) minMaxCall(e *ast.Call, name string, args []ast.Expr, want types.Type, info *CallInfo) val {
	a := fc.quantity(args[0])
	b := fc.quantity(args[1])
	if anyFloat(a, b) {
		return fc.floatCall(name, args, want, info, []val{a, b})
	}
	ai, ok1 := isInt(a.t)
	bi, ok2 := isInt(b.t)
	if !ok1 || !ok2 {
		if a.t != invalid && b.t != invalid {
			fc.errorf(diag.CheckType, e.Span, "%s applies to integers", name)
		}
		return bad()
	}
	op, pick := "<=", minOf
	if name == "max" {
		op, pick = ">=", maxOf
	}
	r := types.RangeOf(pick([]*big.Int{ai.Lo, bi.Lo}), pick([]*big.Int{ai.Hi, bi.Hi}))
	return val{t: r, smt: fmt.Sprintf("(ite (%s %s %s) %s %s)", op, a.smt, b.smt, a.smt, b.smt), untyped: a.untyped && b.untyped}
}

// absCall checks abs of an integer; the result must fit 64 bits.
func (fc *fnCtx) absCall(e *ast.Call, args []ast.Expr, want types.Type, info *CallInfo) val {
	a := fc.quantity(args[0])
	if anyFloat(a) {
		return fc.floatCall("abs", args, want, info, []val{a})
	}
	ai, ok := isInt(a.t)
	if !ok {
		if a.t != invalid {
			fc.errorf(diag.CheckType, e.Span, "abs applies to integers")
		}
		return bad()
	}
	var r *types.Int
	switch {
	case ai.Lo.Sign() >= 0:
		r = types.RangeOf(ai.Lo, ai.Hi)
	case ai.Hi.Sign() <= 0:
		r = types.RangeOf(absBig(ai.Hi), absBig(ai.Lo))
	default:
		r = types.RangeOf(big.NewInt(0), maxOf([]*big.Int{absBig(ai.Lo), ai.Hi}))
	}
	smt := fmt.Sprintf("(ite (< %s 0) (- %s) %s)", a.smt, a.smt, a.smt)
	r, ok = fc.fits(r, smt, e.Span, exprString(e))
	if !ok {
		return bad()
	}
	return val{t: r, smt: smt}
}

// clampCall checks clamp(x, lo, hi) on integers.
func (fc *fnCtx) clampCall(e *ast.Call, args []ast.Expr, want types.Type, info *CallInfo) val {
	x := fc.quantity(args[0])
	lo := fc.quantity(args[1])
	hi := fc.quantity(args[2])
	if anyFloat(x, lo, hi) {
		return fc.floatCall("clamp", args, want, info, []val{x, lo, hi})
	}
	xi, ok1 := isInt(x.t)
	li, ok2 := isInt(lo.t)
	hiT, ok3 := isInt(hi.t)
	if !ok1 || !ok2 || !ok3 {
		if x.t != invalid && lo.t != invalid && hi.t != invalid {
			fc.errorf(diag.CheckType, e.Span, "clamp applies to integers")
		}
		return bad()
	}
	m := types.RangeOf(minOf([]*big.Int{xi.Lo, hiT.Lo}), minOf([]*big.Int{xi.Hi, hiT.Hi}))
	r := types.RangeOf(maxOf([]*big.Int{li.Lo, m.Lo}), maxOf([]*big.Int{li.Hi, m.Hi}))
	ms := fmt.Sprintf("(ite (<= %s %s) %s %s)", x.smt, hi.smt, x.smt, hi.smt)
	return val{t: r, smt: fmt.Sprintf("(ite (>= %s %s) %s %s)", lo.smt, ms, lo.smt, ms)}
}

func isU8(t types.Type) bool {
	i, ok := t.(*types.Int)
	return ok && i.Lo.Sign() == 0 && i.Hi.Cmp(big.NewInt(255)) == 0
}

// filledCall checks filled(value): an Array of the expected type with
// every element set to value.
func (fc *fnCtx) filledCall(e *ast.Call, args []ast.Expr, want types.Type, info *CallInfo) val {
	ct, ok := want.(*types.Coll)
	if !ok || ct.Kind != types.KindArray {
		fc.errorf(diag.CheckType, e.Span, "filled builds an Array and needs one as the expected type").Expected = "var a: Array[U16, 4096] = filled(0)"
		fc.value(args[0], nil)
		return bad()
	}
	v := fc.value(args[0], ct.Elem)
	if v.t == invalid {
		return bad()
	}
	fc.convert(args[0], v, ct.Elem)
	if isOwnedT(ct.Elem) {
		fc.errorf(diag.CheckType, args[0].ExprSpan(), "filled copies its value into every element, and %s is an owned handle", ct.Elem)
		return bad()
	}
	info.T = ct
	return fc.freshVal(ct)
}

// envOf checks Env.of([("NAME", "value"), ...]), allowed only in tests.
func (fc *fnCtx) envOf(e *ast.Call) val {
	fc.c.info.Calls[e] = &CallInfo{Builtin: "Env.of"}
	if fc.test == nil {
		fc.errorf(diag.CheckCapability, e.Span, "capabilities cannot be created outside examples and tests")
	}
	if len(e.Args) != 1 {
		fc.errorf(diag.CheckArgs, e.Span, "Env.of takes one list of (name, value) pairs")
		return fc.skipArgs(e)
	}
	arr, ok := e.Args[0].Value.(*ast.ArrayLit)
	if !ok {
		fc.errorf(diag.CheckArgs, e.Args[0].Value.ExprSpan(), "Env.of takes a literal list of (name, value) pairs")
		return fc.skipArgs(e)
	}
	fc.c.info.Calls[e].Args = []ast.Expr{arr}
	for _, el := range arr.Elems {
		tup, ok := el.(*ast.TupleLit)
		if !ok || len(tup.Elems) != 2 {
			fc.errorf(diag.CheckArgs, el.ExprSpan(), "each entry of Env.of is a (name, value) pair")
			continue
		}
		for _, part := range tup.Elems {
			if _, ok := part.(*ast.TextLit); !ok {
				fc.errorf(diag.CheckArgs, part.ExprSpan(), "Env.of takes text literals")
				continue
			}
			fc.expr(part, nil)
		}
	}
	return val{t: EnvCap}
}

// clockFixed checks Clock.fixed(ms), allowed only in tests: a clock whose
// millis() always gives ms.
func (fc *fnCtx) clockFixed(e *ast.Call) val {
	info := &CallInfo{Builtin: "Clock.fixed"}
	fc.c.info.Calls[e] = info
	if fc.test == nil {
		fc.errorf(diag.CheckCapability, e.Span, "capabilities cannot be created outside examples and tests")
	}
	args, ok := fc.matchArgs(e, "Clock.fixed", []string{"ms"}, true)
	if !ok {
		return fc.skipArgs(e)
	}
	info.Args = args
	u64 := types.Named("U64")
	fc.convert(args[0], fc.value(args[0], u64), u64)
	return val{t: ClockCap}
}

// methodCall checks a member operation on a value: env.parse, out.write_line,
// list.get and the rest.
func (fc *fnCtx) methodCall(e *ast.Call, f *ast.Member, want types.Type) val {
	name := f.Name.Name
	info := &CallInfo{Builtin: name, Recv: f.X}
	fc.c.info.Calls[e] = info
	if to := fc.tableRef(f.X); to != nil {
		return fc.tableOp(e, f, to)
	}
	if _, ok := listMethods[name]; ok {
		return fc.listMethod(e, f, info)
	}
	recv := fc.expr(f.X, nil)
	if recv.t == invalid {
		return fc.skipArgs(e)
	}
	switch rt := recv.t.(type) {
	case *types.Chan:
		return fc.chanMethod(e, name, rt, info)
	case *types.TaskType:
		return fc.joinCall(e, f, name, info)
	case *types.Capability:
		switch {
		case rt == EnvCap && name == "parse":
			info.Builtin = "env.parse"
			args, ok := fc.matchArgs(e, "parse", []string{"name"}, true)
			if !ok {
				return fc.skipArgs(e)
			}
			info.Args = args
			nv := fc.value(args[0], nil)
			if _, ok := nv.t.(*types.Text); !ok {
				fc.unfit(args[0], nv, "a variable name is Text")
			}
			if !parsable(want) {
				fc.errorf(diag.CheckType, e.Span, "env.parse needs an expected type: an integer range, an enum, Text or Bool").Expected = "let x: T = env.parse(...) else ..."
				return bad()
			}
			info.T = want
			r := fc.freshVal(want)
			r.declared = true
			r.t = &types.Result{Val: want, Err: EnvErrorEnum}
			return r
		case rt == NetCap:
			return fc.netCall(e, name, info)
		case rt == ClockCap:
			return fc.clockCall(e, name, info)
		case rt == OutCap && (name == "write_line" || name == "write"):
			info.Builtin = "out." + name
			args, ok := fc.matchArgs(e, name, []string{"text"}, true)
			if !ok {
				return fc.skipArgs(e)
			}
			info.Args = args
			v := fc.inPlace(args[0], nil)
			if r, ok := v.t.(*types.Result); ok {
				fc.errorf(diag.CheckUnhandled, args[0].ExprSpan(), "%s can fail and must be handled here", exprString(args[0])).Expected = "?, else fail ... or else |e| ... after a " + r.String()
				return val{t: types.Unit}
			}
			ct, isBytes := v.t.(*types.Coll)
			if _, ok := v.t.(*types.Text); ok || v.t == invalid {
				return val{t: types.Unit}
			}
			if !isBytes || ct.Kind == types.KindQueue || !isU8(ct.Elem) {
				fc.errorf(diag.CheckType, args[0].ExprSpan(), "%s prints Text or bytes, found %s", name, v.t)
				return val{t: types.Unit}
			}
			// Bytes are written as they are, from where they are.
			info.T = types.ViewOf(ct.Elem)
			return val{t: types.Unit}
		}
	case *types.Coll:
		if name == "get" && rt.Kind != types.KindQueue {
			info.Builtin = "list.get"
			args, ok := fc.matchArgs(e, "get", []string{"index"}, true)
			if !ok {
				return fc.skipArgs(e)
			}
			info.Args = args
			iv := fc.quantity(args[0])
			if _, ok := isInt(iv.t); !ok {
				fc.unfit(args[0], iv, "an index is an integer")
			}
			r := fc.freshVal(rt.Elem)
			r.t = &types.Optional{Elem: rt.Elem}
			// Present exactly when the index is in range, and then the
			// element there.
			r.some = fc.freshBool()
			if recv.len != "" && iv.smt != "" {
				fc.assume(fmt.Sprintf("(= %s (and (<= 0 %s) (< %s %s)))", r.some, iv.smt, iv.smt, recv.len))
				if recv.elems != "" && r.smt != "" {
					fc.assume(fmt.Sprintf("(=> %s (= %s (select %s %s)))", r.some, r.smt, recv.elems, iv.smt))
				}
			}
			return r
		}
	}
	fc.errorf(diag.CheckUnknown, f.Name.Span, "%s has no member %s", recv.t, name)
	return fc.skipArgs(e)
}

func parsable(t types.Type) bool {
	switch x := t.(type) {
	case *types.Int, *types.Text:
		return true
	case *types.Enum:
		return !x.HasPayload()
	case types.Basic:
		return x == types.Bool
	}
	return false
}

// utf8Call checks utf8(bytes): the bytes as text of the same capacity, or
// none when they are not well-formed UTF-8. When it is some, the text has
// the bytes' length.
func (fc *fnCtx) utf8Call(args []ast.Expr, info *CallInfo) val {
	x := fc.value(args[0], nil)
	ct, ok := x.t.(*types.Coll)
	if !ok || !isByteBuf(x.t) || ct.Grow {
		return fc.unfit(args[0], x, "utf8 reads a bounded list or array of U8")
	}
	info.T = &types.Optional{Elem: &types.Text{Max: ct.Cap}}
	r := fc.freshVal(info.T)
	if r.some != "" && r.len != "" && x.len != "" {
		fc.assume(fmt.Sprintf("(=> %s (= %s %s))", r.some, r.len, x.len))
	}
	return r
}

// constIntOf is the value of e when it is an integer expression of
// literals and integer constants (+, - and *), and false otherwise. It
// reports nothing: e has been checked as a value already.
func (fc *fnCtx) constIntOf(e ast.Expr) (*big.Int, bool) {
	switch x := e.(type) {
	case *ast.IntLit:
		return ParseInt(x.Text)
	case *ast.Paren:
		return fc.constIntOf(x.X)
	case *ast.Unary:
		if x.Op.String() == "-" {
			if v, ok := fc.constIntOf(x.X); ok {
				return new(big.Int).Neg(v), true
			}
		}
	case *ast.Binary:
		a, ok1 := fc.constIntOf(x.X)
		b, ok2 := fc.constIntOf(x.Y)
		if !ok1 || !ok2 {
			return nil, false
		}
		switch x.Op.String() {
		case "+":
			return new(big.Int).Add(a, b), true
		case "-":
			return new(big.Int).Sub(a, b), true
		case "*":
			return new(big.Int).Mul(a, b), true
		}
	case *ast.Name:
		if k, ok := fc.c.lookup(fc.x, x.Name).(*Const); ok && k.Int != nil {
			return k.Int, true
		}
	}
	return nil, false
}

// toFloatCall checks to_f32(x) and to_f64(x): the nearest float, exact for
// an F64 up to 2^53 in magnitude, and from an F32 to an F64.
func (fc *fnCtx) toFloatCall(name string, args []ast.Expr) val {
	// The nearest float: exact for an F64 up to 2^53 in magnitude, and
	// from an F32 to an F64.
	x := fc.quantity(args[0])
	if _, ok := isInt(x.t); !ok && !isFloat(x.t) {
		return fc.unfit(args[0], x, "%s converts an integer or a float", name)
	}
	to := types.Type(types.F64)
	if name == "to_f32" {
		// An F64 past the largest F32 has no nearest F32: the conversion
		// is handled like to_int, unless the value is a literal that fits.
		if x.t == types.Type(types.F64) && !fitsF32Lit(args[0]) {
			return val{t: &types.Optional{Elem: types.F32}}
		}
		to = types.F32
	}
	// A constant integer converts to a known float: to_f64(SIDE - 1).
	if n, ok := fc.constIntOf(args[0]); ok {
		bf := new(big.Float).SetInt(n)
		f, _ := bf.Float64()
		if to == types.F32 {
			f32, _ := bf.Float32()
			f = float64(f32)
		}
		return val{t: to, smt: fpBits(f, to)}
	}
	return fc.toFloat(x, to)
}
