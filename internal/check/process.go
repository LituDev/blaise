// Process libraries (spec 14): `import process` runs a C++ library in a
// child process, so that a crash, a hang or a corrupted heap ends the
// child and comes back as an error instead of ending the program.

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// ProcCall is how the program calls a function of a process library.
type ProcCall struct {
	ID        int   // the function's number in its library's requests
	Traps     int   // the variant a crash or a malformed answer fails with
	Timeout   int   // the variant a call over TimeoutMs fails with, or -1
	TimeoutMs int64 // 0: no time limit
}

// procFn checks what a process library's function adds to a C++ one:
// everything it takes and gives crosses the process boundary by value, so
// there are no callbacks, owned handles or C struct records; it must say
// what a crash becomes, and may set a time limit.
func (c *checker) procFn(fn *Func, ff *ForeignFn, id int, errf func(ast.Span, string, ...any)) {
	d := fn.Decl
	fs := d.Foreign
	pc := &ProcCall{ID: id, Traps: -1, Timeout: -1}
	ff.Proc = pc
	if !procType(fn.Result, true) {
		errf(d.Result.TypeSpan(), "a function of a process library returns an integer, Bool, a float, Text or nothing, not %s", fn.Result)
	}
	for i, p := range fn.Params {
		if !procType(p.Type, false) {
			errf(d.Params[i].Type.TypeSpan(), "%s cannot cross to a process library: it takes integers, Bool, floats, text and collections of numbers", p.Type)
		} else if p.Mode == ast.ModeSink {
			errf(d.Params[i].Name.Span, "a process library takes parameters as let, inout or set")
		}
	}
	switch {
	case fs.Traps == nil:
		errf(d.Name.Span, "%s runs in a child process that can crash: add `traps -> E.V`", fn.Name)
	case fn.Err == nil:
		errf(fs.Traps.Span, "%s needs an error type: add `or E` to the result", fn.Name)
	default:
		pc.Traps = failsWith(fn, fs.Traps, errf)
	}
	if fs.Timeout != nil {
		pc.TimeoutMs = fs.TimeoutMs
		if fn.Err != nil {
			pc.Timeout = failsWith(fn, fs.Timeout, errf)
		}
	}
	if fn.Err != nil {
		for _, v := range fn.Err.Variants {
			if len(v.Payload) > 0 {
				at := *d.Error
				if d.Result != nil {
					at = d.Result
				}
				errf(at.TypeSpan(), "the error of a process library's function has no payloads; %s.%s has one", fn.Err.Name, v.Name)
				break
			}
		}
	}
}

// procType reports whether t can be copied to and from a child process:
// numbers, Bool, text, collections of numbers or Bool, and
// Unit for a result.
func procType(t types.Type, result bool) bool {
	switch u := t.(type) {
	case *types.Text:
		return true
	case *types.Coll:
		return !result && (u.Kind == types.KindList || u.Kind == types.KindArray) && scalarC(u.Elem)
	}
	return scalarC(t) || result && t == types.Type(types.Unit)
}
