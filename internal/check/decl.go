package check

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// Built-in enums. Their Module is empty; the emitter maps them to the runtime.
var (
	ExitEnum     = &types.Enum{Name: "Exit", Variants: []types.Variant{{Name: "Success"}, {Name: "Failure"}}}
	EnvErrorEnum = failures("EnvError", "Absent", "Invalid")
	StaleEnum    = failures("Stale", "Stale")
	FullEnum     = failures("Full", "Full")
	// OutOfRange is why narrow, to_int and checked_ arithmetic fail: the
	// value does not fit the type (spec 5).
	OutOfRangeEnum = failures("OutOfRange", "OutOfRange")
	// NoMemory is why adding to a growable list fails (spec 4.3.1).
	NoMemoryEnum = failures("NoMemory", "NoMemory")

	SystemCap = &types.Capability{Name: "System"}
	EnvCap    = &types.Capability{Name: "Env"}
	OutCap    = &types.Capability{Name: "Out"}
	ArgsCap   = &types.Capability{Name: "Args"}
	ClockCap  = &types.Capability{Name: "Clock"}
	NetCap    = &types.Capability{Name: "Net"}
	FsCap     = &types.Capability{Name: "Fs"}
	// FsReadCap is what of Fs changes nothing; an Fs is one.
	FsReadCap = &types.Capability{Name: "FsRead"}
)

// BuiltinEnums lists the built-in enums, for the emitter.
var BuiltinEnums = []*types.Enum{ExitEnum, EnvErrorEnum, StaleEnum, FullEnum, OutOfRangeEnum, NoMemoryEnum, NetErrorEnum, ChanErrorEnum, TaskErrorEnum}

var builtinFuncs = []string{
	"narrow", "to_f32", "to_f64", "to_int",
	"read_be", "read_le", "write_be", "write_le",
	"filled",
	"bits", "from_bits", "utf8",
	"min", "max", "abs", "clamp", "copy", "describe", "hash_of",
	"floor", "chan", "tasks", "embed",
}

func builtinScope() map[string]Object {
	s := map[string]Object{}
	for _, n := range []string{"U8", "U16", "U32", "U64", "I8", "I16", "I32", "I64"} {
		s[n] = &TypeObj{T: types.Named(n)}
	}
	s["Bool"] = &TypeObj{T: types.Bool}
	s["F32"] = &TypeObj{T: types.F32}
	s["F64"] = &TypeObj{T: types.F64}
	for _, e := range BuiltinEnums {
		s[e.Name] = &TypeObj{T: e}
	}
	for _, cp := range []*types.Capability{SystemCap, EnvCap, OutCap, ArgsCap, ClockCap, NetCap, FsCap, FsReadCap} {
		s[cp.Name] = &TypeObj{T: cp}
	}
	s["Listener"] = &TypeObj{T: ListenerId}
	s["Conn"] = &TypeObj{T: ConnId}
	s["Task"] = &TypeObj{T: types.Task}
	for _, f := range builtinFuncs {
		s[f] = &Builtin{Name: f}
	}
	return s
}

// ctx is where a name is looked up: a module and one of its files.
type ctx struct {
	m *Mod
	f *project.SourceFile
	// bound are the type and function parameters of the generic function
	// the place is in (generic.go).
	bound map[string]Object
}

func (c *checker) lookup(x ctx, name string) Object {
	if o, ok := x.bound[name]; ok {
		return o
	}
	if o, ok := x.m.Scope[name]; ok {
		return o
	}
	return c.builtin[name]
}

// lookupIn resolves mod.name for a module imported by the file.
func (c *checker) lookupIn(x ctx, mod, name string) (Object, *Mod) {
	dep, ok := x.m.Imports[x.f][mod]
	if !ok {
		return nil, nil
	}
	c.markNamed(x.f, mod)
	if !dep.Public[name] {
		return nil, dep
	}
	return dep.Scope[name], dep
}

// noModule says that no `use` of the file brings the module that id names.
func (c *checker) noModule(x ctx, id ast.Ident) {
	c.errorf(diag.CheckUnknown, x.f, id.Span, "no `use` in this file brings a module %s", id.Name).Expected = useFor(id.Name)
}

// useFor is the `use` line that brings a module of the standard library called name, or
// nothing.
func useFor(name string) string {
	var found []string
	for _, n := range project.StdModules() {
		if strings.HasSuffix(n, "."+name) {
			found = append(found, "use "+n)
		}
	}
	return strings.Join(found, " or ")
}

// failures is an error type of the language, with variants that carry nothing.
func failures(name string, variants ...string) *types.Enum {
	e := &types.Enum{Name: name, IsError: true}
	for _, v := range variants {
		e.Variants = append(e.Variants, types.Variant{Name: v})
	}
	return e
}

