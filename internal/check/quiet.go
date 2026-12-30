// Whether an else that binds the error does more than name it (spec 7.3).

package check

import (
	"maps"
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/types"
)

// A failure is looked at when something follows from it. An else |e| path
// is quiet when it only gives a value or leaves (return, break, continue)
// without failing, without a statement that acts (a call, an expect, a write
// to anything but a local variable) and without e in what it gives. Testing
// e splits the variants between paths, so
//
//	else |e| match e { Absent -> 9999, Invalid -> fail Bad }
//
// is quiet only for Absent, which is a decision: Invalid is passed on. When
// every variant reaches a quiet path, e was named and nothing came of it:
// match e { OutOfRange -> 0 } is else 0 written longer.

// variantSet is a set of variant names.
type variantSet map[string]bool

// variantsOf is all variants of e, or one that stands for whatever may fail.
func variantsOf(e *types.Enum) variantSet {
	if e == nil {
		return variantSet{"*": true}
	}
	out := variantSet{}
	for _, v := range e.Variants {
		out[v.Name] = true
	}
	return out
}

func (s variantSet) and(t variantSet) variantSet {
	out := maps.Clone(s)
	maps.DeleteFunc(out, func(v string, _ bool) bool { return !t[v] })
	return out
}

func (s variantSet) minus(t variantSet) variantSet {
	out := maps.Clone(s)
	maps.DeleteFunc(out, func(v string, _ bool) bool { return t[v] })
	return out
}

func (s variantSet) or(t variantSet) variantSet {
	out := variantSet{}
	maps.Copy(out, s)
	maps.Copy(out, t)
	return out
}

// quietVariants is the set of variants of all for which the else branch x
// of a handled expression that binds e reaches a quiet end.
func (fc *fnCtx) quietVariants(x ast.Expr, e string, all variantSet, pending *bool) variantSet {
	q := quiet{fc: fc, e: e, pending: pending}
	return q.expr(x, all)
}

// quiet walks an else branch. e is the error's name; payload holds the names
// a match on e binds to its values, which are e as much as e is. decide is
// set when the branch is the body of a function given e: there a match
// whose arms give different values is a translation of e, and a use.
type quiet struct {
	fc      *fnCtx
	e       string
	payload []string
	decide  bool
	gives   map[string]bool // with decide: the values the paths give
	// pending, when set, is told that a call was counted as acting only
	// because its function is checked later (chanActs).
	pending *bool
}

// give records a value a quiet path gives.
func (q quiet) give(x ast.Expr) {
	if q.gives != nil && x != nil {
		q.gives[exprString(x)] = true
	}
}

// names reports whether n mentions e or a value bound from it, other than
// as the argument of a function that does nothing with it.
func (q quiet) names(n any) (found bool) {
	of := append([]string{q.e}, q.payload...)
	// The names inside arguments given to functions that ignore them. A call
	// is seen before what is in it.
	inert := map[*ast.Name]bool{}
	ast.Walk(n, func(x any) {
		switch x := x.(type) {
		case *ast.Name:
			found = found || slices.Contains(of, x.Name) && !inert[x]
		case *ast.Call:
			ci := q.fc.c.info.Calls[x]
			if ci == nil || ci.Func == nil {
				return
			}
			for i, a := range ci.Args {
				if a != nil && i < len(ci.Func.Params) && !q.fc.c.usesParam(ci.Func, i) {
					ast.Walk(a, func(y any) {
						if nm, ok := y.(*ast.Name); ok {
							inert[nm] = true
						}
					})
				}
			}
		}
	})
	return found
}

// follows reports whether something follows from the failure in x, which a
// statement of the branch computes: it is named, x acts, or x fails itself.
func (q quiet) follows(x ast.Expr) bool {
	return x != nil && (q.names(x) || q.acts(x) || hasPropagate(x))
}

// usesParam reports whether the function f does something with its i-th
// parameter: some path fails, acts, or gives a value from it. A function
// whose every path ignores the parameter turns a failure into nothing:
// fn swallow(e: E) -> U8 { return 0 }.
func (c *checker) usesParam(f *Func, i int) bool {
	if f.Decl == nil || f.Decl.Body == nil || f.Foreign != nil {
		return true
	}
	key := usesKey{f, i}
	if v, ok := c.uses[key]; ok {
		return v
	}
	c.uses[key] = true // recursion: assume it does
	p := f.Params[i]
	en, _ := p.Type.(*types.Enum)
	all := variantsOf(en)
	q := quiet{fc: &fnCtx{c: c}, e: p.Name, decide: true}
	v := len(q.seq(f.Decl.Body.Stmts, all)) < len(all)
	if !v && len(all) > 1 {
		// Every path is quiet; it still translates the error when two
		// variants reach different values: if e == Partial { return -2 }.
		var first map[string]bool
		for name := range all {
			q.gives = map[string]bool{}
			q.seq(f.Decl.Body.Stmts, variantSet{name: true})
			if first == nil {
				first = q.gives
			} else if !maps.Equal(first, q.gives) {
				v = true
				break
			}
		}
	}
	c.uses[key] = v
	return v
}

