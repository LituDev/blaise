// Drafting from Win32 metadata (Windows.Win32.winmd): the functions are
// P/Invoke methods of static `Apis` classes, handle and BOOL types are
// typedef structs marked NativeTypedef, and RAIIFree names the function that
// releases a handle. They are turned into the same functions and typedefs
// as a header read through Clang, and drafted the same way.

package cimport

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// Attribute names of the Win32 metadata (Windows.Win32.Foundation.Metadata).
const (
	attrNativeTypedef = "NativeTypedefAttribute"
	attrRAIIFree      = "RAIIFreeAttribute"
	attrConst         = "ConstAttribute"
	attrDocumentation = "DocumentationAttribute"
)

// Param flags (II.23.1.13).
const (
	paramIn  = 0x1
	paramOut = 0x2
)

// GenerateWinmd drafts a contract for the functions of the metadata file
// path that o.Match selects. Links default to the DLLs they come from, and
// the header to windows.h.
func GenerateWinmd(o Options, path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	fns, res, owned, dlls, err := readWinmd(b, matchesOf(o))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if len(fns) == 0 {
		return "", fmt.Errorf("%s has no function matching %s", path, strings.Join(matchesOf(o), ", "))
	}
	o.Windows = true
	if o.Header == "" {
		o.Header = "windows.h"
	}
	if len(o.Links) == 0 {
		o.Links = dlls
	}
	if o.Owned == nil {
		o.Owned = map[string]string{}
	}
	for t, rel := range owned {
		if _, ok := o.Owned[t]; !ok {
			o.Owned[t] = rel
		}
	}
	return Draft(o, fns, res)
}

// readWinmd reads the functions that match one of filters, what each type
// they use resolves to, the handle types the functions release, and the
// DLLs they come from.
func readWinmd(file []byte, filters []string) (fns []*cfunc, res, owned map[string]string, dlls []string, err error) {
	m, err := loadMeta(file)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	w := &winmd{m: m, attrs: m.attrs(), used: map[string]bool{}, dllOf: map[int]string{}}
	for im := 1; im <= m.tables[tImplMap].rows; im++ {
		if t, r := decode(m.get(tImplMap, im, 1), ciMemberForwarded); t == tMethodDef {
			dll := strings.ToLower(m.str(m.get(tModuleRef, int(m.get(tImplMap, im, 3)), 0)))
			w.dllOf[r] = strings.TrimSuffix(dll, ".dll")
		}
	}
	fns, dlls, err = w.functions(filters)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	res, owned, err = w.types()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return fns, res, owned, dlls, nil
}

// winmd reads functions and types out of loaded Win32 metadata.
type winmd struct {
	m     *meta
	attrs map[uint32][]attr
	used  map[string]bool // the types the functions read so far name
	dllOf map[int]string  // method row -> the DLL its P/Invoke entry names
}

// listEnd is where the list that column c of row r of table t starts
// ends: where the next row's list starts, or past the last of total rows.
func (w *winmd) listEnd(t, r, c, total int) int {
	if r < w.m.tables[t].rows {
		if e := int(w.m.get(t, r+1, c)); e <= total+1 {
			return e
		}
	}
	return total + 1
}

// functions reads the P/Invoke methods of every Apis class that match one
// of filters, the first of each name only.
func (w *winmd) functions(filters []string) (fns []*cfunc, dlls []string, err error) {
	m := w.m
	seenFn := map[string]bool{}
	seenDLL := map[string]bool{}
	nMethods := m.tables[tMethodDef].rows
	for td := 1; td <= m.tables[tTypeDef].rows; td++ {
		if m.str(m.get(tTypeDef, td, 1)) != "Apis" {
			continue
		}
		for md := max(int(m.get(tTypeDef, td, 5)), 1); md < w.listEnd(tTypeDef, td, 5, nMethods); md++ {
			name := m.str(m.get(tMethodDef, md, 3))
			if seenFn[name] || !matchAny(filters, name) {
				continue
			}
			f, err := w.method(md, name)
			if err != nil {
				return nil, nil, err
			}
			if dll := w.dllOf[md]; dll != "" && !seenDLL[dll] {
				seenDLL[dll] = true
				dlls = append(dlls, dll)
			}
			seenFn[name] = true
			fns = append(fns, f)
		}
	}
	sort.Strings(dlls)
	return fns, dlls, nil
}

