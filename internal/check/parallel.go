// parallel for (spec 9.1): a loop whose parts run on several threads. It is
// proven as the loop it is on one thread, a part after the other; what is here
// besides is that no part sees another, so that the order does not show.
// What the functions it calls may do is in parallelreach.go.

package check

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// partsAhead is how many parts may have given a value that the second block has
// not had yet, where each takes so many bytes: as many as fit in 4 KiB, so that
// small parts do not wait for the one whose turn it is, but 32 at least and 256 at
// most. They are in the frame of the function. This is the only place that says
// so: the emitter gives the number to the runtime (ParallelInfo.Ahead).
func partsAhead(bytes int64) int64 { return min(max(4096/bytes, 32), 256) }

// waitingPart is what one of them takes: the value, or the failure of the part in
// a function that can fail, and that it is there.
func (fc *fnCtx) waitingPart(t types.Type) int64 {
	n := 8 + sizeOf(t)
	if fc.fn != nil && fc.fn.Err != nil {
		n += sizeOf(fc.fn.Err)
	}
	return n
}

// ParallelInfo is what the emitter needs to know of a parallel for.
type ParallelInfo struct {
	Number, At, End *Var
	Lists           []*Var     // the piece of each list; nil for a range
	Value           types.Type // what the first block gives, or nil
	Binder          *Var
	Ahead           int64  // how many values may wait for the second block, or 0
	Outside         []*Var // what it uses of the function it is in, in source order
}

// parLog is what the code of a block does, as place and access see it.
type parLog struct {
	places []ast.Expr // what it changes
	objs   []objUse
}

type objUse struct {
	o     Object
	write bool
	sp    ast.Span
}

// partFields are what a part has besides its lists.
var partFields = map[string]bool{"at": true, "end": true, "number": true}

func (fc *fnCtx) noLeave(s ast.Stmt) {
	what := "return"
	switch s.(type) {
	case *ast.BreakStmt:
		what = "break"
	case *ast.ContinueStmt:
		what = "continue"
	}
	fc.errorf(diag.CheckParallel, s.StmtSpan(), "%s would leave a parallel for, and every part of it runs to its end", what).Expected = "an if around the rest, or fail, which ends the function once every part has ended"
}

// noTestIn refuses fail and expect of a test in what runs on several threads:
// which of them failed first would depend on time.
func (fc *fnCtx) noTestIn(s ast.Stmt) {
	if fc.test == nil || fc.inBody == 0 {
		return
	}
	what := "fail"
	if _, ok := s.(*ast.ExpectStmt); ok {
		what = "expect"
	}
	fc.errorf(diag.CheckParallel, s.StmtSpan(), "%s ends the test, which only its own thread does", what).Expected = "the value given to the second block, and " + what + " there"
}

// partChanged reports whether the body of x changes the piece of a.
func (fc *fnCtx) partChanged(x *ast.ParallelStmt, a ast.SplitArg) bool {
	found := false
	fc.writesIn(x.Body, func(n *ast.Name) { found = found || n.Name == x.Var.Name+"."+a.Name })
	return found
}

// partNames checks what split and the body call things.
func (fc *fnCtx) partNames(x *ast.ParallelStmt) bool {
	part := x.Var.Name
	has := map[string]bool{}
	ok := true
	bad := func(sp ast.Span, expected, format string, args ...any) {
		fc.errorf(diag.CheckParallel, sp, format, args...).Expected = expected
		ok = false
	}
	for _, a := range x.Args {
		if _, isRange := a.Value.(*ast.RangeExpr); isRange {
			if len(x.Args) > 1 {
				bad(a.Value.ExprSpan(), "the range alone: "+part+".at and "+part+".end are where a part is in every list", "split cuts lists, or one range")
			}
			if a.Label != nil {
				bad(a.Label.Span, part+".at and "+part+".end", "a range has no name in a part")
			}
			continue
		}
		switch {
		case a.Name == "":
			bad(a.Value.ExprSpan(), "a list in a variable or a state", "split cuts a list that has a name")
		case partFields[a.Name]:
			bad(a.Value.ExprSpan(), "a name before it, as in xs: "+exprString(a.Value), "%s.%s is what every part has", part, a.Name)
		case has[a.Name]:
			bad(a.Value.ExprSpan(), "a name before it, as in second: "+exprString(a.Value), "two lists would be %s.%s", part, a.Name)
		}
		has[a.Name] = true
	}
	if !ok {
		return false
	}
	bound := func(id ast.Ident) {
		if id.Name == part {
			bad(id.Span, "another name", "%s is the part of the loop around this", part)
		}
	}
	ast.Walk(x.Body, func(n any) {
		switch n := n.(type) {
		case *ast.Name:
			field, dotted := strings.CutPrefix(n.Name, part+".")
			switch {
			case n.Name == part:
				bad(n.Span, part+".at, or a list of it", "%s is not a value: a part has lists, and where it is", part)
			case dotted && !has[field] && !partFields[field]:
				bad(n.Span, "one of the lists that split is given, "+part+".at, "+part+".end or "+part+".number", "a part has no %s", field)
			}
		case *ast.LetStmt:
			bound(n.Name)
		case *ast.VarStmt:
			bound(n.Name)
		case *ast.ForStmt:
			bound(n.Var)
		case *ast.ParallelStmt:
			bound(n.Var)
			if n.Binder != nil {
				bound(*n.Binder)
			}
		}
	})
	return ok
}

