package check

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

// SiteKind names a way a program can carry on past a problem instead of
// failing (spec 15.1).
type SiteKind string

const (
	SiteFallback SiteKind = "fallback" // a failed result replaced by a value
	SiteLeave    SiteKind = "leave"    // a failed result turned into return, break or continue
	SiteInferred SiteKind = "inferred" // a contract clause a tool guessed
	// SiteModular is arithmetic on a Wrap that may wrap. Wrapping is what
	// Wrap declares, so it is never counted at run time or an error; it is
	// listed so a reviewer sees every place a value can wrap, and a counter
	// declared Wrap to dodge a proof does not wrap unseen.
	SiteModular SiteKind = "modular"
)

// Site is one place where the program can carry on past a problem: `blaise
// audit` lists them, and at run time the program counts each hit.
type Site struct {
	Kind SiteKind
	File string
	Span ast.Span
	Func string // the enclosing function, or the foreign function of a clause
	What string // the source, as one line
	// Audited is set when the solver was asked whether the problem can
	// happen. Never is its answer that it cannot, Always that it happens
	// every time the site runs, which is almost surely a mistake.
	Audited bool
	Never   bool
	Always  bool
}

// Reach is what the solver said about a site: "never", "always", "can"
// when it is neither, or "unknown" when nobody asked (a contract clause, or
// no solver).
func (s *Site) Reach() string {
	switch {
	case !s.Audited:
		return "unknown"
	case s.Never:
		return "never"
	case s.Always:
		return "always"
	}
	return "can"
}

// Options change what Check does beyond checking.
type Options struct {
	// Audit asks the solver, for every site, whether the problem it hides
	// can happen at all. It costs one query per site.
	Audit bool
}

// site records a site in code outside tests. When the checker audits,
// never asks the solver whether the problem cannot happen, and always
// whether it cannot be avoided.
func (fc *fnCtx) site(kind SiteKind, sp ast.Span, what string, never, always func() bool) {
	if fc.trial > 0 || fc.test != nil || fc.fn == nil {
		return
	}
	key := fmt.Sprintf("%s:%d:%d:%s", fc.x.f.Path, sp.Start.Line, sp.Start.Col, kind)
	if fc.c.siteSeen[key] {
		return
	}
	fc.c.siteSeen[key] = true
	s := &Site{Kind: kind, File: fc.x.f.Path, Span: sp, Func: fc.fn.Name, What: what}
	fc.c.info.Sites = append(fc.c.info.Sites, s)
	if fc.c.solver == nil || never == nil {
		return
	}
	if fc.c.opts.Audit {
		s.Audited = true
		s.Never = never()
	}
	// Code the solver shows unreachable proves anything; it is not a mistake
	// of this site.
	if s.Never || always == nil || !always() || fc.holds(fc.facts, "false") {
		return
	}
	s.Always = true
	msg := map[SiteKind]string{
		SiteFallback: "fails every time it runs here, so its else branch always replaces it",
		SiteLeave:    "fails every time it runs here, so its else branch always leaves",
	}[kind]
	subject, _, _ := strings.Cut(what, " else ")
	fc.errorf(diag.ProveAlways, sp, "%s %s", subject, msg)
}

// handledSite records an `else` that does not fail: a fallback value, or a
// leave other than fail. errFacts hold on the failing path.
func (fc *fnCtx) handledSite(e *ast.Handled, hi *HandleInfo, okFacts, errFacts []string) {
	if e.Kind != ast.HandleElse || hi.Optional || e.Binder != nil && !strings.HasPrefix(e.Binder.Name, "_") || leaveFails(e.Expr) {
		// An optional's none is a value, not a failure; a bound error is
		// looked at, unless its name says it is not used (C030).
		return
	}
	kind, how := SiteFallback, "{ ... }"
	switch x := e.Expr.(type) {
	case *ast.LeaveExpr:
		kind = SiteLeave
		switch st := x.Stmt.(type) {
		case *ast.ReturnStmt:
			how = "return"
			if st.Value != nil {
				v := exprString(st.Value)
				if fc.result != nil && fc.result.String() == "Exit" && (v == "Exit.Failure" || v == "Failure") {
					return // main reports the failure
				}
				how += " " + v
			}
		case *ast.BreakStmt:
			how = "break"
		case *ast.ContinueStmt:
			how = "continue"
		}
	case *ast.BlockExpr:
	default:
		how = exprString(e.Expr)
	}
	what := exprString(e.X) + " else " + how
	if hi.Err != nil {
		what += " (discards " + hi.Err.Name + ")"
	}
	if fc.trial == 0 && fc.test == nil && fc.fn != nil {
		hi.Site = kind
	}
	fc.site(kind, e.Span, what,
		func() bool { return fc.cannotBe(errFacts) },
		func() bool { return fc.cannotBe(okFacts) })
}

// cannotBe reports whether facts contradict what is known here.
func (fc *fnCtx) cannotBe(facts []string) bool {
	return fc.holds(slices.Concat(fc.facts, facts), "false")
}