type usesKey struct {
	f *Func
	i int
}

// acts reports whether n calls something that changes what is outside the
// function's locals: a capability, a table or state, an inout argument.
func (q quiet) acts(n any) bool {
	found := false
	ast.Walk(n, func(x any) {
		if c, ok := x.(*ast.Call); ok && !found && q.callActs(c) {
			found = true
		}
		if _, ok := x.(*ast.GoExpr); ok {
			found = true // a task runs on: starting one is acting
		}
		if s, ok := x.(*ast.SelectStmt); ok && selectActs(s) {
			found = true
		}
	})
	return found
}

func (q quiet) callActs(c *ast.Call) bool {
	ci := q.fc.c.info.Calls[c]
	if ci == nil {
		return true // not resolved: assume it acts
	}
	if f := ci.Func; f != nil {
		if f.Foreign != nil || len(f.Writes) > 0 {
			return true
		}
		if reachesChan(f) {
			// A channel is shared with another thread: a function that
			// sends, receives, closes or joins on it acts.
			known, acts := q.fc.c.chanActsOf(f)
			if !known {
				if q.pending != nil {
					*q.pending = true
				}
				return true
			}
			if acts {
				return true
			}
		}
		for i, p := range f.Params {
			if _, ok := p.Type.(*types.Capability); ok {
				return true
			}
			if (p.Mode == ast.ModeInout || p.Mode == ast.ModeSet) && i < len(ci.Args) && !q.local(ci.Args[i]) {
				return true
			}
		}
		return false
	}
	if ci.Variant != nil {
		return false
	}
	if ci.does(shows | makes) {
		return true // a channel is shared with another thread, a local one too
	}
	if !ci.does(changes | lends) {
		return false // to read a state or a table is not to act
	}
	if ci.Recv != nil {
		return !q.local(ci.Recv)
	}
	return !q.local(ci.Args[0])
}

// selectActs reports whether a select sends or receives: one whose arms
// only look whether channels are closed does neither.
func selectActs(s *ast.SelectStmt) bool {
	for _, a := range s.Arms {
		if a.Kind == ast.SelectRecv || a.Kind == ast.SelectSend {
			return true
		}
	}
	return false
}

// reachesChan reports whether a parameter of f, or a state it may read, holds a
// channel or a task. f itself says so, for what it calls too.
func reachesChan(f *Func) bool {
	for _, p := range f.Params {
		if holdsChan(p.Type) {
			return true
		}
	}
	for o := range f.Reads {
		if so, ok := o.(*StateObj); ok && holdsChan(so.Type) {
			return true
		}
	}
	return false
}

// chanActsOf reports whether calling f sends, receives, closes or joins,
// or starts a task, itself or through a function it calls. known is false
// while f, or a function it reaches, has not been checked yet, so that
// what its calls are is not known.
func (c *checker) chanActsOf(f *Func) (known, acts bool) {
	if f.Decl == nil || f.Decl.Body == nil || f.Foreign != nil {
		return true, f.Foreign != nil
	}
	if !f.Checked {
		return false, false
	}
	if acts, ok := c.chanActs[f]; ok {
		return true, acts
	}
	c.chanActs[f] = false // recursion: the walk under way decides
	known, acts = true, false
	ast.Walk(f.Decl.Body, func(x any) {
		if acts || !known {
			return
		}
		switch x := x.(type) {
		case *ast.GoExpr:
			acts = true
		case *ast.SelectStmt:
			acts = selectActs(x)
		case *ast.Call:
			ci := c.info.Calls[x]
			switch {
			case ci == nil:
				acts = true // not resolved: assume it acts
			case ci.does(shows):
				acts = true
			case ci.Func != nil && reachesChan(ci.Func):
				k, a := c.chanActsOf(ci.Func)
				known, acts = k, a
			}
		}
	})
	if !known {
		delete(c.chanActs, f)
		return false, false
	}
	c.chanActs[f] = acts
	return true, acts
}

// holdsChan reports whether a value of t holds a channel or a task, in a list
// too: a call given one may send, close or join, which acts.
func holdsChan(t types.Type) bool {
	return types.Holds(t, func(u types.Type) bool {
		_, isChan := u.(*types.Chan)
		return isChan || isTask(u)
	})
}