// builtinTypes are the type names the language gives; a declaration may not
// take one, or every use of the name would mean the built-in.
var builtinTypes = map[string]bool{
	"Wrap": true, "Count": true, "Text": true, "Secret": true, "Bytes": true, "List": true, "View": true,
	"Stack": true, "Queue": true, "Array": true, "Bool": true, "Int": true, "F32": true, "F64": true,
}

func (c *checker) declare(m *Mod) {
	for _, f := range m.Files {
		declareType := func(d ast.Item, params []ast.TypeParam, t types.Type) {
			m.Scope[d.ItemName().Name] = &TypeObj{T: t}
			if len(params) > 0 {
				c.declareGeneric(m, f, d, params, t)
			} else {
				m.Types = append(m.Types, t)
			}
		}
		for _, it := range f.AST.Items {
			name := it.ItemName()
			if f.IsSurface && name != nil {
				m.Public[name.Name] = true
			}
			switch it.(type) {
			case *ast.TypeDecl, *ast.EnumDecl:
				if name != nil && (builtinTypes[name.Name] || types.Named(name.Name) != nil) {
					c.errorf(diag.CheckType, f, name.Span, "%s is a built-in type; give this one another name", name.Name)
				}
			}
			if name != nil && m.Scope[name.Name] != nil {
				// The .api.blz has declared it, and the .blz gives the body.
				switch o := m.Scope[name.Name].(type) {
				case *Func:
					if d, ok := it.(*ast.FnDecl); ok && d.Body != nil && o.Decl.Body == nil {
						o.Decl, o.File = d, f
					}
				case *TableObj:
					if d, ok := it.(*ast.TableDecl); ok && d.HasBody {
						o.Decl, o.File = d, f
					}
				}
				continue
			}
			switch d := it.(type) {
			case *ast.ConstDecl:
				k := &Const{Name: d.Name.Name, Mod: m, Decl: d, File: f}
				m.Scope[d.Name.Name] = k
				m.Consts = append(m.Consts, k)
			case *ast.TypeDecl:
				if d.Owned != nil {
					declareType(d, nil, &types.Owned{Module: m.Name, Name: d.Name.Name, CType: DecodeText(d.Owned.CType), Release: DecodeText(d.Owned.Release), NeverBlocks: d.Owned.NeverBlocks})
					continue
				}
				r := &types.Record{Module: m.Name, Name: d.Name.Name}
				if d.CStruct != "" {
					r.CType = DecodeText(d.CStruct)
				}
				declareType(d, d.Types, r)
			case *ast.EnumDecl:
				declareType(d, d.Types, &types.Enum{Module: m.Name, Name: d.Name.Name, IsError: d.IsError})
			case *ast.CallbackDecl:
				declareType(d, nil, &types.Callback{Module: m.Name, Name: d.Name.Name, CType: DecodeText(d.CType)})
			case *ast.FnDecl:
				fn := &Func{Name: d.Name.Name, Mod: m, Decl: d, Clauses: d.Clauses, ClauseFile: f, Public: f.IsSurface, File: f}
				if f.IsSurface {
					fn.Sig = d
				}
				m.Scope[d.Name.Name] = fn
				if isGeneric(d) {
					fn.Gen = &Gen{}
					m.generics = append(m.generics, fn)
				} else {
					m.Funcs = append(m.Funcs, fn)
				}
			case *ast.TestDecl:
				m.Tests = append(m.Tests, &Test{Name: d.Name, IsExample: d.IsExample, Decl: d, File: f, Mod: m})
			case *ast.TableDecl:
				t := &types.Table{Module: m.Name, Name: d.Name.Name}
				t.Row = &types.Record{Module: m.Name, Name: d.Row.Name}
				t.Id = &types.RowId{Table: t, Name: d.Row.Name + "Id"}
				to := &TableObj{T: t, Mod: m, Decl: d, File: f}
				m.Scope[d.Name.Name] = to
				m.Scope[t.Row.Name] = &TypeObj{T: t.Row}
				m.Scope[t.Id.Name] = &TypeObj{T: t.Id}
				if f.IsSurface {
					m.Public[t.Row.Name] = true
					m.Public[t.Id.Name] = true
				}
				m.Types = append(m.Types, t.Row)
				m.Tables = append(m.Tables, to)
			case *ast.StateDecl:
				so := &StateObj{Name: d.Name.Name, Mod: m, Decl: d, File: f}
				m.Scope[d.Name.Name] = so
				m.States = append(m.States, so)
			}
		}
	}
	c.rowTypes(m)
}

