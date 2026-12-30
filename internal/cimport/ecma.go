// An ECMA-335 metadata reader: enough of the format to read the functions,
// typedefs and attributes of Windows.Win32.winmd (the Win32 metadata
// project). Every read is bounds-checked; a malformed file is an error,
// never a panic.

package cimport

import (
	"encoding/binary"
	"errors"
	"fmt"
)

var errMeta = errors.New("malformed metadata")

// Table numbers (ECMA-335 II.22).
const (
	tModule = iota
	tTypeRef
	tTypeDef
	tFieldPtr
	tField
	tMethodPtr
	tMethodDef
	tParamPtr
	tParam
	tInterfaceImpl
	tMemberRef
	tConstant
	tCustomAttribute
	tFieldMarshal
	tDeclSecurity
	tClassLayout
	tFieldLayout
	tStandAloneSig
	tEventMap
	tEventPtr
	tEvent
	tPropertyMap
	tPropertyPtr
	tProperty
	tMethodSemantics
	tMethodImpl
	tModuleRef
	tTypeSpec
	tImplMap
	tFieldRVA
	tENCLog
	tENCMap
	tAssembly
	tAssemblyProcessor
	tAssemblyOS
	tAssemblyRef
	tAssemblyRefProcessor
	tAssemblyRefOS
	tFile
	tExportedType
	tManifestResource
	tNestedClass
	tGenericParam
	tMethodSpec
	tGenericParamConstraint
	nTables
)

// Column kinds: fixed widths, heap indexes, table indexes and coded indexes.
const (
	cU16 = -1 - iota
	cU32
	cStr
	cGUID
	cBlob
)

// A coded index names the tables it can point into; -1 is an unused tag.
var (
	ciTypeDefOrRef        = []int{tTypeDef, tTypeRef, tTypeSpec}
	ciHasConstant         = []int{tField, tParam, tProperty}
	ciHasCustomAttribute  = []int{tMethodDef, tField, tTypeRef, tTypeDef, tParam, tInterfaceImpl, tMemberRef, tModule, tDeclSecurity, tProperty, tEvent, tStandAloneSig, tModuleRef, tTypeSpec, tAssembly, tAssemblyRef, tFile, tExportedType, tManifestResource, tGenericParam, tGenericParamConstraint, tMethodSpec}
	ciHasFieldMarshal     = []int{tField, tParam}
	ciHasDeclSecurity     = []int{tTypeDef, tMethodDef, tAssembly}
	ciMemberRefParent     = []int{tTypeDef, tTypeRef, tModuleRef, tMethodDef, tTypeSpec}
	ciHasSemantics        = []int{tEvent, tProperty}
	ciMethodDefOrRef      = []int{tMethodDef, tMemberRef}
	ciMemberForwarded     = []int{tField, tMethodDef}
	ciImplementation      = []int{tFile, tAssemblyRef, tExportedType}
	ciCustomAttributeType = []int{-1, -1, tMethodDef, tMemberRef, -1}
	ciResolutionScope     = []int{tModule, tModuleRef, tAssemblyRef, tTypeRef}
	ciTypeOrMethodDef     = []int{tTypeDef, tMethodDef}
)

// col is a column: one of the c* kinds, a table number (a plain index), or
// a coded index.
type col struct {
	kind  int
	coded []int
}

func k(kind int) col    { return col{kind: kind} }
func coded(t []int) col { return col{kind: 0, coded: t} }
func idx(table int) col { return col{kind: table + 1} } // kind > 0: a table index
func u16s(n int) []col  { return repeat(k(cU16), n) }
func u32s(n int) []col  { return repeat(k(cU32), n) }
func repeat(c col, n int) []col {
	out := make([]col, n)
	for i := range out {
		out[i] = c
	}
	return out
}
func cols(parts ...any) []col {
	var out []col
	for _, p := range parts {
		switch p := p.(type) {
		case col:
			out = append(out, p)
		case []col:
			out = append(out, p...)
		}
	}
	return out
}

