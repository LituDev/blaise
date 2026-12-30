// Foreign functions and owned handles (spec 14).

package check

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// ForeignFn is the checked body of a foreign function.
type ForeignFn struct {
	Segs    []Seg // the C++ expression, split at parameter references
	Results []ForeignResult
	Sets    []*Param  // `set` collections whose length becomes the result
	Outs    []*Param  // `set` integers and Bools, written through $p.ptr
	Throws  int       // the variant C++ exceptions become, or -1 for nothrow
	Nul     int       // the variant a zero byte in a $t.cstr text fails with, or -1
	CStrs   []*Param  // text parameters passed NUL-terminated ($t.cstr)
	Structs []*Param  // record parameters built as their C struct ($p, $p.ptr)
	Proc    *ProcCall // how a process library's function is called
	// Ensures is the run-time test of the ensures clauses, nil when there
	// are none or one cannot be tested (clause_cpp.go).
	Ensures *EnsuresCheck
	// via says which function given to the library makes the call reach a table
	// or state (duringLibrary).
	via map[Object]*Func
}

// Seg is literal C++ text, or a reference to a parameter: $p, or $p.ptr,
// $p.len, $p.cap or $p.cstr (Part).
type Seg struct {
	Text  string
	Param *Param
	Part  string
}

// ForeignResult is one `result <test> -> E[.V]` clause. Variant is the
// variant the call fails with, or -1 when the raw result picks it by code;
// Fallback is then the variant without a code.
type ForeignResult struct {
	Test     string
	Variant  int
	Fallback int
}

// checkForeign checks the contract of a foreign module, and in every module
// that owned handles are not stored where they cannot be released once.
func (c *checker) checkForeign(m *Mod) {
	for _, t := range m.declared() {
		switch t := t.(type) {
		case *types.Record:
			for _, f := range t.Fields {
				c.notStored(m, t.Name, f.Type, "a record field")
			}
			if t.CType != "" {
				c.cStruct(m, t)
			}
		case *types.Enum:
			for _, v := range t.Variants {
				for _, p := range v.Payload {
					c.notStored(m, t.Name, p, "a variant payload")
				}
			}
		}
	}
	for _, to := range m.Tables {
		for _, f := range to.T.Row.Fields {
			c.notStored(m, to.T.Name, f.Type, "a table column")
		}
	}
	if m.Foreign == nil {
		return
	}
	for _, fn := range m.Funcs {
		c.foreignFn(fn)
		c.runtimeEnsures(fn)
	}
}

// cStruct checks a record declared `= struct "C" { ... }`: each field is a
// member of the C struct, so it is a number, a C struct, or an array of whole
// numbers (spec 14).
func (c *checker) cStruct(m *Mod, r *types.Record) {
	f, it := m.declaration(r.Name)
	d, ok := it.(*ast.TypeDecl)
	if !ok {
		return
	}
	if strings.TrimSpace(r.CType) == "" {
		c.errorf(diag.CheckForeign, f, d.Name.Span, "%s needs the C struct type it mirrors", r.Name)
	}
	for i, fd := range r.Fields {
		if !scalarC(fd.Type) && cRecord(fd.Type) == nil && !rawArray(fd.Type) {
			c.errorf(diag.CheckForeign, f, d.Fields[i].Type.TypeSpan(), "a field of a C struct is an integer, Bool, a float, a C struct record or an array of whole C integers or floats, not %s", fd.Type)
		}
	}
}

// scalarC reports whether t crosses to C as a number: an integer, Bool,
// F32 or F64.
func scalarC(t types.Type) bool {
	_, isInt := t.(*types.Int)
	return isInt || t == types.Bool || isFloat(t)
}

// rawArray reports whether t is an array whose elements may be any bits, so
// that a C value of its size, such as a vector register, is one as it is.
func rawArray(t types.Type) bool {
	ct, ok := t.(*types.Coll)
	return ok && ct.Kind == types.KindArray && anyBits(ct.Elem)
}