// splitPlan is what split was given.
type splitPlan struct {
	lists  []splitList
	lo, hi string // where the first part starts and the last ends
	least  *big.Int
	most   *big.Int // of hi
	size   val
	sizeOf *types.Int
	first  int // the ID of the first variable of the loop
}

type splitList struct {
	t      *types.Coll // of the piece
	root   *Var
	suffix string
	e      ast.Expr
	len    string
}

func (fc *fnCtx) splitList(x *ast.ParallelStmt, a ast.SplitArg) (splitList, bool) {
	l := splitList{e: a.Value}
	edit := fc.partChanged(x, a)
	var v val
	if edit {
		l.root, v, l.suffix, _ = fc.edited(a.Value, func(types.Type) bool { return true })
		if l.root == nil {
			return l, false
		}
	} else {
		v = fc.inPlace(a.Value, nil)
		l.root = v.root
	}
	fc.ran(a.Value)
	if v.t == invalid {
		return l, false
	}
	ct, ok := v.t.(*types.Coll)
	if !ok || ct.Kind == types.KindQueue {
		fc.errorf(diag.CheckType, a.Value.ExprSpan(), "split cuts a list or an array, found %s", v.t)
		return l, false
	}
	l.len = fc.lenOf(v)
	l.t = &types.Coll{Kind: types.KindList, Elem: ct.Elem, Cap: types.GrowMax, Grow: true, Lent: true, Edit: edit}
	return l, true
}

// split checks the arguments of split, once, before the loop.
func (fc *fnCtx) split(x *ast.ParallelStmt) (*splitPlan, bool) {
	p := &splitPlan{lo: "0", least: big.NewInt(0), most: big.NewInt(types.GrowMax)}
	ok := true
	for i, a := range x.Args {
		if r, isRange := a.Value.(*ast.RangeExpr); isRange {
			ok = fc.splitRange(p, r)
			break
		}
		l, fine := fc.splitList(x, a)
		ok = ok && fine
		if !ok {
			continue
		}
		p.lists = append(p.lists, l)
		if i == 0 {
			p.hi = l.len
			continue
		}
		first := exprString(x.Args[0].Value)
		fc.owe(diag.ProveIndex, a.Value.ExprSpan(),
			fmt.Sprintf("%s is not proven as long as %s, and split cuts both at the same places", exprString(a.Value), first),
			fmt.Sprintf("%s.len == %s.len", exprString(a.Value), first),
			"(= %[1]s %[2]s)", val{t: l.t, len: l.len}, val{t: l.t, len: p.hi})
	}
	for i, l := range p.lists {
		for _, m := range p.lists[:i] {
			if l.root == m.root && (l.t.Edit || m.t.Edit) && overlaps(l.e, []ast.Expr{m.e}) {
				fc.errorf(diag.CheckArgs, l.e.ExprSpan(), "%s is split twice; two lists of a part may not overlap when one is changed", l.root.Name)
				ok = false
			}
		}
	}
	p.size = fc.quantity(x.Size)
	it, isInteger := isInt(p.size.t)
	if !isInteger {
		if p.size.t != invalid {
			fc.errorf(diag.CheckType, x.Size.ExprSpan(), "the size of a part is an integer, found %s", p.size.t)
		}
		return p, false
	}
	p.sizeOf = it
	fc.owe(diag.ProveDivisor, x.Size.ExprSpan(), "the size of a part is not proven to be 1 or more", exprString(x.Size)+" >= 1", "(>= %[1]s 1)", p.size)
	return p, ok
}

