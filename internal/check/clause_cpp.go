// The C++ form of the ensures clauses of foreign contracts (spec 14).
//
// Foreign code is outside what the checker proves: an ensures clause on it
// is a claim the proofs of its callers rest on. So it is tested after each
// call, and a false one stops the program. The C++ is produced by the same
// walk that gives the clause its SMT meaning (clauseVal), so the clause the
// solver assumes and the clause the program tests cannot drift apart: a
// form clauseVal gives no C++ for leaves the function untested, and the
// emitter then keeps every proven site's test (emit.Trusted).

package check

import (
	"fmt"
	"math/big"

	"github.com/LituDev/blaise/internal/types"
)

// EnsuresCheck is the run-time test of every ensures clause of a foreign
// function. The C++ names parameter p p_p and the result r_. Olds are the
// statements to run before the call, which take the values old() refers
// to; Conds[i] is the C++ Bool of the function's Ensures[i], in 128-bit
// integers.
type EnsuresCheck struct {
	Olds  []string
	Conds []string
}

// cppTerm is the C++ of a clause value. bits bounds its magnitude, so that
// no expression can overflow the 128-bit arithmetic it is evaluated in.
// coll marks a collection or text, which only .len turns into a value.
type cppTerm struct {
	s    string
	bits int
	isB  bool
	coll bool
}

// cppCtx collects the old() snapshots of one function's clauses. A nil
// context translates nothing: every method then returns nil.
type cppCtx struct {
	olds []string
}

func (c *cppCtx) intLit(n *big.Int) *cppTerm {
	if c == nil {
		return nil
	}
	return &cppTerm{s: "bz::I(" + cppInt(n) + ")", bits: n.BitLen() + 1}
}

func (c *cppCtx) boolLit(b bool) *cppTerm {
	if c == nil {
		return nil
	}
	return &cppTerm{s: fmt.Sprint(b), isB: true}
}

// snapshot takes the value of t before the call.
func (c *cppCtx) snapshot(t *cppTerm) *cppTerm {
	if c == nil || t == nil || t.coll {
		return nil
	}
	name := fmt.Sprintf("old%d_", len(c.olds)+1)
	c.olds = append(c.olds, fmt.Sprintf("const auto %s = %s;", name, t.s))
	return &cppTerm{s: name, bits: t.bits, isB: t.isB}
}

// cppName is the C++ of a value named name: an integer, a Bool, or a
// collection or text. Other types give nil.
func cppName(name string, t types.Type) *cppTerm {
	switch u := t.(type) {
	case *types.Int:
		return &cppTerm{s: "bz::I(" + name + ")", bits: 65}
	case *types.Coll, *types.Text:
		return &cppTerm{s: name, coll: true}
	default:
		if u == types.Bool {
			return &cppTerm{s: "static_cast<bool>(" + name + ")", isB: true}
		}
	}
	return nil
}

func (t *cppTerm) length() *cppTerm {
	if t == nil || !t.coll {
		return nil
	}
	return &cppTerm{s: "bz::I(" + t.s + ".len)", bits: 65}
}

func (t *cppTerm) unary(op string) *cppTerm {
	if t == nil || t.coll {
		return nil
	}
	switch {
	case op == "!" && t.isB:
		return &cppTerm{s: "(!" + t.s + ")", isB: true}
	case op == "-" && !t.isB:
		return &cppTerm{s: "(-" + t.s + ")", bits: t.bits}
	}
	return nil
}

func binaryCpp(op string, a, b *cppTerm) *cppTerm {
	if a == nil || b == nil || a.coll || b.coll {
		return nil
	}
	s := "(" + a.s + " " + op + " " + b.s + ")"
	switch op {
	case "&&", "||":
		if a.isB && b.isB {
			return &cppTerm{s: s, isB: true}
		}
	case "==", "!=":
		if a.isB == b.isB {
			return &cppTerm{s: s, isB: true}
		}
	case "<", "<=", ">", ">=":
		if !a.isB && !b.isB {
			return &cppTerm{s: s, isB: true}
		}
	case "+", "-", "*":
		if a.isB || b.isB {
			return nil
		}
		bits := max(a.bits, b.bits) + 1
		if op == "*" {
			bits = a.bits + b.bits
		}
		if bits > 126 {
			return nil // could overflow 128 bits
		}
		return &cppTerm{s: s, bits: bits}
	case "/", "%": // by a constant above 0 (clauseBinary)
		if !a.isB && !b.isB {
			return &cppTerm{s: s, bits: a.bits}
		}
	}
	return nil
}

// callCpp is min, max or abs of integer terms.
func callCpp(name string, args ...*cppTerm) *cppTerm {
	for _, a := range args {
		if a == nil || a.isB || a.coll {
			return nil
		}
	}
	switch {
	case (name == "min" || name == "max") && len(args) == 2:
		return &cppTerm{s: fmt.Sprintf("std::%s(%s, %s)", name, args[0].s, args[1].s), bits: max(args[0].bits, args[1].bits)}
	case name == "abs" && len(args) == 1:
		a := args[0].s
		return &cppTerm{s: fmt.Sprintf("(%s < 0 ? -%s : %s)", a, a, a), bits: args[0].bits}
	}
	return nil
}

// cppInt is an integer literal of the runtime's 128-bit type.
func cppInt(v *big.Int) string {
	if v.Sign() < 0 {
		return fmt.Sprintf("(-(bz::i128)%sULL)", new(big.Int).Neg(v))
	}
	return fmt.Sprintf("((bz::i128)%sULL)", v)
}

// runtimeEnsures sets fn.Foreign.Ensures when every ensures clause of the
// foreign function fn can be tested after its calls. Calls to
// process libraries are not tested, nor functions returning a record,
// whose value the wrapper moves out and cannot name twice.
func (c *checker) runtimeEnsures(fn *Func) {
	ff := fn.Foreign
	if ff == nil || len(fn.Ensures) == 0 || ff.Proc != nil {
		return
	}
	if _, isRecord := fn.Result.(*types.Record); isRecord {
		return
	}
	fc := c.newFnCtx(fn.ctx())
	fc.fn = fn
	cc := &cppCtx{}
	env := clauseEnv{fn: fn, now: map[string]val{}, old: map[string]val{}, cpp: cc}
	for _, p := range fn.Params {
		v := fc.symVal("p:"+p.Name, p.Type)
		v.cpp = cppName("p_"+p.Name+"_", p.Type)
		env.now[p.Name] = v
		env.old[p.Name] = v
	}
	if fn.Result != types.Type(types.Unit) {
		r := fc.freshPlace(fn.Result)
		r.cpp = cppName("r_", fn.Result)
		if r.cpp != nil && r.cpp.coll {
			r.cpp = nil // a collection result is moved out; .len is not tested
		}
		env.result = &r
	}
	check := &EnsuresCheck{}
	for _, e := range fn.Ensures {
		v, ok := fc.clauseVal(e, env, false)
		if !ok || v.cpp == nil || !v.cpp.isB {
			return
		}
		check.Conds = append(check.Conds, v.cpp.s)
	}
	check.Olds = cc.olds
	ff.Ensures = check
}
