// Patterns, match expressions and exhaustiveness.

package check

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// pattern checks p against a value sv of type t. It returns the condition
// under which p matches and a function declaring its bindings.
func (fc *fnCtx) pattern(p ast.Pattern, t types.Type, sv val) (string, func()) {
	none := func() {}
	switch x := p.(type) {
	case *ast.WildcardPat:
		return "true", none
	case *ast.BindPat:
		return "true", func() {
			v := fc.newVar(x.Name.Name, t, false)
			if isRow(t) {
				fc.addView(v, x.Name.Span.End, nil) // live as one that a let names
			}
			fc.c.def(fc.x.f, &x.Name, v)
			fc.bind(v, sv)
		}
	case *ast.LitPat:
		lv := fc.value(x.Lit, t)
		if lv.t == invalid {
			return fc.freshBool(), none
		}
		if lv.smt != "" && sv.smt != "" {
			return fmt.Sprintf("(= %s %s)", sv.smt, lv.smt), none
		}
		if _, ok := t.(*types.Text); !ok && !isFloat(t) {
			fc.errorf(diag.CheckMatch, x.Span, "a literal pattern does not apply to %s", t)
		}
		return fc.freshBool(), none
	case *ast.RangePat:
		it, ok := isInt(t)
		if !ok {
			fc.errorf(diag.CheckMatch, x.Span, "a range pattern applies to integers, not %s", t)
			return fc.freshBool(), none
		}
		lo := fc.value(x.Lo, it)
		hi := fc.value(x.Hi, it)
		if lo.smt == "" || hi.smt == "" {
			return fc.freshBool(), none
		}
		op := "<="
		if !x.Inclusive {
			op = "<"
		}
		return fmt.Sprintf("(and (<= %s %s) (%s %s %s))", lo.smt, sv.smt, op, sv.smt, hi.smt), none
	case *ast.SomePat:
		ot, ok := t.(*types.Optional)
		if !ok {
			fc.errorf(diag.CheckMatch, x.Span, "some(...) applies to optionals, not %s", t)
			return fc.freshBool(), none
		}
		inner := sv.content(ot.Elem)
		if inner.smt == "" && inner.len == "" && inner.path == "" && inner.in == nil {
			inner = fc.freshVal(ot.Elem)
		}
		g, bind := fc.pattern(x.Inner, ot.Elem, inner)
		if sv.some != "" {
			return "(and " + sv.some + " " + g + ")", bind
		}
		return fc.andFresh(g), bind
	case *ast.NonePat:
		if _, ok := t.(*types.Optional); !ok {
			fc.errorf(diag.CheckMatch, x.Span, "none applies to optionals, not %s", t)
		}
		if sv.some != "" {
			return "(not " + sv.some + ")", none
		}
		return fc.freshBool(), none
	case *ast.VariantPat:
		en, ok := t.(*types.Enum)
		if !ok {
			fc.errorf(diag.CheckMatch, x.Span, "%s is a variant pattern, but the value is %s", x.Name.Name, t)
			return fc.freshBool(), none
		}
		if x.Type != nil && x.Type.Name != en.Name {
			fc.errorf(diag.CheckMatch, x.Type.Span, "the value is %s, not %s", en, x.Type.Name)
		}
		i, ok := en.Variant(x.Name.Name)
		if !ok {
			fc.errorf(diag.CheckMatch, x.Name.Span, "%s has no variant %s", en, x.Name.Name)
			return fc.freshBool(), none
		}
		fc.c.info.Pats[p] = &VariantObj{Enum: en, Index: i}
		payload := en.Variants[i].Payload
		if len(x.Args) != len(payload) {
			fc.errorf(diag.CheckMatch, x.Span, "%s has %d values, the pattern gives %d", x.Name.Name, len(payload), len(x.Args))
			return fc.freshBool(), none
		}
		var binds []func()
		for j, a := range x.Args {
			_, b := fc.pattern(a, payload[j], fc.freshVal(payload[j]))
			binds = append(binds, b)
		}
		return fc.freshBool(), func() {
			for _, b := range binds {
				b()
			}
		}
	}
	return fc.freshBool(), none
}

// andFresh combines a sub-pattern's guard with an unknown condition.
func (fc *fnCtx) andFresh(g string) string {
	f := fc.freshBool()
	if g == "true" {
		return f
	}
	return "(and " + f + " " + g + ")"
}

// bind records that variable v holds value x.
func (fc *fnCtx) bind(v *Var, x val) {
	for _, f := range fc.equate(fc.st.ver[v], v.Type, x) {
		fc.assume(f)
	}
}

func irrefutable(p ast.Pattern) bool {
	switch p.(type) {
	case *ast.WildcardPat, *ast.BindPat:
		return true
	}
	return false
}