func (fc *fnCtx) splitRange(p *splitPlan, r *ast.RangeExpr) bool {
	lo, hi, least, most, ok := fc.bounds(r)
	if !ok {
		return false
	}
	p.lo, p.hi, p.least, p.most = lo.smt, hi.smt, least, most
	if t := types.RangeOf(least, most); !t.Fits64() {
		fc.errorf(diag.CheckRange, r.Span, "the parts lie in %s..=%s, which does not fit I64 or U64", t.Lo, t.Hi).Expected = "bounds whose range fits I64 or U64"
		return false
	}
	return true
}

// partCount is the number of parts.
func (fc *fnCtx) partCount(p *splitPlan) string {
	total := fmt.Sprintf("(- %s %s)", p.hi, p.lo)
	if s := p.sizeOf; s.Lo.Cmp(s.Hi) == 0 && s.Lo.Sign() > 0 {
		return fmt.Sprintf("(ite (<= %s 0) 0 (div (+ %s %s) %s))", total, total, new(big.Int).Sub(s.Lo, big.NewInt(1)), s.Lo)
	}
	n := fc.newCounter()
	fc.assume(fmt.Sprintf("(<= 0 %s)", n))
	fc.assume(fmt.Sprintf("(<= %s (ite (<= %s 0) 0 %s))", n, total, total))
	return n
}

// partVars declares what a part has, at the head of the body.
func (fc *fnCtx) partVars(x *ast.ParallelStmt, p *splitPlan, info *ParallelInfo, k string) {
	last := maxOf([]*big.Int{p.least, new(big.Int).Sub(p.most, big.NewInt(1))})
	per := p.sizeOf.Lo
	if per.Sign() <= 0 {
		per = big.NewInt(1)
	}
	top := new(big.Int).Div(new(big.Int).Sub(last, p.least), per)
	newInt := func(name string, lo, hi *big.Int) (*Var, string) {
		v := fc.newVar(x.Var.Name+"."+name, types.RangeOf(lo, hi), false)
		return v, q(fc.st.ver[v])
	}
	var number, at, end string
	info.Number, number = newInt("number", big.NewInt(0), top)
	info.At, at = newInt("at", p.least, last)
	info.End, end = newInt("end", p.least, p.most)
	facts := []string{
		fmt.Sprintf("(= %s %s)", number, k),
		fmt.Sprintf("(<= %s %s)", p.lo, at),
		fmt.Sprintf("(< %s %s)", at, end),
		fmt.Sprintf("(<= %s %s)", end, p.hi),
		fmt.Sprintf("(<= (- %s %s) %s)", end, at, p.size.smt),
		fmt.Sprintf("(<= %s (- %s %s))", k, at, p.lo),
	}
	if s := p.sizeOf; s.Lo.Cmp(s.Hi) == 0 {
		facts = append(facts, fmt.Sprintf("(= %s (+ %s (* %s %s)))", at, p.lo, smtInt(s.Lo), k),
			fmt.Sprintf("(or (= %s %s) (= (- %s %s) %s))", end, p.hi, end, at, smtInt(s.Lo)))
	}
	for _, f := range facts {
		fc.assume(f)
	}
	info.Lists = nil
	for i, l := range p.lists {
		v := fc.newVar(x.Var.Name+"."+x.Args[i].Name, l.t, l.t.Edit)
		if l.t.Edit {
			v.Mode = ast.ModeInout
		}
		fc.assume(fmt.Sprintf("(= %s (- %s %s))", q(fc.st.ver[v]+"#len"), end, at))
		info.Lists = append(info.Lists, v)
	}
}

