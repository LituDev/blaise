// Byte-level standard library: writing integers into byte buffers and
// reinterpreting floats as their IEEE 754 bits (spec section 17).

package check

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// isByteBuf reports whether t is Bytes, or another list or array of U8.
func isByteBuf(t types.Type) bool {
	ct, ok := t.(*types.Coll)
	return ok && (ct.Kind == types.KindList || ct.Kind == types.KindArray) && isU8(ct.Elem)
}

// wordName is the name of the unsigned type t is, U16, U32 or U64 (a Wrap
// of one counts), or "" for any other.
func wordName(t *types.Int) string {
	switch t.Name {
	case "U16", "U32", "U64":
		return t.Name
	}
	return ""
}

// readCall checks read_be and read_le: the integer read is the expected type, U16,
// U32 or U64, and the read must stay inside the buffer.
func (fc *fnCtx) readCall(e *ast.Call, name string, args []ast.Expr, want types.Type, info *CallInfo) val {
	buf := fc.value(args[0], nil)
	at := fc.quantity(args[1])
	word, _ := isInt(want)
	if word == nil || wordName(word) == "" {
		fc.errorf(diag.CheckType, e.Span, "%s reads a U16, a U32 or a U64, and takes which from the expected type", name).Expected = "let x: U32 = " + name + "(buf, at: i)"
		return bad()
	}
	info.Builtin = name + "_" + strings.ToLower(wordName(word))
	if !fc.wordAt(e, name+" reads from", args, buf, at, word) {
		return bad()
	}
	v := fc.freshVal(types.Named(wordName(word)))
	v.declared = true
	return v
}

// writeCall checks write_le(buf, at:, value:) and write_be. The value's type,
// U16, U32 or U64, says how many bytes are written. buf is a mutable place,
// as for an inout argument; the write must stay inside it, and it keeps the
// buffer's length.
func (fc *fnCtx) writeCall(e *ast.Call, name string, args []ast.Expr, info *CallInfo) val {
	root, buf, suffix := fc.place(args[0], false)
	fc.ran(args[0])
	at := fc.quantity(args[1])
	v := fc.value(args[2], nil)
	word, _ := isInt(v.t)
	if word == nil || wordName(word) == "" {
		if v.t != invalid {
			fc.errorf(diag.CheckType, args[2].ExprSpan(), "%s writes a U16, a U32 or a U64, and takes which from the value's type; found %s", name, v.t).Expected = "let v: U16 = ...; " + name + "(buf, at: i, value: v)"
		}
		return bad()
	}
	info.Builtin = name + "_" + strings.ToLower(wordName(word))
	if root == nil || !fc.wordAt(e, name+" writes into", args, buf, at, word) {
		return bad()
	}
	fc.write(root, elemSuffix(suffix), buf.in.contents(), val{})
	return val{t: types.Unit}
}

// wordAt checks that the bytes of an integer of type word at the offset at are in
// buf, for the call e of the function that does begins with. A failed proof is
// reported, and what follows is checked all the same.
func (fc *fnCtx) wordAt(e *ast.Call, does string, args []ast.Expr, buf, at val, word *types.Int) bool {
	if !isByteBuf(buf.t) {
		fc.unfit(args[0], buf, "%s Bytes", does)
		return false
	}
	if _, ok := isInt(at.t); !ok {
		fc.unfit(args[1], at, "an offset is an integer")
		return false
	}
	name, _, _ := strings.Cut(does, " ")
	w := int64(word.Width() / 8)
	fc.owe(diag.ProveRequires, e.Span, fmt.Sprintf("precondition of %s not proven", name),
		fmt.Sprintf("%s + %d <= %s.len", exprString(args[1]), w, exprString(args[0])),
		"(and (<= 0 %[1]s) (<= (+ %[1]s %[2]s) %[3]s))", at, number(w), buf)
	return true
}

// bitsCall checks bits(x) and from_bits(b). They reinterpret, never
// convert: bits(-2.5 as F32) is 0xC0200000 and bits(-1 as I16) is 65535.
// bits takes the width from x's type (F32, F64, I8, I16, I32 or I64) and
// from_bits from the expected type.
//
// bits of a float and its inverse give the solver nothing to work with. The
// integer forms are exact and linear: bits(x) for an I16 is x + 65536 when
// x < 0 and x otherwise, so a proof can see through them.
func (fc *fnCtx) bitsCall(e *ast.Call, name string, args []ast.Expr, want types.Type, info *CallInfo) val {
	from := name == "from_bits"
	var x val
	t := want
	if !from {
		x = fc.value(args[0], nil)
		t = x.t
	}
	if ti, ok := isInt(t); ok && !from && ti.Mode == types.IntWrap {
		// The bit pattern of a modular value: the explicit way out of Wrap.
		info.Builtin = "copy"
		v := x
		v.t = types.Named(ti.Name)
		v.declared = true
		return v
	}
	width := ""
	switch {
	case t == types.Type(types.F32):
		width = "f32"
	case t == types.Type(types.F64):
		width = "f64"
	default:
		if ti, ok := isInt(t); ok && ti.Mode == types.IntPlain {
			switch ti.Name {
			case "I8", "I16", "I32", "I64":
				width = strings.ToLower(ti.Name)
			}
		}
	}
	if width == "" {
		if from {
			fc.errorf(diag.CheckType, e.Span, "from_bits gives an F32, an F64, an I8, an I16, an I32 or an I64, and takes which from the expected type").Expected = "let f: F32 = from_bits(b)"
			fc.value(args[0], nil)
		} else if x.t != invalid {
			fc.errorf(diag.CheckType, args[0].ExprSpan(), "bits takes an F32, an F64, an I8 to I64 or a Wrap, found %s", x.t).Expected = "bits(x) with x: F32"
		}
		return bad()
	}
	if from {
		info.Builtin = width + "_from_bits"
	} else {
		info.Builtin = width + "_bits"
	}
	if width[0] == 'f' {
		ft, it := types.Type(types.F32), types.Named("U32")
		if width == "f64" {
			ft, it = types.F64, types.Named("U64")
		}
		if from {
			fc.value(args[0], it)
			return val{t: ft}
		}
		v := fc.freshVal(it)
		v.declared = true
		return v
	}
	st, ut := types.Named("I"+width[1:]), types.Named("U"+width[1:])
	out := ut
	if from {
		out = st
		x = fc.value(args[0], ut)
	}
	v := fc.freshVal(out)
	v.declared = true
	if x.smt == "" || v.smt == "" {
		return v
	}
	bits, _ := strconv.Atoi(width[1:])
	mod := new(big.Int).Lsh(big.NewInt(1), uint(bits)) // 2^n
	half := new(big.Int).Rsh(mod, 1)                   // 2^(n-1)
	if from {
		fc.assume(fmt.Sprintf("(= %s (ite (>= %s %s) (- %s %s) %s))", v.smt, x.smt, half, x.smt, mod, x.smt))
	} else {
		fc.assume(fmt.Sprintf("(= %s (ite (< %s 0) (+ %s %s) %s))", v.smt, x.smt, x.smt, mod, x.smt))
	}
	return v
}