// anyBits reports whether every pattern of bits is a value of t.
func anyBits(t types.Type) bool {
	if it, ok := t.(*types.Int); ok {
		for _, bits := range []uint{8, 16, 32, 64} {
			if it.Lo.Sign() == 0 && it.Hi.Cmp(maxBits(bits)) == 0 ||
				it.Hi.Cmp(maxBits(bits-1)) == 0 && it.Lo.Cmp(new(big.Int).Not(maxBits(bits-1))) == 0 {
				return true
			}
		}
		return false
	}
	return t == types.Type(types.F32) || t == types.Type(types.F64)
}

// maxBits is 2^n - 1.
func maxBits(n uint) *big.Int {
	x := new(big.Int).Lsh(big.NewInt(1), n)
	return x.Sub(x, big.NewInt(1))
}

// cRecord returns t as a C struct record, or nil.
func cRecord(t types.Type) *types.Record {
	if r, ok := t.(*types.Record); ok && r.CType != "" {
		return r
	}
	return nil
}

// notStored reports a Task or an owned handle stored in a declaration named
// name.
func (c *checker) notStored(m *Mod, name string, t types.Type, where string) {
	if !holdsTask(t) && !holdsOwned(t) {
		return
	}
	if f, it := m.declaration(name); it != nil {
		said := func(what string) string {
			return fmt.Sprintf("%s holds %s in %s; %s can only be a local, a parameter or a result", name, what, where, what)
		}
		c.oneOwner(f, it.ItemName().Span, t, said("a Task"), said("a growable list"), said("an owned handle"))
	}
}

// oneOwner reports t where a value with one owner cannot be: with task when it holds a
// task, grow for a growable list, owned for a handle of C.
func (c *checker) oneOwner(f *project.SourceFile, sp ast.Span, t types.Type, task, grow, owned string) {
	switch {
	case holdsTask(t):
		c.errorf(diag.CheckTask, f, sp, "%s", task)
	case holdsGrow(t):
		c.errorf(diag.CheckType, f, sp, "%s", grow)
	case holdsOwned(t):
		c.errorf(diag.CheckForeign, f, sp, "%s", owned)
	}
}

// holdsOwned reports whether t is or contains, by value, something with
// one owner that C++ can only move: an owned handle or a growable list.
func holdsOwned(t types.Type) bool {
	return types.Holds(t, func(u types.Type) bool { return isOwnedT(u) || types.Growable(u) })
}

// holdsGrow reports whether what t holds is a growable list.
func holdsGrow(t types.Type) bool { return types.Holds(t, types.Growable) }

// fullOf is the error adding to ct fails with, and whether that failure
// says the list is at its bound: a growable list fails for want of memory,
// at any length.
func fullOf(ct *types.Coll) (*types.Enum, bool) {
	if ct.Grow {
		return NoMemoryEnum, false
	}
	return FullEnum, true
}

// writable reports whether p is a growable list whose elements the C++
// function fn may write. Its length is not fn's to change: only $p.ptr and
// $p.len name it, and `sets` does not take it.
func writable(fn *Func, p *Param) bool {
	return p.Mode == ast.ModeInout && types.Growable(p.Type) && fn.Mod.Foreign.Lang == "cpp"
}

