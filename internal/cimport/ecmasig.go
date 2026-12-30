// Signatures and custom attributes of ECMA-335 metadata (II.23.2, II.23.3).

package cimport

import "fmt"

// ------------------------------------------------------------------ signatures

// Element types (II.23.1.16).
const (
	etVoid      = 0x01
	etBoolean   = 0x02
	etChar      = 0x03
	etI1        = 0x04
	etU1        = 0x05
	etI2        = 0x06
	etU2        = 0x07
	etI4        = 0x08
	etU4        = 0x09
	etI8        = 0x0A
	etU8        = 0x0B
	etR4        = 0x0C
	etR8        = 0x0D
	etString    = 0x0E
	etPtr       = 0x0F
	etByRef     = 0x10
	etValueType = 0x11
	etClass     = 0x12
	etArray     = 0x14
	etI         = 0x18
	etU         = 0x19
	etFnPtr     = 0x1B
	etObject    = 0x1C
	etSzArray   = 0x1D
	etCModReqd  = 0x1F
	etCModOpt   = 0x20
)

// sigType is a type read from a signature: a primitive element type, or a
// named type (TypeDef or TypeRef), under some levels of pointers.
type sigType struct {
	elem    byte
	ns      string
	name    string
	ptrs    int
	unknown string // why the type cannot be named, when it cannot
}

// sigReader reads types out of a signature blob.
type sigReader struct {
	m     *meta
	b     []byte
	bad   bool
	depth int // pointer levels read, bounded
}

func (s *sigReader) num() uint32 {
	v, n, ok := compressed(s.b)
	if !ok {
		s.bad = true
		return 0
	}
	s.b = s.b[n:]
	return v
}

func (s *sigReader) byte1() byte {
	if len(s.b) == 0 {
		s.bad = true
		return 0
	}
	c := s.b[0]
	s.b = s.b[1:]
	return c
}

func (s *sigReader) typ() sigType {
	for depth := 0; depth < 32 && !s.bad; depth++ {
		e := s.byte1()
		switch e {
		case etCModReqd, etCModOpt:
			s.num()
			continue
		case etPtr, etByRef:
			if s.depth++; s.depth > 8 {
				s.bad = true
				continue
			}
			t := s.typ()
			t.ptrs++
			return t
		case etValueType, etClass:
			tbl, row := decode(s.num(), ciTypeDefOrRef)
			ns, name := s.m.typeName(tbl, row)
			if name == "" {
				return sigType{unknown: "a type the metadata does not name"}
			}
			return sigType{elem: e, ns: ns, name: name}
		case etArray, etSzArray, etFnPtr, etString, etObject:
			return sigType{elem: e, unknown: "an array, delegate, string or object type"}
		default:
			if e >= etVoid && e <= etR8 || e == etI || e == etU {
				return sigType{elem: e}
			}
			s.bad = true
		}
	}
	return sigType{unknown: "a malformed signature"}
}

// typeName returns the namespace and name of a TypeDef or TypeRef row.
func (m *meta) typeName(tbl, row int) (ns, name string) {
	switch tbl {
	case tTypeDef:
		return m.str(m.get(tTypeDef, row, 2)), m.str(m.get(tTypeDef, row, 1))
	case tTypeRef:
		return m.str(m.get(tTypeRef, row, 2)), m.str(m.get(tTypeRef, row, 1))
	}
	return "", ""
}

// methodSig reads a method signature: the result, then the parameters.
func (m *meta) methodSig(b []byte) (ret sigType, params []sigType, err error) {
	s := &sigReader{m: m, b: b}
	conv := s.byte1()
	if conv&0x10 != 0 { // generic
		s.num()
	}
	n := s.num()
	if n > 64 {
		return ret, nil, fmt.Errorf("a signature with %d parameters: %w", n, errMeta)
	}
	ret = s.typ()
	for i := uint32(0); i < n && !s.bad; i++ {
		params = append(params, s.typ())
	}
	if s.bad {
		return ret, nil, fmt.Errorf("a malformed method signature: %w", errMeta)
	}
	return ret, params, nil
}

// fieldSig reads a field signature.
func (m *meta) fieldSig(b []byte) (sigType, error) {
	s := &sigReader{m: m, b: b}
	if s.byte1() != 0x06 {
		return sigType{}, fmt.Errorf("not a field signature: %w", errMeta)
	}
	t := s.typ()
	if s.bad {
		return t, fmt.Errorf("a malformed field signature: %w", errMeta)
	}
	return t, nil
}

// ------------------------------------------------------------------ attributes

// attr is a custom attribute: its type's name and its string arguments.
type attr struct {
	name string
	args []string
}

// attrs returns the custom attributes of every row, by HasCustomAttribute
// coded value.
func (m *meta) attrs() map[uint32][]attr {
	out := map[uint32][]attr{}
	var owner []int // computed when an attribute is defined in this file
	for r := 1; r <= m.tables[tCustomAttribute].rows; r++ {
		parent := m.get(tCustomAttribute, r, 0)
		tbl, row := decode(m.get(tCustomAttribute, r, 1), ciCustomAttributeType)
		name := ""
		switch tbl {
		case tMemberRef:
			pt, pr := decode(m.get(tMemberRef, row, 0), ciMemberRefParent)
			_, name = m.typeName(pt, pr)
		case tMethodDef:
			if owner == nil {
				owner = m.owners()
			}
			if row >= 1 && row < len(owner) {
				_, name = m.typeName(tTypeDef, owner[row])
			}
		}
		if name == "" {
			continue
		}
		out[parent] = append(out[parent], attr{name: name, args: attrStrings(m.blob(m.get(tCustomAttribute, r, 2)))})
	}
	return out
}

// attrStrings reads the string argument of an attribute value blob: the
// attributes read here take one string or none (II.23.3: a prolog of 1,
// the fixed arguments, then the count of named ones).
func attrStrings(b []byte) []string {
	if len(b) < 4 || b[0] != 1 || b[1] != 0 {
		return nil
	}
	b = b[2 : len(b)-2]
	if len(b) == 0 {
		return nil
	}
	if b[0] == 0xFF { // a null string
		return []string{""}
	}
	n, used, ok := compressed(b)
	if !ok || uint64(used)+uint64(n) != uint64(len(b)) {
		return nil // not exactly one string
	}
	return []string{string(b[used:])}
}

// owners returns, for each method row, the TypeDef whose method list holds
// it (0 for none): one pass over the types, as their lists are in order.
func (m *meta) owners() []int {
	out := make([]int, m.tables[tMethodDef].rows+1)
	for t := 1; t <= m.tables[tTypeDef].rows; t++ {
		start := int(m.get(tTypeDef, t, 5))
		end := m.tables[tMethodDef].rows + 1
		if t < m.tables[tTypeDef].rows {
			end = int(m.get(tTypeDef, t+1, 5))
		}
		for r := max(start, 1); r < min(end, len(out)); r++ {
			out[r] = t
		}
	}
	return out
}

// hasAttr encodes a row as a HasCustomAttribute coded value.
func hasAttr(tbl, row int) uint32 {
	for tag, t := range ciHasCustomAttribute {
		if t == tbl {
			return uint32(row)<<5 | uint32(tag)
		}
	}
	return 0
}
