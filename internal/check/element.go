// What the solver knows of the elements of a list or an array.
//
// A collection of numbers, Bool or row IDs is an array of them (#at). Of other
// elements, each part that has a term has an array of its own: a number at the
// path /f/n of a record is #el/f/n, the length of a list or a text #el/f#len, or
// #el#len when it is the element itself. So two mentions of g[i].xs.len agree until
// g changes. An array belongs to one version of the variable, and is declared when
// first asked for; a write relates those of the new version to the old ones.
//
// One level is followed. What is in a list in an element (g[0][1], g[0].xs[1].n)
// has no term, and each mention of it is any value of its type.

package check

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/types"
)

// spot is a part of an element of a collection.
type spot struct {
	coll   string     // raw symbol of the collection, in the version it was named in
	elem   types.Type // of its elements
	idx    string     // SMT term of the index
	part   string     // the path in the element: "" for all of it, "/f"
	inside bool       // something in a list there, of which no array tells
}

// field is the field name of what is at s.
func (s *spot) field(name string) *spot {
	in := *s
	in.part += "/" + name
	return &in
}

// contents is what is in the list at s: its elements, and not how many.
func (s *spot) contents() *spot {
	if s == nil {
		return nil
	}
	in := *s
	in.inside = true
	return &in
}

// leaf is a part of an element that has a term, of type t: a number, or the
// length of a list or a text.
type leaf struct {
	path  string
	t     types.Type
	isLen bool
}

// leaves lists those of an element of type t.
func leaves(t types.Type, path string, depth int) []leaf {
	switch u := t.(type) {
	case *types.Record:
		var out []leaf
		for _, f := range u.Fields {
			if depth < keepDepth {
				out = append(out, leaves(f.Type, path+"/"+f.Name, depth+1)...)
			}
		}
		return out
	case *types.Coll:
		if u.Kind != types.KindArray { // the length of an array is in its type
			return []leaf{{path, t, true}}
		}
	case *types.Text:
		return []leaf{{path, t, true}}
	default:
		if scalarSort(t) != "" {
			return []leaf{{path, t, false}}
		}
	}
	return nil
}

// raw is the symbol of the array with this part of the elements of coll.
func (l leaf) raw(coll string) string {
	switch {
	case l.isLen:
		return coll + "#el" + l.path + "#len"
	case l.path == "":
		return coll + "#at" // declared with the collection
	}
	return coll + "#el" + l.path
}

// known reports whether something may be known of the part l in coll.
func (fc *fnCtx) known(coll string, l leaf) bool {
	if !l.isLen && l.path == "" {
		return fc.declared[coll]
	}
	return fc.declared[l.raw(coll)]
}

// array is the term of the array of the part l of the elements of coll.
func (fc *fnCtx) array(coll string, l leaf) string {
	raw := l.raw(coll)
	if !fc.known(coll, l) {
		fc.declared[raw] = true
		sort := "Int"
		if !l.isLen {
			sort = scalarSort(l.t)
		}
		fc.decls = append(fc.decls, fmt.Sprintf("(declare-const %s (Array Int %s))", q(raw), sort))
	}
	return q(raw)
}

// at is the value at s, of type t. A record says what its fields are when asked.
func (fc *fnCtx) at(s *spot, t types.Type) val {
	v := val{t: t}
	if _, isRecord := t.(*types.Record); !isRecord {
		v = fc.freshVal(t)
	}
	v.in, v.declared = s, true
	if ls := leaves(t, s.part, 0); len(ls) == 1 && ls[0].path == s.part && !s.inside {
		term := fmt.Sprintf("(select %s %s)", fc.array(s.coll, ls[0]), s.idx)
		if ls[0].isLen {
			v.len = term
			fc.assume(fmt.Sprintf("(<= 0 %s %d)", term, capOf(t)))
			return v
		}
		v.smt = term
		if it, ok := t.(*types.Int); ok {
			fc.assume(fmt.Sprintf("(<= %s %s %s)", smtInt(it.Lo), term, smtInt(it.Hi)))
		}
	}
	return v
}

// write starts a new version of root after a write through suffix, as rewrite
// does, which put v at the place s in an element, if it is in one.
func (fc *fnCtx) write(root *Var, suffix string, s *spot, v val) (newRaw string) {
	oldRaw := fc.st.ver[root]
	newRaw = fc.rewrite(root, suffix)
	coll, _, inElement := strings.Cut(suffix, "[]")
	if s == nil || !inElement || oldRaw == "" {
		return newRaw
	}
	for _, l := range leaves(s.elem, "", 0) {
		rest, under := strings.CutPrefix(l.path, s.part)
		if s.inside || !under || rest != "" && rest[0] != '/' {
			if fc.known(oldRaw+coll, l) {
				fc.assume(fmt.Sprintf("(= %s %s)", fc.array(newRaw+coll, l), fc.array(oldRaw+coll, l)))
			}
			continue
		}
		at := v
		for _, name := range strings.Split(rest, "/")[1:] {
			r, ok := at.t.(*types.Record)
			if !ok {
				at = bad()
				break
			}
			ft, _ := r.Field(name)
			at = fc.field(at, name, ft)
		}
		if at.t == invalid { // the error was reported: any value of its type
			at = val{t: l.t}
		}
		fc.assume(fmt.Sprintf("(= %s (store %s %s %s))", fc.array(newRaw+coll, l), fc.array(oldRaw+coll, l), s.idx, fc.termOf(at)))
	}
	return newRaw
}

// changed starts a new version of root after a write through suffix, at s when that
// is in an element, and gives what is there now: any value of type t.
func (fc *fnCtx) changed(root *Var, suffix string, s *spot, t types.Type) val {
	switch {
	case fieldPath(suffix):
		v := fc.symVal(fc.rewrite(root, suffix)+suffix, t)
		v.root = root
		return v
	case s == nil || s.inside:
		fc.write(root, suffix, s, val{})
		return fc.freshVal(t)
	}
	v := fc.freshPlace(t)
	fc.write(root, suffix, s, v)
	return v
}