// rowTypes reports a table that makes a type, of its rows or of their IDs, with
// the name of another type of m: the two would be one type in C++.
func (c *checker) rowTypes(m *Mod) {
	made := map[string]*TableObj{}
	for _, to := range m.Tables {
		for _, name := range []string{to.T.Row.Name, to.T.Id.Name} {
			by := ""
			if f, it := m.declaration(name); it != nil {
				by = fmt.Sprintf("%s:%d declares", f.Path, it.ItemName().Span.Start.Line)
			} else if o := made[name]; o != nil {
				by = fmt.Sprintf("table %s at %s:%d makes", o.T.Name, o.File.Path, o.Decl.Name.Span.Start.Line)
			}
			if by != "" {
				c.errorf(diag.CheckDecl, to.File, to.Decl.Row.Span, "table %s makes the type %s, and %s %s too; give one of them another name", to.T.Name, name, by, name)
				break
			}
			made[name] = to
		}
	}
}

// written are the functions of m that have a body, the generic ones as they are
// declared.
func (m *Mod) written() []*Func {
	return slices.DeleteFunc(slices.Concat(m.Funcs, m.generics), func(f *Func) bool { return f.Decl == nil || f.Decl.Body == nil })
}

// declaration is what declares name in m, and the file it is in; nil for a
// name m does not declare.
func (m *Mod) declaration(name string) (*project.SourceFile, ast.Item) {
	for _, f := range m.Files {
		for _, it := range f.AST.Items {
			if id := it.ItemName(); id != nil && id.Name == name {
				return f, it
			}
		}
	}
	return nil, nil
}

func (c *checker) resolveSignatures(m *Mod) {
	for _, fn := range m.generics {
		c.genericSignature(fn)
	}
	for _, fn := range m.Funcs {
		c.signature(fn)
	}
}

func (c *checker) signature(fn *Func) {
	d, m := fn.Decl, fn.Mod
	x := fn.ctx()
	fn.Reads, fn.Writes, fn.Callees = map[Object]bool{}, map[Object]bool{}, map[*Func]bool{}
	for _, p := range d.Params {
		if fn.Gen != nil && takesFunc(p) {
			fn.Gen.Params = append(fn.Gen.Params, &Param{Name: p.Name.Name, Label: labelOf(p), Type: c.funcParam(fn, p)})
			continue
		}
		c.viewOK = p.Mode == ast.ModeLet && (m.Foreign == nil || m.Foreign.Lang == "cpp") || p.Mode == ast.ModeInout && (m.Foreign == nil || m.Foreign.Lang == "cpp")
		pt := c.resolveType(x, p.Type)
		c.viewOK = false
		if p.Mode == ast.ModeInout && types.Lent(pt) {
			v := *pt.(*types.Coll)
			v.Edit = true
			pt = &v
		}
		if p.Mode != ast.ModeLet {
			if _, ok := pt.(*types.Capability); ok {
				c.errorf(diag.CheckCapability, fn.File, p.Name.Span, "a capability is passed with the default convention")
			}
		}
		fn.Params = append(fn.Params, &Param{Name: p.Name.Name, Label: labelOf(p), Mode: p.Mode, Type: pt})
		if fn.Gen != nil {
			fn.Gen.Params = append(fn.Gen.Params, fn.Params[len(fn.Params)-1])
		}
	}
	if fn.Gen != nil {
		// The rest reads the parameters beside fn.Params.
		kept := *d
		kept.Params = slices.DeleteFunc(slices.Clone(d.Params), takesFunc)
		fn.Decl = &kept
	}
	fn.Result = types.Unit
	if d.Result != nil {
		fn.Result = c.resolveType(x, d.Result)
	}
	if d.Error != nil {
		et := c.resolveType(x, *d.Error)
		e, ok := et.(*types.Enum)
		if !ok || !e.IsError {
			c.errorf(diag.CheckType, fn.File, (*d.Error).TypeSpan(), "%s is not an error type", et)
		} else {
			fn.Err = e
		}
		if _, opt := fn.Result.(*types.Optional); opt {
			c.errorf(diag.CheckType, fn.File, d.Result.TypeSpan(), "T? or E is not a valid type; use an error variant for the missing case")
		}
	}
	if fn.Sig != nil && fn.Sig != d {
		c.sigNames(fn.ClauseFile, fn.Sig)
	}
	cx := ctx{m: fn.Mod, f: fn.ClauseFile, bound: fn.bound}
	for _, cl := range fn.Clauses {
		switch cl.Kind {
		case ast.ClauseRequires:
			fn.Requires = append(fn.Requires, cl.Expr)
		case ast.ClauseEnsures:
			fn.Ensures = append(fn.Ensures, cl.Expr)
		case ast.ClauseReads, ast.ClauseWrites:
			for _, tgt := range cl.Targets {
				o := c.effectTarget(cx, tgt)
				if o == nil {
					continue
				}
				fn.Reads[o] = true
				if cl.Kind == ast.ClauseWrites {
					fn.Writes[o] = true
				}
			}
		case ast.ClauseRecurses:
			c.recursesClause(x, fn, cl)
		}
	}
	if of := fn.Of; of != nil && of.readBy != nil {
		fn.Reads, fn.Writes, fn.readBy, fn.writtenBy = maps.Clone(of.Reads), maps.Clone(of.Writes), of.readBy, of.writtenBy
	}
}

