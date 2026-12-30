// C++ names, types and literals for Blaise entities.

package emit

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

func nsOf(mod string) string {
	if mod == "" {
		return "bz"
	}
	return "m_" + strings.ReplaceAll(mod, ".", "__")
}

// ownName is the name of f in its namespace. An instance of a generic
// function has its number in it, and a prefix no other function has.
func ownName(f *check.Func) string {
	if f.Inst > 0 {
		return fmt.Sprintf("g%d_%s", f.Inst, f.Name)
	}
	return "f_" + f.Name
}

func funcName(f *check.Func) string { return nsOf(f.Mod.Name) + "::" + ownName(f) }

// fullName is what a person calls f.
func fullName(f *check.Func) string { return f.Mod.Name + "." + f.Name }

func constName(k *check.Const) string { return nsOf(k.Mod.Name) + "::k_" + k.Name }

// varName is the C++ name of v. What the part of a parallel loop has, part.x, is
// called part_x.
func varName(v *check.Var) string {
	return strings.ReplaceAll(v.Name, ".", "_") + "_" + strconv.Itoa(v.ID)
}

func typeName(mod, name string) string { return nsOf(mod) + "::" + name + "_" }

// stored are the integers of C++, each as the Blaise type of all its values: the
// unsigned ones first, so that what has no negative value is one of those.
var stored = func() (all []*types.Int) {
	for _, name := range []string{"U8", "U16", "U32", "U64", "I8", "I16", "I32", "I64"} {
		all = append(all, types.Named(name))
	}
	return all
}()

// storedAs is the smallest of them that covers t, or the largest of its sign.
func storedAs(t *types.Int) *types.Int {
	for _, s := range stored {
		if s.Contains(t) {
			return s
		}
	}
	if t.Lo.Sign() >= 0 {
		return types.Named("U64")
	}
	return types.Named("I64")
}

// intType is the C++ type of a t.
func intType(t *types.Int) string {
	s := storedAs(t)
	if s.Name[0] == 'U' {
		return "std::uint" + s.Name[1:] + "_t"
	}
	return "std::int" + s.Name[1:] + "_t"
}

// fullWidth reports whether t covers every value of its C++ type.
func fullWidth(t *types.Int) bool { return t.Contains(storedAs(t)) }

func ctype(t types.Type) string {
	switch x := t.(type) {
	case *types.Int:
		return intType(x)
	case types.Basic:
		switch x {
		case types.Bool:
			return "bool"
		case types.F32:
			return "float"
		case types.F64:
			return "double"
		}
		return "bz::Unit"
	case *types.Coll:
		if x.Kind == types.KindArray {
			return fmt.Sprintf("bz::Array<%s, %d>", ctype(x.Elem), x.Cap)
		}
		if x.Kind == types.KindQueue {
			return fmt.Sprintf("bz::Queue<%s, %d>", ctype(x.Elem), x.Cap)
		}
		if x.Edit {
			return fmt.Sprintf("bz::Span<%s>", ctype(x.Elem))
		}
		if x.Lent {
			return fmt.Sprintf("bz::Slice<%s>", ctype(x.Elem))
		}
		if x.Grow {
			return fmt.Sprintf("bz::Vec<%s>", ctype(x.Elem))
		}
		return fmt.Sprintf("bz::List<%s, %d>", ctype(x.Elem), x.Cap)
	case *types.Text:
		return fmt.Sprintf("bz::Text<%d>", x.Max)
	case *types.Record:
		return typeName(x.Module, x.Symbol(x.Name))
	case *types.Enum:
		return typeName(x.Module, x.Symbol(x.Name))
	case *types.Optional:
		if v, ok := x.Elem.(*types.View); ok {
			if v.Mutable {
				return fmt.Sprintf("bz::Ref<%s>", ctype(v.Table.Row))
			}
			return fmt.Sprintf("bz::Ref<const %s>", ctype(v.Table.Row))
		}
		return fmt.Sprintf("std::optional<%s>", ctype(x.Elem))
	case *types.RowId:
		return typeName(x.Table.Module, x.Name)
	case *types.View:
		if x.Mutable {
			return ctype(x.Table.Row) + "&"
		}
		return "const " + ctype(x.Table.Row) + "&"
	case *types.Table:
		return fmt.Sprintf("bz::Table<%s, %s, %d>", ctype(x.Row), ctype(x.Id), x.Cap)
	case *types.Result:
		return fmt.Sprintf("bz::Res<%s, %s>", ctype(x.Val), ctype(x.Err))
	case *types.Capability:
		return "bz::" + x.Name
	case *types.Owned:
		return typeName(x.Module, x.Name)
	case *types.Callback:
		return typeName(x.Module, x.Name)
	case *types.Chan:
		return fmt.Sprintf("bz::Chan<%s, %d>", ctype(x.Elem), x.Cap)
	case *types.TaskType:
		if x.Max > 0 {
			return fmt.Sprintf("bz::Tasks<%d>", x.Max)
		}
		return "bz::Task"
	}
	return "/*" + t.String() + "*/ void"
}