func (c *checker) foreignFn(fn *Func) {
	d := fn.Decl
	fs := d.Foreign
	f := fn.File
	ff := &ForeignFn{Throws: -1}
	fn.Foreign = ff
	errf := func(sp ast.Span, format string, args ...any) {
		c.errorf(diag.CheckForeign, f, sp, format, args...)
	}
	if fs.Timeout != nil && fn.Mod.Foreign.Lang != "process" {
		errf(fs.Timeout.Span, "timeout is for process libraries (import process)")
	}
	for i, p := range fn.Params {
		if ct, ok := p.Type.(*types.Coll); types.Growable(p.Type) && !(ok && ct.Lent) && !writable(fn, p) {
			errf(d.Params[i].Type.TypeSpan(), "a growable list crosses into a library only as inout, for a C++ one to write its elements; else pass a View, or a List with a max")
		}
	}
	res := fn.Result
	switch res.(type) {
	case *types.Int, *types.Owned, *types.Text:
	default:
		if res != types.Unit && !scalarC(res) && cRecord(res) == nil && !rawArray(res) {
			errf(d.Result.TypeSpan(), "a foreign function returns an integer, Bool, a float, text, a C struct record, an array of whole C integers or floats, or an owned handle, not %s", fn.Result)
		}
	}
	c.foreignParams(fn, ff, errf)

	ff.Segs = c.template(fn, errf)
	ff.Nul = -1
	for _, sg := range ff.Segs {
		if sg.Part == "cstr" && !slices.Contains(ff.CStrs, sg.Param) {
			ff.CStrs = append(ff.CStrs, sg.Param)
		}
	}
	if fs.Nul != nil {
		if len(ff.CStrs) == 0 {
			errf(fs.Nul.Span, "nul is for text passed with $t.cstr; %s passes none", fn.Name)
		} else {
			ff.Nul = failsWith(fn, fs.Nul, errf)
		}
	} else if len(ff.CStrs) > 0 {
		errf(d.Name.Span, "%s passes text with .cstr, which cannot hold a zero byte: add `nul -> E.V`", fn.Name)
	}

	if fs.Traps != nil && fn.Mod.Foreign.Lang == "cpp" {
		errf(fs.Traps.Span, "traps is for process libraries (import process); C++ code is trusted")
	}
	if fs.NeverBlocks && fn.Mod.Foreign.Lang == "process" {
		errf(fs.BlocksSpan, "a function of a process library waits for the other process: it cannot say never blocks")
	}
	if fs.Throws != nil && fs.Nothrow {
		errf(fs.Throws.Span, "a foreign function is either nothrow or throws a variant")
	}
	if fs.Throws == nil && !fs.Nothrow {
		errf(d.Name.Span, "a foreign function must say nothrow, or throws and the variant exceptions become")
	}
	if fs.Throws != nil {
		ff.Throws = foreignVariant(fn, *fs.Throws, errf)
	}
	ff.Results = foreignResults(fn, res, errf)
	ff.Sets = foreignSets(fn, res, errf)
	if fn.Mod.Foreign.Lang == "process" {
		c.procFn(fn, ff, slices.Index(fn.Mod.Funcs, fn), errf)
	}
}

// failsWith is the variant of `-> E.V`, or -1 when E is not what fn fails with.
func failsWith(fn *Func, r *ast.ResultTest, errf func(ast.Span, string, ...any)) int {
	if !sameError(fn, r, errf) {
		return -1
	}
	return foreignVariant(fn, *r.Variant, errf)
}

// sameError says so when fn fails with another error than the E of `-> E`.
func sameError(fn *Func, r *ast.ResultTest, errf func(ast.Span, string, ...any)) bool {
	if fn.Err == nil || fn.Err.Name == r.Err.Name {
		return true
	}
	errf(r.Err.Span, "%s fails with %s, not %s", fn.Name, fn.Err, r.Err.Name)
	return false
}

// foreignVariant returns the index of the variant id of fn's error type.
func foreignVariant(fn *Func, id ast.Ident, errf func(ast.Span, string, ...any)) int {
	if fn.Err == nil {
		errf(id.Span, "%s needs an error type: add `or E` to the result", fn.Name)
		return -1
	}
	for i, v := range fn.Err.Variants {
		if v.Name == id.Name {
			return i
		}
	}
	errf(id.Span, "%s has no variant %s", fn.Err, id.Name)
	return -1
}

// foreignResults checks the `result <test> -> E` clauses of fn, whose
// result type is res.
func foreignResults(fn *Func, res types.Type, errf func(ast.Span, string, ...any)) []ForeignResult {
	var out []ForeignResult
	for _, r := range fn.Decl.Foreign.Results {
		fr := ForeignResult{Test: r.Test, Variant: -1, Fallback: -1}
		switch r.Test {
		case "null":
			_, own := res.(*types.Owned)
			_, txt := res.(*types.Text)
			if !own && !txt {
				errf(r.Span, "result null tests an owned handle or a text result")
			}
		case "false":
			if res != types.Bool && res != types.Unit {
				errf(r.Span, "result false tests a Bool result")
			}
		default:
			three := r.Test == "negative" && res == types.Bool // yes, no or a failure
			if _, ok := res.(*types.Int); !ok && res != types.Unit && !three {
				errf(r.Span, "result %s tests an integer result", r.Test)
			}
		}
		if fn.Err == nil {
			errf(r.Err.Span, "%s needs an error type: add `or E` to the result", fn.Name)
			continue
		}
		if !sameError(fn, &r, errf) {
			continue
		}
		if r.Variant != nil {
			fr.Variant = foreignVariant(fn, *r.Variant, errf)
		} else {
			for i, v := range fn.Err.Variants {
				if v.Code != nil {
					continue
				}
				if fr.Fallback >= 0 {
					errf(r.Span, "%s has more than one variant without a code; name the variant: -> %s.V", fn.Err, fn.Err.Name)
				}
				fr.Fallback = i
			}
			if fr.Fallback < 0 {
				errf(r.Span, "%s needs one variant without a code, for codes it does not list", fn.Err)
			}
		}
		out = append(out, fr)
	}
	return out
}