// labelOf is the name a call gives the argument of p.
func labelOf(p ast.Param) string {
	if p.Label != nil {
		return p.Label.Name
	}
	return p.Name.Name
}

func (c *checker) checkMain(m *Mod) {
	o, ok := m.Scope["main"].(*Func)
	f := m.Files[0]
	if !ok {
		c.errorf(diag.CheckMain, f, ast.Span{Start: diag.Pos{Line: 1, Col: 1}, End: diag.Pos{Line: 1, Col: 1}}, "main.blz must declare fn main(sys: System) -> Exit")
		return
	}
	if o.Gen != nil || len(o.Params) != 1 || o.Params[0].Type != types.Type(SystemCap) || o.Result != types.Type(ExitEnum) || o.Err != nil {
		c.errorf(diag.CheckMain, f, o.Decl.HeadSpan, "main must be declared fn main(sys: System) -> Exit").Expected = "fn main(sys: System) -> Exit"
	}
	c.prog.Main = o
}

// effectTarget resolves one target of a reads or writes clause: a table or
// state of this module, or mod.name for one of a module the file uses.
func (c *checker) effectTarget(x ctx, tgt []ast.Ident) Object {
	var o Object
	switch len(tgt) {
	case 1:
		o = x.m.Scope[tgt[0].Name]
	case 2:
		var dep *Mod
		o, dep = c.lookupIn(x, tgt[0].Name, tgt[1].Name)
		if dep == nil {
			c.noModule(x, tgt[0])
			return nil
		}
	default:
		c.errorf(diag.CheckEffect, x.f, tgt[0].Span, "an effect target is a table or state, or module.name")
		return nil
	}
	switch o := o.(type) {
	case *TableObj, *StateObj:
		sp := ast.Span{Start: tgt[0].Span.Start, End: tgt[len(tgt)-1].Span.End}
		c.info.Named = append(c.info.Named, Use{File: x.f.Path, Span: sp, Key: o})
		return o
	}
	last := tgt[len(tgt)-1]
	if len(tgt) == 2 {
		_, dep := c.lookupIn(x, tgt[0].Name, tgt[1].Name)
		if o := dep.Scope[last.Name]; isPlace(o) && !dep.Public[last.Name] {
			c.errorf(diag.CheckUnknown, x.f, last.Span, "%s is declared in the .blz of %s, so nothing outside can name it", last.Name, dep.Name).Expected = "its type and its first value in the .api.blz, and not in the .blz"
			return nil
		}
	}
	c.errorf(diag.CheckUnknown, x.f, last.Span, "%s is not a table or state", last.Name)
	return nil
}

func isPlace(o Object) bool {
	switch o.(type) {
	case *TableObj, *StateObj:
		return true
	}
	return false
}

// recursesClause resolves `recurses max N else Variant`.
func (c *checker) recursesClause(x ctx, fn *Func, cl ast.Clause) {
	fn.Depth = 1
	if cl.Depth != nil {
		fn.Depth = c.constSize(x, cl.Depth)
	}
	if fn.Err == nil {
		c.errorf(diag.CheckRecursion, fn.File, cl.Span, "%s recurses, so its calls can fail; declare its error type with -> T or E", fn.Name)
		return
	}
	i, ok := fn.Err.Variant(cl.Else.Name)
	if !ok {
		c.errorf(diag.CheckRecursion, fn.File, cl.Else.Span, "%s is not a variant of %s", cl.Else.Name, fn.Err).Expected = "a variant of " + fn.Err.String()
		return
	}
	if len(fn.Err.Variants[i].Payload) > 0 {
		c.errorf(diag.CheckRecursion, fn.File, cl.Else.Span, "the depth error %s cannot carry values", cl.Else.Name)
		return
	}
	fn.DepthErr = &VariantObj{Enum: fn.Err, Index: i}
}
