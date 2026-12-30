package check

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/types"
)

// Writing part of a variable gives the whole variable a new SMT version
// (newVersion). Without more, everything known about the parts that did not
// change would be lost: after buf[0] = 1 the solver would no longer know
// buf.len, and after p.n = 3 nothing about p.data. rewrite carries those
// facts across.
//
// A place suffix (see place) says which part is written:
//
//	""         the variable itself; nothing is kept
//	"/f/g"     a field path; every other field is kept
//	"/f[]"     the elements of the collection at /f ("[]" for the variable
//	           itself); its length and every other field are kept
//	           (a field of an element, or an element of one, writes the
//	           elements too: write says what it leaves of them)
//	"-"        something the checker cannot name; nothing is kept
//
// keepDepth bounds the walk through nested records, so a wide record type
// costs a fixed number of facts per write.
const keepDepth = 6

// elemSuffix is the suffix of an element of the collection at base. One of a
// collection in an element writes that element.
func elemSuffix(base string) string {
	if !fieldPath(base) {
		return base
	}
	return base + "[]"
}

// fieldPath reports whether suffix names a field path (or the variable
// itself), whose symbols are stable.
func fieldPath(suffix string) bool {
	return suffix != "-" && !strings.Contains(suffix, "[]")
}

// rewrite starts a new version of root after a write through suffix and
// assumes that every part the write cannot change is unchanged. It returns
// the raw symbol of the new version.
func (fc *fnCtx) rewrite(root *Var, suffix string) (newRaw string) {
	oldRaw := fc.st.ver[root]
	fc.newVersion(root)
	newRaw = fc.st.ver[root]
	if suffix == "" || suffix == "-" || oldRaw == "" {
		return newRaw
	}
	fc.keepParts(root.Type, oldRaw, newRaw, "", suffix, 0)
	return newRaw
}

// keepParts relates the old and new symbols of the part at path, of type t, but
// for what a write through suffix changes: that part, or the elements there.
func (fc *fnCtx) keepParts(t types.Type, oldRaw, newRaw, path, suffix string, depth int) {
	if path == suffix || depth > keepDepth {
		return
	}
	switch u := t.(type) {
	case *types.Record:
		for _, f := range u.Fields {
			fc.keepParts(f.Type, oldRaw, newRaw, path+"/"+f.Name, suffix, depth+1)
		}
		return
	case *types.View:
		fc.keepParts(u.Table.Row, oldRaw, newRaw, path, suffix, depth)
		return
	case *types.Capability:
		return
	}
	o := fc.symVal(oldRaw+path, t)
	n := fc.symVal(newRaw+path, t)
	eq := func(a, b string) {
		if a != "" && b != "" {
			fc.assume(fmt.Sprintf("(= %s %s)", a, b))
		}
	}
	eq(o.smt, n.smt)
	eq(o.len, n.len)
	eq(o.some, n.some)
	if path+"[]" == suffix {
		return
	}
	eq(o.elems, n.elems)
	if c, ok := t.(*types.Coll); ok && scalarSort(c.Elem) == "" {
		for _, l := range leaves(c.Elem, "", 0) {
			if fc.known(oldRaw+path, l) {
				eq(fc.array(oldRaw+path, l), fc.array(newRaw+path, l))
			}
		}
	}
}