// schema is the columns of each table.
var schema = [nTables][]col{
	tModule:                 cols(k(cU16), k(cStr), k(cGUID), k(cGUID), k(cGUID)),
	tTypeRef:                cols(coded(ciResolutionScope), k(cStr), k(cStr)),
	tTypeDef:                cols(k(cU32), k(cStr), k(cStr), coded(ciTypeDefOrRef), idx(tField), idx(tMethodDef)),
	tFieldPtr:               cols(idx(tField)),
	tField:                  cols(k(cU16), k(cStr), k(cBlob)),
	tMethodPtr:              cols(idx(tMethodDef)),
	tMethodDef:              cols(k(cU32), k(cU16), k(cU16), k(cStr), k(cBlob), idx(tParam)),
	tParamPtr:               cols(idx(tParam)),
	tParam:                  cols(k(cU16), k(cU16), k(cStr)),
	tInterfaceImpl:          cols(idx(tTypeDef), coded(ciTypeDefOrRef)),
	tMemberRef:              cols(coded(ciMemberRefParent), k(cStr), k(cBlob)),
	tConstant:               cols(k(cU16), coded(ciHasConstant), k(cBlob)),
	tCustomAttribute:        cols(coded(ciHasCustomAttribute), coded(ciCustomAttributeType), k(cBlob)),
	tFieldMarshal:           cols(coded(ciHasFieldMarshal), k(cBlob)),
	tDeclSecurity:           cols(k(cU16), coded(ciHasDeclSecurity), k(cBlob)),
	tClassLayout:            cols(k(cU16), k(cU32), idx(tTypeDef)),
	tFieldLayout:            cols(k(cU32), idx(tField)),
	tStandAloneSig:          cols(k(cBlob)),
	tEventMap:               cols(idx(tTypeDef), idx(tEvent)),
	tEventPtr:               cols(idx(tEvent)),
	tEvent:                  cols(k(cU16), k(cStr), coded(ciTypeDefOrRef)),
	tPropertyMap:            cols(idx(tTypeDef), idx(tProperty)),
	tPropertyPtr:            cols(idx(tProperty)),
	tProperty:               cols(k(cU16), k(cStr), k(cBlob)),
	tMethodSemantics:        cols(k(cU16), idx(tMethodDef), coded(ciHasSemantics)),
	tMethodImpl:             cols(idx(tTypeDef), coded(ciMethodDefOrRef), coded(ciMethodDefOrRef)),
	tModuleRef:              cols(k(cStr)),
	tTypeSpec:               cols(k(cBlob)),
	tImplMap:                cols(k(cU16), coded(ciMemberForwarded), k(cStr), idx(tModuleRef)),
	tFieldRVA:               cols(k(cU32), idx(tField)),
	tENCLog:                 u32s(2),
	tENCMap:                 u32s(1),
	tAssembly:               cols(k(cU32), u16s(4), k(cU32), k(cBlob), k(cStr), k(cStr)),
	tAssemblyProcessor:      u32s(1),
	tAssemblyOS:             u32s(3),
	tAssemblyRef:            cols(u16s(4), k(cU32), k(cBlob), k(cStr), k(cStr), k(cBlob)),
	tAssemblyRefProcessor:   cols(k(cU32), idx(tAssemblyRef)),
	tAssemblyRefOS:          cols(u32s(3), idx(tAssemblyRef)),
	tFile:                   cols(k(cU32), k(cStr), k(cBlob)),
	tExportedType:           cols(k(cU32), k(cU32), k(cStr), k(cStr), coded(ciImplementation)),
	tManifestResource:       cols(k(cU32), k(cU32), k(cStr), coded(ciImplementation)),
	tNestedClass:            cols(idx(tTypeDef), idx(tTypeDef)),
	tGenericParam:           cols(k(cU16), k(cU16), coded(ciTypeOrMethodDef), k(cStr)),
	tMethodSpec:             cols(coded(ciMethodDefOrRef), k(cBlob)),
	tGenericParamConstraint: cols(idx(tGenericParam), coded(ciTypeDefOrRef)),
}

// table is one metadata table: its rows, each a slice of column values.
type table struct {
	rows  int
	width int   // bytes per row
	offs  []int // byte offset of each column in a row
	sizes []int // byte size of each column
	data  []byte
}

// meta is a loaded metadata image.
type meta struct {
	tables  [nTables]table
	strings []byte
	blobs   []byte
}

