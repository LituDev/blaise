// Local integers kept in a whole register.

package emit

import (
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// wideVars is the set of vars of body that are positions: 32-bit integers
// that are, alone or in a sum or difference, an index, a slice's bound or
// the place of a read, and are never passed by reference. They are declared
// 64 bits wide: an address is 64 bits, and a narrower position is extended
// again at every step of the loop that moves it, which cost LZ4's decoder a
// tenth of its speed (docs/slow.md).
//
// Everything else keeps its width, which tells the C++ compiler its range.
// Widening the variables of for loops, small integers and values that only
// pass through an index's function made FFTs a third slower.
func (f *fnEm) wideVars(body any) map[*check.Var]bool {
	declared, places, shared := map[*check.Var]bool{}, map[*check.Var]bool{}, map[*check.Var]bool{}
	var place func(e ast.Expr)
	place = func(e ast.Expr) {
		switch x := e.(type) {
		case *ast.Paren:
			place(x.X)
		case *ast.Binary:
			if op := x.Op.String(); op == "+" || op == "-" {
				place(x.X)
				place(x.Y)
			}
		case *ast.Name:
			if v, ok := f.info.Refs[x].(*check.Var); ok {
				places[v] = true
			}
		}
	}
	ast.Walk(body, func(n any) {
		switch x := n.(type) {
		case *ast.VarStmt:
			if v := f.info.Defs[&x.Name]; v != nil {
				declared[v] = true
			}
		case *ast.Index:
			place(x.Idx)
		case *ast.Slice:
			place(x.Lo)
			place(x.Hi)
		case *ast.Call:
			ci := f.info.Calls[x]
			if ci == nil {
				return
			}
			if (strings.HasPrefix(ci.Builtin, "read_") || strings.HasPrefix(ci.Builtin, "write_")) && len(ci.Args) > 1 {
				place(ci.Args[1])
			}
			if ci.Func != nil {
				for i, p := range ci.Func.Params {
					if p.Mode != ast.ModeLet && i < len(ci.Args) {
						if v := f.rootVar(ci.Args[i]); v != nil {
							shared[v] = true
						}
					}
				}
			}
		}
	})
	for v := range places {
		if t, ok := v.Type.(*types.Int); !ok || t.Mode != types.IntPlain || !strings.HasSuffix(intType(t), "int32_t") || !declared[v] || shared[v] {
			delete(places, v)
		}
	}
	return places
}

// localType is the C++ type the local v is declared with.
func (f *fnEm) localType(v *check.Var) string {
	if !f.wide[v] {
		return ctype(v.Type)
	}
	return "std::int64_t"
}

// local is s, a value converted to the type of v, as the local v takes it: a
// conversion to v's own width goes to the width v is declared with, or it
// would cut the value and extend it again.
func (f *fnEm) local(v *check.Var, s string) string {
	if !f.wide[v] {
		return s
	}
	for _, conv := range []string{"static_cast<", "bz::conv<"} {
		if rest, ok := strings.CutPrefix(s, conv+ctype(v.Type)+">("); ok && closesAtEnd(rest) {
			return conv + f.localType(v) + ">(" + rest
		}
	}
	return s
}

// closesAtEnd reports whether the parenthesis opened just before s is
// closed by the last byte of s.
func closesAtEnd(s string) bool {
	depth := 1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'':
			return false // a literal may hold a parenthesis
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i == len(s)-1
			}
		}
	}
	return false
}
