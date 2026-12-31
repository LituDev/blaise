// The methods that change a list where it is, and append on a text (spec 4.3).
//
// What the solver knows of them is the length. A method starts a new version of
// the list, whose elements are unknown, and says how long it is: longer by what
// was added, or as long as before when there was no room, as each is all or
// nothing.

package check

import (
	"fmt"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// listMethods are these methods, with the labels of what they take.
var listMethods = map[string][]string{
	"push": {"value"}, "pop": nil, "append": {"items"}, "append_back": {"distance", "count"},
	"append_filled": {"value", "count"},
	"truncate":      {"len"}, "reserve": {"count"},
}

// maxU64 is the largest count a size_t holds.
const maxU64 = "18446744073709551615"

// grown is the list or the text that one of these methods is called on.
type grown struct {
	fc     *fnCtx
	root   *Var
	suffix string
	was    val // before the call
}

// rewritten starts the new version, and gives the solver's term of its length.
func (g *grown) rewritten() string {
	return g.fc.changed(g.root, g.suffix, g.was.in, g.was.t).len
}

// adding is the result of a method that adds n elements, or fails and adds none.
// A bounded list fails only when they do not fit.
func (g *grown) adding(n string) val {
	full, bound := FullEnum, true
	if ct, ok := g.was.t.(*types.Coll); ok {
		full, bound = fullOf(ct)
	}
	r := val{t: &types.Result{Val: types.Unit, Err: full}}
	before, after := g.was.len, g.rewritten()
	r.okFacts = []string{fmt.Sprintf("(= %s (+ %s %s))", after, before, n)}
	r.errFacts = []string{fmt.Sprintf("(= %s %s)", after, before)}
	if bound {
		r.errFacts = append(r.errFacts, fmt.Sprintf("(> (+ %s %s) %d)", before, n, capOf(g.was.t)))
	}
	return r
}

// popped is the result of pop: the last element, present unless there was none.
func (g *grown) popped(elem types.Type) val {
	before, after := g.was.len, g.rewritten()
	r := g.fc.freshVal(elem)
	r.t = &types.Optional{Elem: elem}
	r.some = g.fc.freshBool()
	g.fc.assume(fmt.Sprintf("(= %s (> %s 0))", r.some, before))
	r.okFacts = []string{fmt.Sprintf("(= %s (- %s 1))", after, before)}
	r.errFacts = []string{fmt.Sprintf("(= %s 0)", before), fmt.Sprintf("(= %s 0)", after)}
	return r
}

// lasting says that the list now has n elements.
func (g *grown) lasting(n string) {
	g.fc.assume(fmt.Sprintf("(= %s %s)", g.rewritten(), n))
}

// listMethod checks a call of one of listMethods.
func (fc *fnCtx) listMethod(e *ast.Call, f *ast.Member, info *CallInfo) val {
	name := f.Name.Name
	g := &grown{fc: fc}
	g.root, g.was, g.suffix = fc.growPlace(f)
	if g.root == nil {
		return fc.skipArgs(e)
	}
	ct, isColl := g.was.t.(*types.Coll)
	isList := isColl && ct.Kind == types.KindList
	labels, kind, hint := listMethods[name], "list.", ""
	has := isList
	switch name {
	case "push", "pop":
		has = isColl && ct.Kind != types.KindArray
	case "append":
		if isText(g.was.t) {
			has, labels, kind = true, []string{"text"}, "text."
		}
	case "reserve":
		has, hint = isList && types.Growable(ct), "; it is for a growable list"
	}
	if !has {
		if g.was.t != invalid || name == "push" || name == "pop" {
			fc.errorf(diag.CheckUnknown, f.Name.Span, "%s has no member %s%s", g.was.t, name, hint)
		}
		return fc.skipArgs(e)
	}
	g.was.len = fc.lenOf(g.was)
	if name == "pop" && !fc.noArgs(e, name) {
		return bad()
	}
	args, ok := fc.matchArgs(e, name, labels, true)
	if !ok {
		return fc.skipArgs(e)
	}
	// Like an inout argument, the list is the one that the arguments leave.
	held := heldPlaces{}
	held.hold(fc, 0, f.X, g.root)
	ran := func() {
		if held[0].changed(fc) {
			_, g.was, _ = fc.place(f.X, false)
			g.was.len = fc.lenOf(g.was)
		}
	}
	info.Builtin = kind + name
	info.Args = args
	switch name {
	case "push":
		fc.value(args[0], ct.Elem)
		fc.moveFrom(args[0])
		ran()
		return g.adding("1")
	case "pop":
		return g.popped(ct.Elem)
	case "append":
		var v val
		if isList {
			v = fc.appended(args[0], ct)
		} else if v = fc.value(args[0], nil); !isText(v.t) {
			v = fc.unfit(args[0], v, "append takes Text")
		}
		if v.t == invalid {
			return v
		}
		n := fc.lenOf(v)
		ran()
		return g.adding(n)
	}
	if name == "append_filled" {
		if isOwnedT(ct.Elem) {
			fc.errorf(diag.CheckType, f.Name.Span, "append_filled copies its value, and %s is an owned handle", ct.Elem)
			return bad()
		}
		fc.value(args[0], ct.Elem)
		args = args[1:]
	}
	// The others take numbers. The C++ has them as a size_t, where one past U64
	// would wrap: append_back would add a few where the proof saw Full.
	ns := make([]val, len(args))
	for i, a := range args {
		ns[i] = fc.quantity(a)
	}
	ran()
	for i, n := range ns {
		if _, ok := isInt(n.t); !ok {
			takes := " takes an integer"
			if len(ns) > 1 {
				takes = " takes integers"
			}
			return fc.unfit(args[i], n, "%s", name+takes)
		}
	}
	if name == "append_back" && isOwnedT(ct.Elem) {
		fc.errorf(diag.CheckType, f.Name.Span, "append_back copies elements, and %s is an owned handle", ct.Elem)
		return bad()
	}
	last, list := exprString(args[len(args)-1]), exprString(f.X)
	n := ns[len(ns)-1]
	goal, expected := "(<= 0 %[1]s "+maxU64+")", fmt.Sprintf("0 <= %s <= %s", last, maxU64)
	about := []val{n, g.was, ns[0]}
	switch name {
	case "truncate":
		goal = "(<= 0 %[1]s %[2]s)"
		expected = fmt.Sprintf("0 <= %s <= %s.len", last, list)
	case "append_back":
		// The distance reaches back into what is there.
		goal = "(and (<= 1 %[3]s %[2]s) " + goal + ")"
		expected = fmt.Sprintf("1 <= %s <= %s.len and %s", exprString(args[0]), list, expected)
	}
	fc.owe(diag.ProveRequires, e.Span, "precondition of "+name+" not proven", expected, goal, about...)
	switch name {
	case "append_back", "append_filled":
		return g.adding(fc.termOf(n))
	case "truncate":
		g.lasting(fc.termOf(n))
		return val{t: types.Unit}
	}
	// reserve makes room and changes nothing that can be read, but the storage may
	// move, so it is a change like any other.
	g.lasting(g.was.len)
	full, _ := fullOf(ct)
	return val{t: &types.Result{Val: types.Unit, Err: full}}
}

// appended checks what is appended to a list of type ct: a list or an array of the
// same elements, often a part of one, which may be the list itself, or for bytes a
// text. It is emitted as one copy.
func (fc *fnCtx) appended(a ast.Expr, ct *types.Coll) val {
	frame := fc.frame
	v := fc.value(a, nil)
	if _, ok := ast.Unparen(a).(*ast.Slice); ok {
		fc.frame = frame // copied from its base, with no list in between
	}
	if isText(v.t) && isU8(ct.Elem) {
		return v // its bytes
	}
	st, ok := v.t.(*types.Coll)
	if !ok || (st.Kind != types.KindList && st.Kind != types.KindArray) || !types.Alike(st.Elem, ct.Elem) {
		return fc.unfit(a, v, "append to %s takes a List or an Array of %s", ct, ct.Elem)
	}
	if isOwnedT(ct.Elem) {
		fc.errorf(diag.CheckType, a.ExprSpan(), "append copies its elements, and %s is an owned handle", ct.Elem)
		return bad()
	}
	return v
}