// local reports whether the place x is rooted in a variable of this
// function that nothing outside it sees: not a parameter passed inout or
// set, not a capability, a state or a table.
func (q quiet) local(x ast.Expr) bool {
	v, ok := q.fc.c.info.Refs[ast.Root(x)].(*Var)
	if !ok {
		return false
	}
	switch v.Type.(type) {
	case *types.Capability, *types.View:
		return false // the outside world, a row of a table
	}
	return !v.Param || v.Mode == ast.ModeLet || v.Mode == ast.ModeSink
}

// bound collects the names a pattern binds.
func bound(p ast.Pattern, out []string) []string {
	switch p := p.(type) {
	case *ast.BindPat:
		return append(out, p.Name.Name)
	case *ast.VariantPat:
		for _, a := range p.Args {
			out = bound(a, out)
		}
	}
	return out
}

// expr is the quiet set of x reached with the variants s, whether x gives
// the branch's value or is a statement.
func (q quiet) expr(x ast.Expr, s variantSet) variantSet {
	switch x := x.(type) {
	case *ast.BlockExpr:
		return q.seq(x.Block.Stmts, s)
	case *ast.LeaveExpr:
		return q.seq([]ast.Stmt{x.Stmt}, s)
	case *ast.IfExpr:
		return q.ifThen(x, nil, s)
	case *ast.MatchExpr:
		return q.match(x, nil, s)
	case *ast.Paren:
		return q.expr(x.X, s)
	}
	if q.names(x) || q.acts(x) {
		return variantSet{}
	}
	q.give(x)
	return s
}

// seq is the quiet set of a run of statements reached with s.
func (q quiet) seq(stmts []ast.Stmt, s variantSet) variantSet {
	for i, st := range stmts {
		if len(s) == 0 {
			return s
		}
		rest := stmts[i+1:]
		last := len(rest) == 0
		switch st := st.(type) {
		case *ast.FailStmt, *ast.ExpectStmt:
			return variantSet{}
		case *ast.ReturnStmt:
			switch v := st.Value.(type) {
			case *ast.MatchExpr, *ast.IfExpr, *ast.BlockExpr, *ast.Paren:
				return q.expr(v, s)
			}
			if st.Value != nil && (q.names(st.Value) || q.acts(st.Value)) {
				return variantSet{}
			}
			q.give(st.Value)
			return s
		case *ast.BreakStmt, *ast.ContinueStmt:
			return s
		case *ast.ExprStmt:
			switch x := st.X.(type) {
			case *ast.IfExpr:
				return q.ifThen(x, rest, s)
			case *ast.MatchExpr:
				return q.match(x, rest, s)
			case *ast.LeaveExpr:
				return q.seq([]ast.Stmt{x.Stmt}, s)
			case *ast.BlockExpr:
				return q.seq(slices.Concat(x.Block.Stmts, rest), s)
			}
			if q.follows(st.X) {
				return variantSet{}
			}
			if last {
				q.give(st.X)
				return s // the value of the branch
			}
		case *ast.LetStmt:
			if q.follows(st.Value) {
				return variantSet{}
			}
		case *ast.VarStmt:
			if q.follows(st.Value) {
				return variantSet{}
			}
		case *ast.AssignStmt:
			if !q.local(st.Target) || q.follows(st.Value) {
				return variantSet{}
			}
		default:
			// loops, defer, nested blocks: assume they act.
			return variantSet{}
		}
	}
	return s
}

// ifThen is the quiet set of an if reached with s, followed by rest when it
// is a statement.
func (q quiet) ifThen(x *ast.IfExpr, rest []ast.Stmt, s variantSet) variantSet {
	yes, no := s, s
	if x.Cond.Pat != nil || q.names(x.Cond.X) {
		t, ok := q.test(x.Cond.X, s)
		if x.Cond.Pat != nil || !ok {
			return variantSet{} // a predicate of e is a look at it
		}
		yes, no = s.and(t), s.minus(t)
	} else if q.acts(x.Cond.X) {
		return variantSet{}
	}
	out := q.seq(slices.Concat(x.Then.Stmts, rest), yes)
	switch el := x.Else.(type) {
	case nil:
		return out.or(q.seq(rest, no))
	case *ast.BlockExpr:
		return out.or(q.seq(slices.Concat(el.Block.Stmts, rest), no))
	case *ast.IfExpr:
		return out.or(q.ifThen(el, rest, no))
	}
	return variantSet{}
}