// byValue reports whether a let parameter of type t is passed by value.
func byValue(t types.Type) bool {
	switch x := t.(type) {
	case *types.Int, types.Basic, *types.Capability:
		return true
	case *types.Enum:
		return !x.HasPayload()
	case *types.RowId, *types.Chan:
		return true
	case *types.Coll:
		return x.Lent // an address and a length
	case *types.Record:
		n := scalarBytes(x)
		return n > 0 && n <= 16
	}
	return false
}

// scalarSize is the size of each C++ type of a number or a Bool.
var scalarSize = map[string]int64{
	"std::uint8_t": 1, "std::int8_t": 1, "bool": 1, "std::uint16_t": 2, "std::int16_t": 2,
	"std::uint32_t": 4, "std::int32_t": 4, "float": 4, "std::uint64_t": 8, "std::int64_t": 8, "double": 8,
}

// scalarBytes is the size of a record of numbers and Bools, or 0 for any
// other: up to 16 bytes it travels in registers when passed by value, where a
// reference would have it written to memory and read back at every call.
func scalarBytes(r *types.Record) int64 {
	var size, align int64 = 0, 1
	for _, fd := range r.Fields {
		n := scalarSize[ctype(fd.Type)]
		if n == 0 {
			return 0
		}
		size = (size+n-1)/n*n + n
		align = max(align, n)
	}
	return (size + align - 1) / align * align
}

func isUnit(t types.Type) bool { return t == types.Type(types.Unit) }

func isNever(t types.Type) bool { return t == types.Type(types.Never) }

// lit renders an integer constant as an __int128 expression. C++ has no
// literal wider than 64 bits, so a constant whose magnitude does not fit in
// one is built from its two halves as an unsigned __int128 (its value
// modulo 2^128, which the conversion to __int128 gives back: C++20 defines
// it). That covers every constant from -2^127 to 2^127-1.
func lit(v *big.Int) string {
	mag := new(big.Int).Abs(v)
	if mag.BitLen() > 64 {
		m := new(big.Int).Mod(v, new(big.Int).Lsh(big.NewInt(1), 128))
		lo := new(big.Int).And(m, new(big.Int).SetUint64(^uint64(0)))
		hi := new(big.Int).Rsh(m, 64)
		return fmt.Sprintf("((bz::i128)(((bz::u128)%sULL << 64) | (bz::u128)%sULL))", hi, lo)
	}
	if v.Sign() < 0 {
		return fmt.Sprintf("(-(bz::i128)%sULL)", mag)
	}
	return fmt.Sprintf("((bz::i128)%sULL)", v)
}

// cstr renders s as a C++ string_view, embedded NULs included.
func cstr(s string) string { return fmt.Sprintf("std::string_view(%s, %d)", cquote(s), len(s)) }

// cquote renders s as a plain C string literal.
func cquote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c >= 0x20 && c < 0x7f && c != '?':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "\\%03o", c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// isOwned reports whether t is a foreign handle or a growable list, which
// C++ can only move.
func isOwned(t types.Type) bool {
	_, ok := t.(*types.Owned)
	return ok || types.Growable(t) && !types.Lent(t)
}