// foreignSets checks the `sets p.len = result` clauses of fn.
func foreignSets(fn *Func, res types.Type, errf func(ast.Span, string, ...any)) []*Param {
	var out []*Param
	for _, sl := range fn.Decl.Foreign.Sets {
		p := fn.param(sl.Param.Name)
		if p == nil || p.Mode != ast.ModeSet {
			errf(sl.Param.Span, "sets names a set parameter of %s", fn.Name)
			continue
		}
		ct, ok := p.Type.(*types.Coll)
		ri, ok2 := res.(*types.Int)
		switch {
		case !ok:
			continue
		case !ok2:
			errf(sl.Span, "sets needs an integer result")
		case ri.Lo.Sign() < 0 || !ri.Hi.IsInt64() || ri.Hi.Int64() > ct.Cap:
			errf(sl.Span, "the result's range %s does not fit the capacity %d of %s", fn.Result, ct.Cap, p.Name)
		}
		out = append(out, p)
	}
	return out
}

// param is the parameter of f called name, or nil.
func (f *Func) param(name string) *Param {
	if i := slices.IndexFunc(f.Params, func(p *Param) bool { return p.Name == name }); i >= 0 {
		return f.Params[i]
	}
	return nil
}

// template splits the C++ expression of a foreign function at its
// parameter references.
func (c *checker) template(fn *Func, errf func(ast.Span, string, ...any)) []Seg {
	src := DecodeText(fn.Decl.Foreign.Template)
	sp := fn.Decl.Foreign.TemplateSpan
	var segs []Seg
	var lit strings.Builder
	isWord := func(b byte) bool {
		return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
	}
	for i := 0; i < len(src); i++ {
		if src[i] != '$' {
			lit.WriteByte(src[i])
			continue
		}
		if i+1 < len(src) && src[i+1] == '$' {
			lit.WriteByte('$')
			i++
			continue
		}
		j := i + 1
		for j < len(src) && isWord(src[j]) {
			j++
		}
		name := src[i+1 : j]
		p := fn.param(name)
		if p == nil {
			errf(sp, "$%s is not a parameter of %s", name, fn.Name)
			i = j - 1
			continue
		}
		part := ""
		for _, pt := range []string{"ptr", "len", "cap", "cstr"} {
			if strings.HasPrefix(src[j:], "."+pt) && (j+1+len(pt) == len(src) || !isWord(src[j+1+len(pt)])) {
				part = pt
				j += 1 + len(pt)
				break
			}
		}
		switch p.Type.(type) {
		case *types.Coll, *types.Text:
			if part == "" {
				errf(sp, "$%s is a collection; write $%s.ptr, $%s.len or $%s.cap", name, name, name, name)
			}
			if part == "cap" && types.Growable(p.Type) {
				errf(sp, "$%s.cap: a growable list has no cap; what may be read or written ends at $%s.len", name, name)
			}
			if part == "cstr" {
				if _, ok := p.Type.(*types.Text); !ok || p.Mode == ast.ModeSet {
					errf(sp, "$%s.cstr: only a text parameter that is not set has .cstr", name)
				}
			}
		case *types.Record:
			if part != "" && part != "ptr" {
				errf(sp, "$%s.%s: a C struct record is $%s or $%s.ptr", name, part, name, name)
			}
			if p.Mode == ast.ModeSet && part != "ptr" {
				errf(sp, "$%s is a set parameter; write $%s.ptr for the pointer C writes to", name, name)
			}
		default:
			out := p.Mode == ast.ModeSet
			switch {
			case out && part != "ptr":
				errf(sp, "$%s is a set parameter; write $%s.ptr for the pointer C writes to", name, name)
			case !out && part == "cstr":
				errf(sp, "$%s.cstr: only a text parameter has .cstr", name)
			case !out && part != "":
				errf(sp, "$%s.%s: only a collection, text or set parameter has .%s", name, part, part)
			}
		}
		if lit.Len() > 0 {
			segs = append(segs, Seg{Text: lit.String()})
			lit.Reset()
		}
		segs = append(segs, Seg{Param: p, Part: part})
		i = j - 1
	}
	if lit.Len() > 0 {
		segs = append(segs, Seg{Text: lit.String()})
	}
	return segs
}