// match is the quiet set of a match reached with s.
func (q quiet) match(x *ast.MatchExpr, rest []ast.Stmt, s variantSet) variantSet {
	onE := false
	if n, ok := x.X.(*ast.Name); ok && n.Name == q.e {
		onE = true
	} else if q.names(x.X) || q.acts(x.X) {
		return variantSet{}
	}
	if onE && q.decide && translates(x) {
		return variantSet{}
	}
	left := s
	out := variantSet{}
	for _, a := range x.Arms {
		got := s
		if onE {
			switch p := a.Pat.(type) {
			case *ast.VariantPat:
				got = left.and(variantSet{p.Name.Name: true})
			case *ast.WildcardPat, *ast.BindPat:
				got = left
			default:
				return variantSet{}
			}
			if irrefutableArgs(a.Pat) {
				left = left.minus(got)
			}
		}
		q := q
		if onE {
			q.payload = bound(a.Pat, append([]string(nil), q.payload...))
		}
		var arm variantSet
		switch b := a.Body.(type) {
		case *ast.BlockExpr:
			arm = q.seq(slices.Concat(b.Block.Stmts, rest), got)
		case *ast.LeaveExpr:
			arm = q.seq([]ast.Stmt{b.Stmt}, got)
		default:
			arm = q.expr(b, got)
			if rest != nil && len(arm) > 0 {
				arm = q.seq(rest, arm)
			}
		}
		out = out.or(arm)
	}
	return out
}

// test is the set of variants for which cond, a test of e with == and !=
// joined by &&, || and !, is true.
func (q quiet) test(c ast.Expr, all variantSet) (variantSet, bool) {
	switch c := c.(type) {
	case *ast.Paren:
		return q.test(c.X, all)
	case *ast.Unary:
		if c.Op.String() == "!" {
			t, ok := q.test(c.X, all)
			return all.minus(t), ok
		}
	case *ast.Binary:
		switch c.Op.String() {
		case "&&", "||":
			a, ok1 := q.test(c.X, all)
			b, ok2 := q.test(c.Y, all)
			if c.Op.String() == "&&" {
				return a.and(b), ok1 && ok2
			}
			return a.or(b), ok1 && ok2
		case "==", "!=":
			v := ""
			if n, ok := c.X.(*ast.Name); ok && n.Name == q.e {
				v = variantName(c.Y)
			} else if n, ok := c.Y.(*ast.Name); ok && n.Name == q.e {
				v = variantName(c.X)
			}
			if v == "" {
				return nil, false
			}
			t := all.and(variantSet{v: true})
			if c.Op.String() == "!=" {
				t = all.minus(t)
			}
			return t, true
		}
	}
	return nil, false
}

// variantName is the variant a bare name or a variant with values names.
func variantName(x ast.Expr) string {
	switch x := x.(type) {
	case *ast.Name:
		return x.Name
	case *ast.Call:
		if n, ok := x.Fn.(*ast.Name); ok {
			return n.Name
		}
	case *ast.Member:
		return x.Name.Name
	}
	return ""
}

func hasPropagate(n any) bool {
	found := false
	ast.Walk(n, func(x any) {
		if h, ok := x.(*ast.Handled); ok && (h.Kind == ast.HandlePropagate || (h.Kind == ast.HandleElse && leaveFails(h.Expr))) {
			found = true
		}
	})
	return found
}

// leaveFails reports whether an else branch is a fail.
func leaveFails(x ast.Expr) bool {
	switch x := x.(type) {
	case *ast.LeaveExpr:
		_, ok := x.Stmt.(*ast.FailStmt)
		return ok
	case *ast.BlockExpr:
		return blockFails(x.Block)
	}
	return false
}

// irrefutableArgs reports whether a pattern matches every value of its
// variant, so later arms never see that variant.
func irrefutableArgs(p ast.Pattern) bool {
	v, ok := p.(*ast.VariantPat)
	if !ok {
		return true
	}
	for _, a := range v.Args {
		if !irrefutable(a) {
			return false
		}
	}
	return true
}

// translates reports whether the arms of a match give at least two
// different values: the match maps the variants to something.
func translates(x *ast.MatchExpr) bool {
	seen := map[string]bool{}
	for _, a := range x.Arms {
		var v ast.Expr
		switch b := a.Body.(type) {
		case *ast.BlockExpr:
			if n := len(b.Block.Stmts); n > 0 {
				switch st := b.Block.Stmts[n-1].(type) {
				case *ast.ExprStmt:
					v = st.X
				case *ast.ReturnStmt:
					v = st.Value
				}
			}
		case *ast.LeaveExpr:
			if r, ok := b.Stmt.(*ast.ReturnStmt); ok {
				v = r.Value
			}
		default:
			v = b
		}
		if v != nil {
			seen[exprString(v)] = true
		}
	}
	return len(seen) > 1
}
