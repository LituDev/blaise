// Type parameters inside types: finding them, learning what they are, and
// putting that in their place.

package check

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// parts are the types t is made of directly, where a type parameter can be.
func parts(t types.Type) []types.Type {
	switch t := t.(type) {
	case *types.Optional:
		return []types.Type{t.Elem}
	case *types.Coll:
		return []types.Type{t.Elem}
	case *types.Chan:
		return []types.Type{t.Elem}
	case *types.Func:
		all := append(slices.Clone(t.Params), t.Result)
		if t.Err != nil {
			all = append(all, t.Err)
		}
		return all
	}
	if m := types.MadeOf(t); m != nil {
		return m.Args
	}
	return nil
}

// eachParam calls f for every type parameter in t.
func eachParam(t types.Type, f func(*types.Record)) {
	if r, ok := t.(*types.Record); ok && r.Param {
		f(r)
	}
	if r := capParam(t); r != nil {
		f(r)
	}
	for _, p := range parts(t) {
		eachParam(p, f)
	}
}

// capParam is the capacity parameter t has as its own, or nil.
func capParam(t types.Type) *types.Record {
	switch t := t.(type) {
	case *types.Size:
		return t.Of
	case *types.Coll:
		return t.CapOf
	case *types.Text:
		return t.MaxOf
	case *types.Chan:
		return t.CapOf
	case *types.Enum:
		return t.ParamOf
	}
	return nil
}

func isFuncType(t types.Type) bool {
	_, ok := t.(*types.Func)
	return ok
}

func mentions(t types.Type, r *types.Record) bool {
	yes := false
	eachParam(t, func(p *types.Record) { yes = yes || p == r })
	return yes
}

// unknown reports whether t has a type parameter not found yet.
func unknown(t types.Type, found map[*types.Record]types.Type) bool {
	yes := false
	eachParam(t, func(r *types.Record) { yes = yes || found[r] == nil })
	return yes
}

// learn finds the type parameters of want in the type t given for it. What
// does not fit is left for the check of the argument to report.
func learn(want, t types.Type, found map[*types.Record]types.Type) {
	if t == nil || t == types.Type(invalid) {
		return
	}
	switch w := want.(type) {
	case *types.Record:
		if w.Param {
			if found[w] == nil {
				found[w] = t
			}
			return
		}
		learnArgs(w, t, found)
	case *types.Enum:
		if e, ok := t.(*types.Enum); ok && w.ParamOf != nil && found[w.ParamOf] == nil {
			found[w.ParamOf] = e
		}
		learnArgs(w, t, found)
	case *types.Optional:
		if o, ok := t.(*types.Optional); ok {
			t = o.Elem
		}
		learn(w.Elem, t, found)
	case *types.Coll:
		switch t := t.(type) {
		case *types.Coll:
			learn(w.Elem, t.Elem, found)
			if !t.Grow {
				learnSize(w.CapOf, t.Cap, t.CapOf, found)
			}
		case *types.Text:
			learn(w.Elem, types.Named("U8"), found)
		}
	case *types.Chan:
		if h, ok := t.(*types.Chan); ok {
			learn(w.Elem, h.Elem, found)
			learnSize(w.CapOf, h.Cap, h.CapOf, found)
		}
	case *types.Text:
		if t, ok := t.(*types.Text); ok {
			learnSize(w.MaxOf, t.Max, t.MaxOf, found)
		}
	case *types.Size:
		if t, ok := t.(*types.Size); ok {
			learnSize(w.Of, t.N, t.Of, found)
		}
	}
}

func learnSize(r *types.Record, n int64, of *types.Record, found map[*types.Record]types.Type) {
	if r != nil && found[r] == nil {
		found[r] = &types.Size{N: n, Of: of}
	}
}

// learnArgs is learn for a type made of a generic one, as t may be too.
func learnArgs(want, t types.Type, found map[*types.Record]types.Type) {
	if o, ok := t.(*types.Optional); ok {
		t = o.Elem
	}
	w, g := types.MadeOf(want), types.MadeOf(t)
	if w == nil || g == nil || w.Of == nil || w.Of != g.Of {
		return
	}
	for i, a := range w.Args {
		learn(a, g.Args[i], found)
	}
}

// subst is t with its type parameters replaced by what they were found to be.
func (fc *fnCtx) subst(t types.Type, found map[*types.Record]types.Type) types.Type {
	if m := types.MadeOf(t); m != nil && m.Of != nil {
		var with []types.Type
		for _, a := range m.Args {
			with = append(with, fc.subst(a, found))
		}
		if made := fc.c.makeType(fc.x, ast.Span{}, fc.c.typeGens[m.Of], with); made != nil {
			return made
		}
		return invalid
	}
	switch t := t.(type) {
	case *types.Record:
		if f := found[t]; f != nil {
			return f
		}
	case *types.Enum:
		if e := found[t.ParamOf]; t.ParamOf != nil && e != nil {
			return e
		}
	case *types.Size:
		n, of := sizeFor(t.N, t.Of, found)
		return &types.Size{N: n, Of: of}
	case *types.Text:
		n, of := sizeFor(t.Max, t.MaxOf, found)
		return &types.Text{Max: n, MaxOf: of}
	case *types.Optional:
		return &types.Optional{Elem: fc.subst(t.Elem, found)}
	case *types.Coll:
		c := *t
		c.Elem = fc.subst(t.Elem, found)
		c.Cap, c.CapOf = sizeFor(t.Cap, t.CapOf, found)
		return &c
	case *types.Chan:
		c := *t
		c.Elem = fc.subst(t.Elem, found)
		c.Cap, c.CapOf = sizeFor(t.Cap, t.CapOf, found)
		return &c
	case *types.Func:
		f := &types.Func{Result: fc.subst(t.Result, found)}
		if t.Err != nil {
			f.Err, _ = fc.subst(t.Err, found).(*types.Enum)
		}
		for _, p := range t.Params {
			f.Params = append(f.Params, fc.subst(p, found))
		}
		return f
	}
	return t
}

func sizeFor(n int64, of *types.Record, found map[*types.Record]types.Type) (int64, *types.Record) {
	if s, ok := found[of].(*types.Size); ok && of != nil {
		return s.N, s.Of
	}
	return n, of
}

func funcType(f *Func) *types.Func {
	t := &types.Func{Result: f.Result, Err: f.Err}
	for _, p := range f.Params[:len(f.Params)-len(f.caps)] {
		t.Params = append(t.Params, p.Type)
	}
	return t
}

// serves reports whether f can be called as a want: it takes what want does
// or a wider range of integers, and gives what want does or a narrower one.
func serves(f *Func, want *types.Func) bool {
	fits := func(from, to types.Type) bool {
		a, ok1 := from.(*types.Int)
		b, ok2 := to.(*types.Int)
		if ok1 && ok2 {
			return a.Mode == b.Mode && b.Contains(a)
		}
		return types.Identical(from, to)
	}
	for i, p := range f.Params[:len(f.Params)-len(f.caps)] {
		if !fits(want.Params[i], p.Type) {
			return false
		}
	}
	return f.Err == want.Err && fits(f.Result, want.Result)
}

// isPlain reports whether a type parameter may stand for t. What has one
// owner, or is only lent, does not behave as a value the body can copy.
func isPlain(t types.Type) bool {
	switch t.(type) {
	case *types.Capability, *types.View, *types.Table, *types.Callback, *types.Result:
		return false
	}
	return t != types.Type(types.Unit) && !types.Lent(t) && !holdsTask(t) && !holdsGrow(t) && !holdsOwned(t)
}