// method reads method row md: its signature, its parameters' names,
// directions and constness, and its documentation link.
func (w *winmd) method(md int, name string) (*cfunc, error) {
	m := w.m
	ret, ps, err := m.methodSig(m.blob(m.get(tMethodDef, md, 4)))
	if err != nil {
		return nil, fmt.Errorf("method %s: %w", name, err)
	}
	f := &cfunc{Name: name, Dirs: map[string]string{}}
	names := make([]string, len(ps))
	consts := make([]bool, len(ps))
	// Parameter rows by sequence: 0 is the result, i the i-th parameter.
	for pr := max(int(m.get(tMethodDef, md, 5)), 1); pr < w.listEnd(tMethodDef, md, 5, m.tables[tParam].rows); pr++ {
		seq := int(m.get(tParam, pr, 1))
		if seq < 1 || seq > len(ps) {
			continue
		}
		n := m.str(m.get(tParam, pr, 2))
		names[seq-1] = n
		switch flags := m.get(tParam, pr, 0); {
		case flags&paramIn != 0 && flags&paramOut != 0:
			f.Dirs[n] = "in,out"
		case flags&paramOut != 0:
			f.Dirs[n] = "out"
		case flags&paramIn != 0:
			f.Dirs[n] = "in"
		}
		for _, a := range w.attrs[hasAttr(tParam, pr)] {
			consts[seq-1] = consts[seq-1] || a.name == attrConst
		}
	}
	var why string
	if f.Ret, why = w.spell(ret, false); why != "" {
		f.Skip = "returns " + why
	}
	for i, p := range ps {
		t, why := w.spell(p, consts[i])
		if why != "" && f.Skip == "" {
			f.Skip = fmt.Sprintf("parameter %s is %s", names[i], why)
		}
		f.Params = append(f.Params, cparam{Name: names[i], Type: t})
	}
	for _, a := range w.attrs[hasAttr(tMethodDef, md)] {
		if a.name == attrDocumentation && len(a.args) == 1 && a.args[0] != "" {
			f.Doc = "See " + a.args[0] + "."
		}
	}
	return f, nil
}

// spell is the C spelling of a signature type: a builtin, or the name of a
// type that types() resolves; or why it has none.
func (w *winmd) spell(t sigType, isConst bool) (spelled, why string) {
	if t.unknown != "" {
		return "", t.unknown
	}
	base := primC[t.elem]
	if t.elem == etValueType || t.elem == etClass {
		if t.ns == "System" {
			return "", "a .NET type (System." + t.name + ")"
		}
		base = t.name
		w.used[t.name] = true
	}
	if base == "" {
		return "", "an unknown element type"
	}
	if isConst {
		base = "const " + base
	}
	return base + strings.Repeat("*", t.ptrs), ""
}

// types resolves the types the functions use: a typedef struct to its one
// field, an enum to its underlying integer, another struct to a struct;
// and notes the handle types RAIIFree names a release function for.
func (w *winmd) types() (res, owned map[string]string, err error) {
	m := w.m
	res = map[string]string{}
	owned = map[string]string{}
	for td := 1; td <= m.tables[tTypeDef].rows; td++ {
		name := m.str(m.get(tTypeDef, td, 1))
		if !w.used[name] {
			continue
		}
		_, extends := m.typeName(decode(m.get(tTypeDef, td, 3), ciTypeDefOrRef))
		typedef := false
		for _, a := range w.attrs[hasAttr(tTypeDef, td)] {
			switch {
			case a.name == attrNativeTypedef:
				typedef = true
			case a.name == attrRAIIFree && len(a.args) == 1 && a.args[0] != "":
				owned[name] = a.args[0]
			}
		}
		field, found, err := w.firstField(td)
		if err != nil {
			return nil, nil, fmt.Errorf("type %s: %w", name, err)
		}
		switch {
		case (typedef || extends == "Enum") && found && field.unknown == "" && primC[field.elem] != "":
			c := primC[field.elem]
			if typedef && (field.elem == etI || field.elem == etU) && field.ptrs == 0 {
				c = "void*" // a handle: an opaque pointer, not a number
			}
			res[name] = c + strings.Repeat("*", field.ptrs)
		case extends == "ValueType":
			res[name] = "struct " + name
		}
	}
	return res, owned, nil
}

// firstField reads the type of the first instance field of type row td:
// a typedef's value, or an enum's value__.
func (w *winmd) firstField(td int) (sigType, bool, error) {
	m := w.m
	for fd := max(int(m.get(tTypeDef, td, 4)), 1); fd < w.listEnd(tTypeDef, td, 4, m.tables[tField].rows); fd++ {
		if m.get(tField, fd, 0)&0x10 != 0 { // static: an enum's constants
			continue
		}
		t, err := m.fieldSig(m.blob(m.get(tField, fd, 2)))
		return t, err == nil, err
	}
	return sigType{}, false, nil
}

// primC is the C spelling of each primitive element type on Windows.
var primC = map[byte]string{
	etVoid:    "void",
	etBoolean: "bool",
	etChar:    "unsigned short", // WCHAR
	etI1:      "signed char",
	etU1:      "unsigned char",
	etI2:      "short",
	etU2:      "unsigned short",
	etI4:      "int",
	etU4:      "unsigned int",
	etI8:      "long long",
	etU8:      "unsigned long long",
	etR4:      "float",
	etR8:      "double",
	etI:       "long long", // INT_PTR on 64-bit Windows
	etU:       "unsigned long long",
}

func matchAny(filters []string, name string) bool {
	for _, f := range filters {
		if matches(f, name) {
			return true
		}
	}
	return false
}
