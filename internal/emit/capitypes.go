// Which Blaise types cross to C, and how (spec 14.1).

package emit

import (
	"github.com/LituDev/blaise/internal/types"
)

// elemOf is the type whose values cross: the element of a list, or t.
func elemOf(t types.Type) types.Type {
	if l, ok := t.(*types.Coll); ok {
		return l.Elem
	}
	return t
}

// resultValue strips the optional of a result.
func resultValue(t types.Type) types.Type {
	if o, ok := t.(*types.Optional); ok {
		return o.Elem
	}
	return t
}

// plain reports whether a value of t crosses as a C scalar or struct.
func plain(t types.Type) bool {
	if types.Origin(t) != t {
		return false // C has no name for Pair[U8, Bool]
	}
	switch x := t.(type) {
	case *types.Int, *types.RowId:
		return true
	case types.Basic:
		return x == types.Bool || x == types.F32 || x == types.F64
	case *types.Enum:
		return !x.HasPayload()
	case *types.Record:
		if x.CType != "" || x.Module == "" {
			return false
		}
		for _, f := range x.Fields {
			if !plain(f.Type) {
				return false
			}
		}
		return true
	}
	return false
}

// buffer reports whether t crosses as a pointer and a length: a list of
// plain values, or text.
func buffer(t types.Type) bool {
	switch x := t.(type) {
	case *types.Coll:
		return x.Kind == types.KindList && plain(x.Elem)
	case *types.Text:
		return true
	}
	return false
}

// sameBytes reports whether a list of t has the bytes of the C array: its
// elements can be copied as a block, with nothing to test.
func sameBytes(t types.Type) bool {
	switch x := t.(type) {
	case *types.Int:
		return fullWidth(x)
	case types.Basic:
		return x == types.F32 || x == types.F64
	case *types.Text:
		return true
	}
	return false
}

// sizeOfC estimates the bytes a wrapper's copy of a parameter takes.
func sizeOfC(t types.Type) int64 {
	switch x := t.(type) {
	case *types.Coll:
		if x.Lent {
			return 16
		}
		return 8 + x.Cap*sizeOfC(x.Elem)
	case *types.Text:
		return 8 + x.Max
	case *types.Record:
		var n int64
		for _, f := range x.Fields {
			n += sizeOfC(f.Type)
		}
		return n
	}
	return 8
}