// get returns column c of row r (1-based) of table t; 0 for a row out of
// range, which a later lookup treats as absent.
func (m *meta) get(t, r, c int) uint32 {
	tb := &m.tables[t]
	if r < 1 || r > tb.rows || c >= len(tb.offs) {
		return 0
	}
	p := tb.data[(r-1)*tb.width+tb.offs[c]:]
	if tb.sizes[c] == 2 {
		return uint32(binary.LittleEndian.Uint16(p))
	}
	return binary.LittleEndian.Uint32(p)
}

// str reads a NUL-terminated string from the #Strings heap.
func (m *meta) str(i uint32) string {
	if int64(i) >= int64(len(m.strings)) {
		return ""
	}
	s := m.strings[i:]
	for j, b := range s {
		if b == 0 {
			return string(s[:j])
		}
	}
	return ""
}

// blob reads a length-prefixed blob from the #Blob heap; nil when it is
// out of bounds.
func (m *meta) blob(i uint32) []byte {
	if int64(i) >= int64(len(m.blobs)) {
		return nil
	}
	b := m.blobs[i:]
	n, used, ok := compressed(b)
	if !ok || uint64(used)+uint64(n) > uint64(len(b)) {
		return nil
	}
	return b[used : used+int(n)]
}

// compressed reads a compressed unsigned integer (II.23.2).
func compressed(b []byte) (v uint32, n int, ok bool) {
	switch {
	case len(b) >= 1 && b[0]&0x80 == 0:
		return uint32(b[0]), 1, true
	case len(b) >= 2 && b[0]&0xC0 == 0x80:
		return uint32(b[0]&0x3F)<<8 | uint32(b[1]), 2, true
	case len(b) >= 4 && b[0]&0xE0 == 0xC0:
		return uint32(b[0]&0x1F)<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3]), 4, true
	}
	return 0, 0, false
}

// decode splits a coded index into its table and row.
func decode(v uint32, tables []int) (t, r int) {
	bits := tagBits(len(tables))
	tag := int(v & (1<<bits - 1))
	if tag >= len(tables) {
		return -1, 0
	}
	return tables[tag], int(v >> bits)
}

func tagBits(n int) uint {
	b := uint(0)
	for 1<<b < n {
		b++
	}
	return b
}

// reader is a cursor over a byte slice whose reads fail once past the end.
type reader struct {
	b   []byte
	off int
	bad bool
}

func (r *reader) at(off int) *reader {
	return &reader{b: r.b, off: off, bad: off < 0 || off > len(r.b)}
}
func (r *reader) take(n int) []byte {
	if r.bad || n < 0 || n > len(r.b)-r.off {
		r.bad = true
		return make([]byte, n&0xFFFF)
	}
	p := r.b[r.off : r.off+n]
	r.off += n
	return p
}
func (r *reader) u16() uint32 { return uint32(binary.LittleEndian.Uint16(r.take(2))) }
func (r *reader) u32() uint32 { return binary.LittleEndian.Uint32(r.take(4)) }
func (r *reader) u64() uint64 { return binary.LittleEndian.Uint64(r.take(8)) }

// loadMeta reads the metadata of a PE file (a .winmd or a .dll).
func loadMeta(file []byte) (*meta, error) {
	r := &reader{b: file}
	if string(r.take(2)) != "MZ" {
		return nil, fmt.Errorf("not a PE file: %w", errMeta)
	}
	pe := int(r.at(0x3C).u32())
	h := r.at(pe)
	if string(h.take(4)) != "PE\x00\x00" {
		return nil, fmt.Errorf("no PE signature: %w", errMeta)
	}
	h.take(2) // machine
	nsec := int(h.u16())
	h.take(12)
	optSize := int(h.u16())
	h.take(2)
	opt := h.off
	magic := h.u16()
	dirs := opt + 96 // PE32: data directories at 96, PE32+ at 112
	if magic == 0x20B {
		dirs = opt + 112
	} else if magic != 0x10B {
		return nil, fmt.Errorf("unknown optional header: %w", errMeta)
	}
	d := r.at(dirs + 14*8) // the CLI header directory
	cliRVA := d.u32()
	secs := opt + optSize
	if h.bad || d.bad {
		return nil, fmt.Errorf("truncated PE header: %w", errMeta)
	}
	// rva maps a relative virtual address to a file offset through the
	// section table.
	rva := func(a uint32) (int, bool) {
		for i := 0; i < nsec; i++ {
			s := r.at(secs + i*40 + 8)
			vsize, vaddr := s.u32(), s.u32()
			rawSize, rawPtr := s.u32(), s.u32()
			if s.bad {
				return 0, false
			}
			size := vsize
			if rawSize < size {
				size = rawSize
			}
			if a >= vaddr && a-vaddr < size {
				return int(rawPtr) + int(a-vaddr), true
			}
		}
		return 0, false
	}
	cli, ok := rva(cliRVA)
	if !ok || cliRVA == 0 {
		return nil, fmt.Errorf("no CLI header: %w", errMeta)
	}
	c := r.at(cli + 8)
	mdRVA, mdSize := c.u32(), c.u32()
	md, ok := rva(mdRVA)
	if c.bad || !ok || md+int(mdSize) > len(file) || md+int(mdSize) < md {
		return nil, fmt.Errorf("no metadata: %w", errMeta)
	}
	root := file[md : md+int(mdSize)]
	return parseRoot(root)
}