// isOwnedT reports whether t is an owned handle.
func isOwnedT(t types.Type) bool {
	switch t.(type) {
	case *types.Owned, *types.TaskType:
		return true
	}
	return false
}

// foreignParams checks the parameters of a C++ foreign function, and notes
// its C struct and out parameters.
func (c *checker) foreignParams(fn *Func, ff *ForeignFn, errf func(ast.Span, string, ...any)) {
	d := fn.Decl
	for i, p := range fn.Params {
		pt := p.Type
		if ct, ok := pt.(*types.Coll); ok && (ct.Kind == types.KindQueue) {
			errf(d.Params[i].Type.TypeSpan(), "a %s does not cross into a library; pass a List or an Array", p.Type)
			continue
		} else if ok && p.Mode == ast.ModeInout && (ct.Kind == types.KindArray || types.Lent(pt)) && !anyBits(ct.Elem) {
			errf(d.Params[i].Type.TypeSpan(), "a library could put values in %s that are no %s; it changes in place only what may have any bits, as U8 and F32", p.Type, ct.Elem)
			continue
		}
		if ct, ok := pt.(*types.Coll); ok && cRecord(ct.Elem) != nil && p.Mode != ast.ModeLet {
			errf(d.Params[i].Type.TypeSpan(), "a library reads %s and does not change it: what it puts in would not be checked", p.Type)
			continue
		}
		switch pt.(type) {
		case *types.Int, *types.Owned, *types.Coll, *types.Text:
		case *types.Capability:
			if !fn.Mod.Std {
				errf(d.Params[i].Type.TypeSpan(), "a library is given no capability; what it may do is not checked")
			}
		case *types.RowId:
			// A socket, for std.crypto.tls.
			if !fn.Mod.Std || pt != types.Type(ListenerId) && pt != types.Type(ConnId) || p.Mode != ast.ModeLet {
				errf(d.Params[i].Type.TypeSpan(), "a %s does not cross into a library", p.Type)
			}
		case *types.Callback:
			if p.Mode != ast.ModeLet {
				errf(d.Params[i].Name.Span, "a callback is passed with the default convention")
			}
		case *types.Record:
			switch {
			case cRecord(pt) == nil:
				errf(d.Params[i].Type.TypeSpan(), "%s is not a C struct; declare it `= struct \"C type\" { ... }` in the contract", p.Type)
			case p.Mode == ast.ModeSink:
				errf(d.Params[i].Name.Span, "a C struct record is passed as let, inout or set")
			default:
				ff.Structs = append(ff.Structs, p)
			}
		default:
			if !scalarC(pt) {
				errf(d.Params[i].Type.TypeSpan(), "a foreign function takes integers, Bool, floats, C struct records, owned handles, callbacks, collections or text, not %s", p.Type)
			}
		}
		if p.Mode != ast.ModeSet {
			continue
		}
		_, isInt := pt.(*types.Int)
		_, isRecord := pt.(*types.Record) // read back from its C struct after the call
		ct, isColl := pt.(*types.Coll)
		switch {
		case isInt, pt == types.Type(types.Bool):
			ff.Outs = append(ff.Outs, p)
		case !isRecord && !(isColl && ct.Kind == types.KindList):
			errf(d.Params[i].Name.Span, "only a list, Bytes, an integer, Bool or a C struct record can be a set parameter of a foreign function")
		}
	}
}
