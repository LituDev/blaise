// Generic functions (spec 7.4): `fn sort_by[T](xs: inout View[T], before:
// fn(T, T) -> Bool)`. A function is generic when it has type parameters or a
// parameter that takes a function.
//
// Its body is checked once for every type at the same time, with each type
// parameter a record nothing is known of and each function parameter a
// function of which only the signature is known: a mistake is reported where
// it is, whoever calls the function. Each set of types and functions it is
// called with then makes an instance: a copy of the declaration in which the
// parameters are bound, checked and compiled as if it had been written out.
// The C++ compiler sees direct calls only, which it may inline.

package check

import (
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// Gen is what a generic function has beyond a Func, which is itself the body
// checked for every type at once and is never emitted.
type Gen struct {
	Types []*types.Record
	// Params are all the parameters, those that take a function included:
	// their Type is a *types.Func. Func.Params leaves these out.
	Params []*Param
	funcs  []*Func // what stands for each function parameter in the body
	insts  map[string]*Func
	broken bool // the declaration or the body has errors: no instance is checked
}

// maxNesting bounds instances made by instances: a function that calls
// itself with a larger type each time would have no end of them.
const maxNesting = 16

func isGeneric(d *ast.FnDecl) bool {
	return len(d.Types) > 0 || slices.ContainsFunc(d.Params, takesFunc)
}

func takesFunc(p ast.Param) bool {
	_, ok := p.Type.(*ast.FnType)
	return ok
}

// ctx is where the names of f's declaration and body are looked up.
func (f *Func) ctx() ctx { return ctx{f.Mod, f.File, f.bound} }

// allParams are the parameters as a call writes them.
func (f *Func) allParams() []*Param {
	if f.Gen != nil {
		return f.Gen.Params
	}
	return f.Params
}

// symbol names f apart from every other function, for the solver.
func (f *Func) symbol() string {
	s := f.Mod.Name + "." + f.Name
	if f.Inst > 0 {
		s += fmt.Sprintf("#%d", f.Inst)
	}
	return s
}

// ---------------------------------------------------------------- declarations

// genericSignature resolves the declaration of a generic function.
func (c *checker) genericSignature(fn *Func) {
	mark := len(c.diags.Items)
	d := fn.Decl
	fn.bound = map[string]Object{}
	fn.Gen.insts = map[string]*Func{}
	if fn.Mod.Foreign != nil {
		c.errorf(diag.CheckGeneric, fn.File, d.Name.Span, "a foreign function is not generic: a contract states what one C function takes")
	}
	fn.Gen.Types = c.typeParams(ctx{m: fn.Mod, f: fn.File}, d.Types, fn.bound)
	c.signature(fn)
	fn.Gen.broken = len(c.diags.Items) > mark
	if fn.Gen.broken {
		return
	}
	for i, r := range fn.Gen.Types {
		if !mentions(fn.Result, r) && (fn.Err == nil || !mentions(fn.Err, r)) && !slices.ContainsFunc(fn.Gen.Params, func(p *Param) bool { return mentions(p.Type, r) }) {
			c.errorf(diag.CheckGeneric, fn.File, d.Types[i].Span, "neither a parameter nor the result of %s has %s in its type, so no call can say what it is", fn.Name, r.Name)
		}
	}
	fn.Gen.broken = len(c.diags.Items) > mark
}

// samples are the capacities a generic declaration is checked with, one for
// each capacity parameter: primes, so that none is another by accident. What
// is proven for them is proven again for those each use has.
var samples = []int64{61, 67, 71, 73, 79, 83, 89, 97}

// typeParams declares the type parameters of a function or a type in bound.
func (c *checker) typeParams(x ctx, names []ast.TypeParam, bound map[string]Object) []*types.Record {
	var out []*types.Record
	sizes := 0
	for _, t := range names {
		switch {
		case t.Name[0] < 'A' || t.Name[0] > 'Z':
			c.errorf(diag.CheckGeneric, x.f, t.Span, "type parameter %s starts with a capital, as a type does", t.Name)
		case bound[t.Name] != nil:
			c.errorf(diag.CheckGeneric, x.f, t.Span, "type parameter %s is declared twice", t.Name)
		case builtinTypes[t.Name] || c.lookup(x, t.Name) != nil:
			c.errorf(diag.CheckGeneric, x.f, t.Span, "%s already names something here; give the type parameter another name", t.Name)
		}
		r := &types.Record{Name: t.Name, Param: true}
		if t.Max {
			r.Sample = samples[sizes%len(samples)]
			sizes++
		}
		for _, b := range t.Bounds {
			has, ok := types.Bounds[b.Name]
			if !ok {
				c.errorf(diag.CheckGeneric, x.f, b.Span, "%s is not what a type can be asked to have", b.Name).Expected = "Equal, Ordered, Number, Key or Error"
			}
			r.Has |= has
		}
		out = append(out, r)
		bound[t.Name] = binding(r, asItself(r))
	}
	return out
}

// asItself is what r stands for in its own declaration.
func asItself(r *types.Record) types.Type {
	if r.Sample > 0 {
		return &types.Size{N: r.Sample, Of: r}
	}
	if r.Has&types.Fails != 0 {
		if r.AsError == nil {
			r.AsError = &types.Enum{Name: r.Name, IsError: true, ParamOf: r}
		}
		return r.AsError
	}
	return r
}

// isItself reports whether t is what r stands for in its own declaration.
func isItself(t types.Type, r *types.Record) bool {
	if s, ok := t.(*types.Size); ok {
		return s.Of == r
	}
	if e, ok := t.(*types.Enum); ok {
		return e.ParamOf == r
	}
	return t == types.Type(r)
}

// binding is what the name of r means where it stands for t.
func binding(r *types.Record, t types.Type) Object {
	if s, ok := t.(*types.Size); ok {
		return &Const{Name: r.Name, Type: types.NewInt(s.N, s.N), Int: big.NewInt(s.N), Param: s.Of, state: 2}
	}
	return &TypeObj{T: t}
}

// standsFor says why r cannot stand for t, or "".
func standsFor(r *types.Record, t types.Type) string {
	_, isSize := t.(*types.Size)
	switch {
	case isSize != (r.Sample > 0):
		if isSize {
			return "it is a type, not a capacity"
		}
		return "it is a capacity, written max 8"
	case !isPlain(t):
		return "a type parameter stands for a value that can be copied and kept"
	case !types.Satisfies(t, r.Has):
		var names []string
		for _, n := range []string{"Equal", "Ordered", "Number", "Key", "Error"} {
			if b := types.Bounds[n]; r.Has&b == b && !types.Satisfies(t, b) {
				names = append(names, n)
			}
		}
		return "it is not " + strings.Join(names, " or ")
	}
	return ""
}

// funcParam resolves the parameter p of fn that takes a function.
func (c *checker) funcParam(fn *Func, p ast.Param) *types.Func {
	ft := p.Type.(*ast.FnType)
	x := fn.ctx()
	if p.Mode != ast.ModeLet {
		c.errorf(diag.CheckGeneric, fn.File, p.Name.Span, "a function is passed with the default convention")
	}
	t := &types.Func{Result: types.Unit}
	for _, a := range ft.Params {
		c.viewOK = true
		t.Params = append(t.Params, c.resolveType(x, a))
		c.viewOK = false
	}
	if ft.Result != nil {
		t.Result = c.resolveType(x, ft.Result)
	}
	if ft.Error != nil {
		e, ok := c.resolveType(x, ft.Error).(*types.Enum)
		if !ok || !e.IsError {
			c.errorf(diag.CheckType, fn.File, ft.Error.TypeSpan(), "what a function fails with is an error type, or a type parameter declared [E: Error]")
		} else {
			t.Err = e
		}
	}
	c.insts++
	f := &Func{
		Name: p.Name.Name, Mod: fn.Mod, File: fn.File, Decl: &ast.FnDecl{Name: p.Name}, Result: t.Result, Err: t.Err,
		Reads: map[Object]bool{}, Writes: map[Object]bool{}, Callees: map[*Func]bool{},
		Checked: true, Inst: c.insts, open: true,
	}
	for _, a := range t.Params {
		f.Params = append(f.Params, &Param{Type: a})
	}
	fn.Gen.funcs = append(fn.Gen.funcs, f)
	fn.bound[f.Name] = f
	return t
}

// checkGenericUses reports function parameters no body names, as checkUnused
// does the others.
func (c *checker) checkGenericUses() {
	for _, m := range c.prog.Mods {
		for _, fn := range m.generics {
			for _, f := range fn.Gen.funcs {
				if !f.named && !fn.Gen.broken && !strings.HasPrefix(f.Name, "_") && !inClauses(fn, f.Name) {
					c.errorf(diag.CheckUnused, fn.File, f.Decl.Name.Span, "parameter %s is never used (expected _%s if it is not used on purpose)", f.Name, f.Name)
				}
			}
		}
	}
}

// ---------------------------------------------------------------- instances

// instance gives fn with its type parameters being with and its function
// parameters funcs, making it the first time it is asked for.
func (fc *fnCtx) instance(span ast.Span, fn *Func, with []types.Type, funcs []*Func) *Func {
	c, g := fc.c, fn.Gen
	own, open := true, false
	var key, said []string
	for i, t := range with {
		own = own && isItself(t, g.Types[i])
		key = append(key, typeKey(t))
		said = append(said, g.Types[i].Name+" = "+strings.TrimPrefix(t.String(), "max "))
		open = open || isOpen(t)
	}
	for i, f := range funcs {
		own = own && f == g.funcs[i]
		open = open || f.open
		key = append(key, fmt.Sprintf("%p", f))
		said = append(said, g.funcs[i].Name+" = "+f.Name)
	}
	if own {
		return fn // in its own body, a call for every type at once
	}
	if fc.fn == fn {
		fc.errorf(diag.CheckGeneric, span, "%s calls itself with %s: a generic function calls itself with its own types and functions", fn.Name, strings.Join(said, ", "))
		return nil
	}
	k := strings.Join(key, ", ")
	if inst, ok := g.insts[k]; ok {
		return inst
	}
	nesting := 1
	if fc.fn != nil {
		nesting = fc.fn.nesting + 1
	}
	if nesting > maxNesting {
		// The copies made so far hold larger and larger types, which would
		// each be reported for their stack.
		c.endless = true
		fc.errorf(diag.CheckGeneric, span, "%s is called with a new type by each copy of itself, without end", fn.Name)
		return nil
	}
	c.insts++
	decl := *fn.Decl
	decl.Types, decl.Clauses = nil, fn.Clauses
	inst := &Func{
		Name: fn.Name, Mod: fn.Mod, File: fn.File, ClauseFile: fn.ClauseFile,
		Decl: cloneAST(&decl), Of: fn, Inst: c.insts, nesting: nesting, open: open,
		With: strings.Join(said, ", "), bound: map[string]Object{},
		unsteady: fn.unsteady || slices.ContainsFunc(funcs, func(f *Func) bool { return f.unsteady }),
	}
	inst.Clauses = inst.Decl.Clauses
	for i, r := range g.Types {
		inst.bound[r.Name] = binding(r, with[i])
	}
	for i, f := range g.funcs {
		inst.bound[f.Name] = funcs[i]
	}
	g.insts[k] = inst
	mark := len(c.diags.Items)
	c.signature(inst)
	if len(c.diags.Items) > mark {
		msg := c.diags.Items[mark].Message
		c.diags.Items = c.diags.Items[:mark]
		fc.errorf(diag.CheckGeneric, span, "%s cannot be called with %s: %s", fn.Name, inst.With, msg)
		delete(g.insts, k)
		return nil
	}
	for _, f := range funcs {
		for i, name := range f.caps {
			t := f.Params[len(f.Params)-len(f.caps)+i].Type
			inst.Params = append(inst.Params, &Param{Name: hidden(f, name), Type: t})
		}
	}
	if open {
		inst.Checked = true // only its signature is used, in a generic body
	} else {
		c.queue = append(c.queue, inst)
	}
	return inst
}

// checkInstances checks the body of every instance, and of those their
// bodies ask for, and adds them to their modules. What is reported apart
// from proofs was reported for the generic function itself.
func (c *checker) checkInstances() {
	for i := 0; i < len(c.openLits); i++ {
		mark := len(c.diags.Items)
		f := c.openLits[i]
		c.checkFunc(f)
		for f.lit != nil && f.owner != nil {
			f = f.owner
		}
		if g := f.Gen; g != nil && len(c.diags.Items) > mark {
			g.broken = true
		}
	}
	for i := 0; i < len(c.queue); i++ {
		inst := c.queue[i]
		if inst.lit != nil && inst.With == "" {
			c.checkFunc(inst)
			inst.Mod.Funcs = append(inst.Mod.Funcs, inst)
			continue
		}
		if inst.Of != nil && inst.Of.Gen.broken {
			continue
		}
		mark, defs, later := len(c.diags.Items), len(c.defs), len(c.unseenLater)
		c.checkFunc(inst)
		c.defs, c.unseenLater = c.defs[:defs], c.unseenLater[:later]
		for j := range c.diags.Items[mark:] {
			c.diags.Items[mark+j].Message += fmt.Sprintf(" (in %s with %s)", inst.Name, inst.With)
		}
		inst.Mod.Funcs = append(inst.Mod.Funcs, inst)
	}
	// An instance only tests reach may hold types only they have.
	live := map[*Func]bool{}
	for _, m := range c.prog.Mods {
		for _, f := range m.Funcs {
			if f.Inst == 0 && !f.File.IsTest {
				for g := range reach(f) {
					live[g] = true
				}
			}
		}
	}
	for _, m := range c.prog.Mods {
		for _, s := range m.States {
			if s.File != nil && s.File.IsTest || s.Decl == nil {
				continue
			}
			// The program calls what gives a state its first value.
			ast.Walk(s.Decl, func(n any) {
				if call, ok := n.(*ast.Call); ok && c.info.Calls[call] != nil && c.info.Calls[call].Func != nil {
					for g := range reach(c.info.Calls[call].Func) {
						live[g] = true
					}
				}
			})
		}
	}
	for _, f := range c.queue {
		f.TestOnly = !live[f]
	}
}

// cloneAST copies a tree: what the checker finds out is kept by node, so
// each instance needs nodes of its own.
func cloneAST[N any](n N) N {
	var clone func(v reflect.Value) reflect.Value
	clone = func(v reflect.Value) reflect.Value {
		switch v.Kind() {
		case reflect.Pointer:
			if v.IsNil() {
				return v
			}
			p := reflect.New(v.Type().Elem())
			p.Elem().Set(clone(v.Elem()))
			return p
		case reflect.Interface:
			if v.IsNil() {
				return v
			}
			i := reflect.New(v.Type()).Elem()
			i.Set(clone(v.Elem()))
			return i
		case reflect.Struct:
			s := reflect.New(v.Type()).Elem()
			s.Set(v)
			for i := 0; i < v.NumField(); i++ {
				if v.Type().Field(i).IsExported() {
					s.Field(i).Set(clone(v.Field(i)))
				}
			}
			return s
		case reflect.Slice:
			if v.IsNil() {
				return v
			}
			s := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			for i := 0; i < v.Len(); i++ {
				s.Index(i).Set(clone(v.Index(i)))
			}
			return s
		}
		return v
	}
	return clone(reflect.ValueOf(n)).Interface().(N)
}