func (fc *fnCtx) matchExpr(e *ast.MatchExpr, want types.Type, isStmt bool) (val, bool) {
	sv := fc.value(e.X, nil)
	if sv.t == invalid {
		for _, a := range e.Arms {
			if b, ok := a.Body.(*ast.BlockExpr); ok {
				fc.blockValue(b.Block, nil, true)
			}
		}
		return bad(), false
	}
	base := fc.st.clone()
	var outs []armOut
	prior := "" // an arm before this one matched
	for _, a := range e.Arms {
		mark := len(fc.facts)
		fc.pushScope()
		p, bind := fc.pattern(a.Pat, sv.t, sv)
		g := p
		if prior != "" {
			g = "(and " + p + " (not " + prior + "))"
		}
		bind()
		fc.assume(g)
		v, l := fc.arm(a.Body, want, isStmt)
		fc.popScope()
		outs = append(outs, armOut{fc.endBranch(mark, base, g, l), v})
		if prior == "" {
			prior = p
		} else {
			either := fc.freshBool()
			fc.assume(fmt.Sprintf("(= %s (or %s %s))", either, prior, p))
			prior = either
		}
	}
	fc.checkExhaustive(e, sv.t)
	return fc.finishArms(outs, want, isStmt, e.Span)
}

func (fc *fnCtx) checkExhaustive(e *ast.MatchExpr, t types.Type) {
	for _, a := range e.Arms {
		if irrefutable(a.Pat) {
			return
		}
	}
	var missing []string
	switch tt := t.(type) {
	case *types.Enum:
		covered := map[int]bool{}
		for _, a := range e.Arms {
			vp, ok := a.Pat.(*ast.VariantPat)
			if !ok {
				continue
			}
			vo := fc.c.info.Pats[a.Pat]
			if vo == nil {
				return // already reported
			}
			if irrefutableArgs(vp) {
				covered[vo.Index] = true
			}
		}
		for i, v := range tt.Variants {
			if !covered[i] {
				missing = append(missing, v.Name)
			}
		}
	case *types.Optional:
		some, none := false, false
		for _, a := range e.Arms {
			switch p := a.Pat.(type) {
			case *ast.SomePat:
				if irrefutable(p.Inner) {
					some = true
				}
			case *ast.NonePat:
				none = true
			}
		}
		if !some {
			missing = append(missing, "some(_)")
		}
		if !none {
			missing = append(missing, "none")
		}
	case types.Basic:
		if tt != types.Bool {
			missing = append(missing, "_")
			break
		}
		seen := map[bool]bool{}
		for _, a := range e.Arms {
			if lp, ok := a.Pat.(*ast.LitPat); ok {
				if b, ok := lp.Lit.(*ast.BoolLit); ok {
					seen[b.Value] = true
				}
			}
		}
		if !seen[true] {
			missing = append(missing, "true")
		}
		if !seen[false] {
			missing = append(missing, "false")
		}
	case *types.Int:
		if gap := fc.intGap(e, tt); gap != "" {
			missing = append(missing, gap)
		}
	default:
		missing = append(missing, "_")
	}
	if len(missing) > 0 {
		fc.errorf(diag.CheckMatch, e.Span, "match is not exhaustive; missing %s", strings.Join(missing, ", ")).Expected = strings.Join(missing, ", ")
	}
}

// intGap returns the first value of t not covered by literal and range
// patterns, or "".
func (fc *fnCtx) intGap(e *ast.MatchExpr, t *types.Int) string {
	type iv struct{ lo, hi *big.Int }
	var ivs []iv
	lit := func(x ast.Expr) *big.Int {
		neg := false
		if u, ok := x.(*ast.Unary); ok {
			neg = true
			x = u.X
		}
		n, ok := x.(*ast.IntLit)
		if !ok {
			return nil
		}
		v, _ := ParseInt(n.Text)
		if v != nil && neg {
			v.Neg(v)
		}
		return v
	}
	for _, a := range e.Arms {
		switch p := a.Pat.(type) {
		case *ast.LitPat:
			if v := lit(p.Lit); v != nil {
				ivs = append(ivs, iv{v, v})
			}
		case *ast.RangePat:
			lo, hi := lit(p.Lo), lit(p.Hi)
			if lo == nil || hi == nil {
				continue
			}
			if !p.Inclusive {
				hi = new(big.Int).Sub(hi, big.NewInt(1))
			}
			ivs = append(ivs, iv{lo, hi})
		}
	}
	sort.Slice(ivs, func(i, j int) bool { return ivs[i].lo.Cmp(ivs[j].lo) < 0 })
	next := new(big.Int).Set(t.Lo)
	for _, r := range ivs {
		if r.lo.Cmp(next) > 0 {
			break
		}
		if r.hi.Cmp(next) >= 0 {
			next = new(big.Int).Add(r.hi, big.NewInt(1))
		}
	}
	if next.Cmp(t.Hi) > 0 {
		return ""
	}
	return next.String()
}