// parseRoot reads the metadata root, its streams and the tables.
func parseRoot(root []byte) (*meta, error) {
	r := &reader{b: root}
	if r.u32() != 0x424A5342 {
		return nil, fmt.Errorf("no metadata signature: %w", errMeta)
	}
	r.take(8)
	vlen := int(r.u32())
	r.take(vlen)
	r.take(2)
	nstreams := int(r.u16())
	m := &meta{}
	var tilde []byte
	for i := 0; i < nstreams && !r.bad; i++ {
		off, size := r.u32(), r.u32()
		start := r.off
		name := ""
		for !r.bad {
			b := r.take(1)[0]
			if b == 0 {
				break
			}
			name += string(rune(b))
		}
		r.take((4 - (r.off-start)%4) % 4)
		if uint64(off)+uint64(size) > uint64(len(root)) {
			return nil, fmt.Errorf("stream %s out of bounds: %w", name, errMeta)
		}
		data := root[off : off+size]
		switch name {
		case "#~", "#-":
			tilde = data
		case "#Strings":
			m.strings = data
		case "#Blob":
			m.blobs = data
		}
	}
	if r.bad || tilde == nil {
		return nil, fmt.Errorf("no tables stream: %w", errMeta)
	}
	return m, m.parseTables(tilde)
}

func (m *meta) parseTables(b []byte) error {
	r := &reader{b: b}
	r.take(6)
	heaps := r.take(1)[0]
	r.take(1)
	valid := r.u64()
	r.take(8) // sorted
	var rows [64]int
	for i := 0; i < 64; i++ {
		if valid&(1<<i) != 0 {
			n := r.u32()
			if n > 1<<24 {
				return fmt.Errorf("table %d has %d rows: %w", i, n, errMeta)
			}
			rows[i] = int(n)
			if i >= nTables && n > 0 {
				return fmt.Errorf("unknown table %d: %w", i, errMeta)
			}
		}
	}
	if r.bad {
		return fmt.Errorf("truncated tables header: %w", errMeta)
	}
	size := func(c col) int {
		switch {
		case c.kind == cU16:
			return 2
		case c.kind == cU32:
			return 4
		case c.kind == cStr:
			return 2 + 2*int(heaps&1)
		case c.kind == cGUID:
			return 2 + 2*int(heaps>>1&1)
		case c.kind == cBlob:
			return 2 + 2*int(heaps>>2&1)
		case c.kind > 0:
			if rows[c.kind-1] >= 1<<16 {
				return 4
			}
			return 2
		}
		most := 0
		for _, t := range c.coded {
			if t >= 0 && rows[t] > most {
				most = rows[t]
			}
		}
		if most >= 1<<(16-tagBits(len(c.coded))) {
			return 4
		}
		return 2
	}
	off := r.off
	for t := 0; t < nTables; t++ {
		tb := &m.tables[t]
		tb.rows = rows[t]
		for _, c := range schema[t] {
			s := size(c)
			tb.offs = append(tb.offs, tb.width)
			tb.sizes = append(tb.sizes, s)
			tb.width += s
		}
		n := tb.rows * tb.width
		if n > len(b)-off {
			return fmt.Errorf("table %d out of bounds: %w", t, errMeta)
		}
		tb.data = b[off : off+n]
		off += n
	}
	return nil
}