// unseen reports an else that hides a failure (spec 7.3): else ignore, a
// fallback or a leave that does not bind the error, or one that binds it and
// never names it. A failure is passed on (?, else fail) or looked at. An
// else the solver proves is never taken hides nothing.
func (fc *fnCtx) unseen(e *ast.Handled, hi *HandleInfo, okFacts, errFacts []string) {
	if fc.trial > 0 || (fc.fn == nil && fc.test == nil) {
		return
	}
	if e.Kind != ast.HandleElse || hi.Optional || leaveFails(e.Expr) {
		return // none is a value, not a failure
	}
	how := "replaces the failure with a value"
	if _, leaves := e.Expr.(*ast.LeaveExpr); leaves {
		how = "leaves on the failure"
	}
	subject := exprString(e.X)
	name := ""
	if e.Binder != nil {
		name = e.Binder.Name
	}
	all := variantsOf(hi.Err)
	pending := false
	if len(fc.quietVariants(e.Expr, name, all, &pending)) < len(all) && !pending {
		return // some path passes it on, uses it, or leaves a trace
	}
	switch {
	case e.Binder == nil:
		how += " without looking at it or leaving a trace"
	case !namesVar(e.Expr, name):
		how = "binds the failure as " + name + " and neither looks at it nor leaves a trace"
	default:
		how = "names " + name + ", but whichever failure it is, some path gives a value or leaves without failing, acting or using it"
	}
	key := fmt.Sprintf("%s:%d:%d:unseen", fc.x.f.Path, e.Span.Start.Line, e.Span.Start.Col)
	if fc.c.siteSeen[key] {
		return
	}
	fc.c.siteSeen[key] = true
	if fc.cannotBe(errFacts) {
		return
	}
	if (e.Binder == nil || namesVar(e.Expr, e.Binder.Name)) && fc.test == nil && fc.cannotBe(okFacts) {
		return // V009 says so already
	}
	report := func() {
		fc.errorf(diag.ProveSeen, e.Span, "%s can fail, and its else branch %s", subject, how).Expected = "?, else fail ..., or an else that uses e or leaves a trace"
	}
	if !pending {
		report()
		return
	}
	// A call in the branch was counted as acting only because its
	// function is checked after this one: decide once every body is.
	fc.c.unseenLater = append(fc.c.unseenLater, func() {
		if len(fc.quietVariants(e.Expr, name, all, nil)) == len(all) {
			report()
		}
	})
}

// namesVar reports whether n mentions the name.
func namesVar(n any, name string) bool {
	found := false
	ast.Walk(n, func(x any) {
		if nm, ok := x.(*ast.Name); ok && nm.Name == name {
			found = true
		}
	})
	return found
}

// blockFails reports whether a block ends in fail.
func blockFails(b *ast.Block) bool {
	if b == nil || len(b.Stmts) == 0 {
		return false
	}
	_, ok := b.Stmts[len(b.Stmts)-1].(*ast.FailStmt)
	return ok
}

// ContractSites lists the clauses of the project's contracts that a tool
// inferred and nobody has confirmed: `from inferred`.
func ContractSites(p *project.Project) []*Site {
	var out []*Site
	for _, f := range p.Imports {
		if f.AST == nil {
			continue
		}
		for _, it := range f.AST.Items {
			if t, ok := it.(*ast.TypeDecl); ok && t.Owned != nil && t.Owned.BlocksOrigin != nil && t.Owned.BlocksOrigin.Name == "inferred" {
				out = append(out, &Site{Kind: SiteInferred, File: f.Path, Span: t.Owned.BlocksOrigin.Span, Func: t.Name.Name, What: "never blocks"})
			}
			fn, ok := it.(*ast.FnDecl)
			if !ok || fn.Foreign == nil {
				continue
			}
			add := func(o *ast.Origin, sp ast.Span, what string) {
				if o != nil && o.Name == "inferred" {
					out = append(out, &Site{Kind: SiteInferred, File: f.Path, Span: sp, Func: fn.Name.Name, What: what})
				}
			}
			for _, c := range fn.Clauses {
				what := "clause"
				if c.Expr != nil {
					what = clauseWord(c.Kind) + " " + exprString(c.Expr)
				}
				add(c.Origin, c.Span, what)
			}
			fs := fn.Foreign
			for _, r := range fs.Results {
				v := r.Err.Name
				if r.Variant != nil {
					v += "." + r.Variant.Name
				}
				add(r.Origin, r.Span, "result "+r.Test+" -> "+v)
			}
			for _, s := range fs.Sets {
				add(s.Origin, s.Span, "sets "+s.Param.Name+".len = result")
			}
			switch {
			case fs.Nothrow:
				add(fs.ThrowsOrigin, fn.Span, "nothrow")
			case fs.Throws != nil:
				add(fs.ThrowsOrigin, fs.Throws.Span, "throws "+fs.Throws.Name)
			}
			if fs.NeverBlocks {
				add(fs.BlocksOrigin, fs.BlocksSpan, "never blocks")
			}
		}
	}
	return out
}

func clauseWord(k ast.ClauseKind) string {
	switch k {
	case ast.ClauseRequires:
		return "requires"
	case ast.ClauseEnsures:
		return "ensures"
	}
	return strings.ToLower(fmt.Sprint(k))
}