func (fc *fnCtx) parallelStmt(x *ast.ParallelStmt) {
	var p *splitPlan
	ok := fc.partNames(x)
	if ok {
		fc.inOrder(true, func() { p, ok = fc.split(x) })
	}
	if !ok {
		ast.Walk(x, func(n any) {
			if n, ok := n.(*ast.Name); ok {
				fc.scope.find(n.Name) // it is used, though not checked
			}
		})
		return
	}
	for _, l := range p.lists {
		if l.t.Edit { // no code of the loop sees the whole list, so once is enough
			fc.rewrite(l.root, l.suffix)
		}
	}
	info := &ParallelInfo{}
	fc.c.info.Parallels[x] = info
	if fc.fn != nil {
		fc.fn.Parallel = true
	} else {
		fc.test.Parallel = true
	}
	both := &ast.Block{Stmts: []ast.Stmt{x.Body}}
	if x.Order != nil {
		both.Stmts = append(both.Stmts, x.Order)
	}
	lp := fc.loopHead(x.Span, both)
	lp.ctrEntry, lp.ctrHi = "0", new(big.Int).Add(new(big.Int).Sub(p.most, p.least), big.NewInt(1))
	end := fc.partCount(p)
	lp.ctr = fc.newCounter()
	var first, second *parLog
	fc.turns(lp, both, func(loop *loopCtx) {
		loop.parallel = true
		fc.turnOf(lp, loop, func() (leaves bool) {
			fc.assume(fmt.Sprintf("(<= 0 %s)", lp.ctr))
			fc.assume(fmt.Sprintf("(< %s %s)", lp.ctr, end))
			first, second, leaves = fc.parts2(x, p, info, lp.ctr)
			return leaves
		})
	})
	fc.assume(fmt.Sprintf("(= %s %s)", lp.ctr, end))
	if x.Order != nil && info.Value != nil {
		each := fc.waitingPart(info.Value)
		info.Ahead = partsAhead(each)
		fc.frame += info.Ahead * each
	}
	if fc.trial == 0 {
		fc.noteParallel(x, p, info, first, second)
	}
}

// parts2 checks the two blocks once, for the part numbered k, and gives what
// each does, and whether one leaves.
func (fc *fnCtx) parts2(x *ast.ParallelStmt, p *splitPlan, info *ParallelInfo, k string) (first, second *parLog, leaves bool) {
	first, second = &parLog{}, &parLog{}
	logged := func(l *parLog, count *int, check func()) {
		fc.parLogs = append(fc.parLogs, l)
		*count++
		check()
		*count--
		fc.parLogs = fc.parLogs[:len(fc.parLogs)-1]
	}
	p.first = fc.nvars
	fc.pushScope()
	fc.partVars(x, p, info, k)
	var v val
	logged(first, &fc.inBody, func() { v, leaves = fc.blockValue(x.Body, nil, x.Order == nil) })
	fc.popScope()
	if x.Order != nil {
		v = fc.partValue(x, v)
		fc.pushScope()
		info.Value = v.t
		b := fc.newVar(x.Binder.Name, v.t, false)
		b.Owned = true
		fc.c.def(fc.x.f, x.Binder, b)
		fc.bind(b, v)
		info.Binder = b
		logged(second, &fc.inSecond, func() {
			_, out := fc.blockValue(x.Order, nil, true)
			leaves = leaves || out
		})
		fc.popScope()
	}
	return first, second, leaves
}

// partValue checks what the first block gives to the second.
func (fc *fnCtx) partValue(x *ast.ParallelStmt, v val) val {
	at := ast.Span{Start: x.Body.Span.End, End: x.Body.Span.End}
	if n := len(x.Body.Stmts); n > 0 {
		at = x.Body.Stmts[n-1].StmtSpan()
	}
	switch {
	case v.t == invalid:
		return v
	case v.t == types.Type(types.Unit), v.t == types.Type(types.Never):
		fc.errorf(diag.CheckParallel, at, "the first block gives no value to the second").Expected = "a last line that is the value of the part"
	case v.t == types.Type(types.None), v.untyped:
		fc.errorf(diag.CheckLiteral, at, "nothing says what type this value has").Expected = "a let with a type, and its name on the last line"
	case !handedOver(v.t):
		fc.errorf(diag.CheckParallel, at, "a part cannot give a %s: it is not a value of its own", v.t).Expected = "a copy of what the second block needs, in a value or a list with a max"
	default:
		return v
	}
	return bad()
}

// handedOver reports whether a value of type t may go from a part to the second
// block.
func handedOver(t types.Type) bool {
	switch t := t.(type) {
	case *types.View, *types.Capability, *types.Callback, *types.Result:
		return false
	case *types.Optional:
		return handedOver(t.Elem)
	}
	return !types.Lent(t) && !holdsOwned(t)
}
