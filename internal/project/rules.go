package project

import (
	"fmt"
	"path"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
)

// Size limits, spec section 2.2.
const (
	MaxFnLines   = 60
	MaxFileLines = 500
	MaxNesting   = 4
	MaxParams    = 6
	// The most parts a module has beside its .blz (spec 2).
	MaxModuleParts = 8
)

// Sections, spec section 2.1. A file's items must have non-decreasing
// section numbers.
const (
	secUse = iota
	secConst
	secType
	secError
	secTable
	secState
	secPublicFn
	secPrivateFn
	secExample // .api.blz
	secTest    // .test.blz
)

var sectionNames = map[int]string{
	secUse: "use", secConst: "const", secType: "type and enum",
	secError: "error", secTable: "table", secState: "state",
	secPublicFn: "public functions", secPrivateFn: "private functions",
	secExample: "example", secTest: "test",
}

// sectionOf is the section of the items that start with a word, but for functions,
// examples and tests, where it depends on the file.
var sectionOf = map[string]int{
	"const": secConst, "type": secType, "enum": secType,
	"error": secError, "table": secTable, "state": secState,
}

func itemKind(it ast.Item) string {
	word, _ := ast.Head(it)
	return word
}

// section returns the section of an item; public reports whether a function
// is declared in the module's .api.blz. ok is false for items the file kind
// does not allow.
func section(f *SourceFile, it ast.Item, public map[string]bool) (sec int, ok bool, why string) {
	if f.IsTest {
		// The tests are apart from the code, so that neither takes the
		// other's lines (spec 2). A .test.blz holds the tests and what only
		// they use: private helpers, read as if they were in the .blz.
		switch d := it.(type) {
		case *ast.TestDecl:
			if d.IsExample {
				return 0, false, "example blocks belong in the .api.blz"
			}
			return secTest, true, ""
		case *ast.FnDecl:
			if public[d.Name.Name] {
				return 0, false, fmt.Sprintf("%s is public; its body belongs in the .blz", d.Name.Name)
			}
		}
	}
	word := itemKind(it)
	if f.IsPart && (word == "table" || word == "state") {
		return 0, false, fmt.Sprintf("a module's %ss are declared in its .blz, not in a part", word)
	}
	if sec, ok := sectionOf[word]; ok {
		return sec, true, ""
	}
	if fn, ok := it.(*ast.FnDecl); ok {
		if f.IsSurface || public[fn.Name.Name] {
			return secPublicFn, true, ""
		}
		return secPrivateFn, true, ""
	}
	switch {
	case f.IsSurface && word == "example":
		return secExample, true, ""
	case f.IsSurface:
		return 0, false, "test blocks belong in the .test.blz; the .api.blz has example blocks"
	case word == "example":
		return 0, false, "example blocks belong in the .api.blz; test blocks in the .test.blz"
	}
	return 0, false, "test blocks belong in the .test.blz beside this file"
}

// moreRoom says where the rest of a file that is too long goes (spec 2).
func moreRoom(f *SourceFile) string {
	dir := strings.TrimSuffix(f.Path, ".blz")
	switch {
	case f.IsMain || f.IsSurface || f.IsContract:
		return "move what belongs together into a module of its own"
	case f.IsPart:
		dir = path.Dir(f.Path)
	}
	return "move functions into " + dir + "/<part>.blz, which is the same module and sees its private names"
}

func checkFile(f *SourceFile, diags *diag.List) {
	if f.AST == nil {
		return
	}
	// A .test.blz has no line limit: its tests take no room from the code, and
	// a module's cases are as many as its behaviours.
	if !f.IsTest && f.AST.Lines > MaxFileLines {
		diags.Errorf(diag.SizeFileLines, f.Path, point(MaxFileLines+1), "file has %d lines; the limit is %d", f.AST.Lines, MaxFileLines).Expected = fmt.Sprintf("at most %d lines; %s", MaxFileLines, moreRoom(f))
	}
	checkSections(f, nil, diags)
	for _, it := range f.AST.Items {
		checkNames(f, it, diags)
		checkSizes(f, it, diags)
	}
	for _, u := range f.AST.Uses {
		for _, seg := range u.Path {
			if !isSnake(seg.Name) {
				diags.Errorf(diag.NameValue, f.Path, seg.Span.Range(), "module name %s must be snake_case", seg.Name)
			}
		}
	}
}

// checkSections reports items out of order. For a .blz, public lists the
// functions of its .api.blz; it is filled in by checkPair, which calls this
// again, so the first call skips .blz files of a module.
func checkSections(f *SourceFile, public map[string]bool, diags *diag.List) {
	if !f.IsSurface && !f.IsMain && public == nil {
		return // checked by checkPair, which knows the public functions
	}
	firstItemLine := 0
	if len(f.AST.Items) > 0 {
		firstItemLine = f.AST.Items[0].ItemSpan().Start.Line
	}
	for _, u := range f.AST.Uses {
		if firstItemLine != 0 && u.Span.Start.Line > firstItemLine {
			diags.Errorf(diag.SecOrder, f.Path, u.Span.Range(), "use must come before every other item")
		}
	}
	type placed struct {
		it  ast.Item
		sec int
		r   diag.Range
	}
	var items []placed
	for _, it := range f.AST.Items {
		sec, ok, why := section(f, it, public)
		r := ast.Span{Start: it.ItemSpan().Start, End: it.ItemSpan().Start}.Range()
		r.End.Col += len(itemKind(it))
		if !ok {
			diags.Errorf(diag.SecNotAllowed, f.Path, r, "%s is not allowed here: %s", itemKind(it), why)
			continue
		}
		items = append(items, placed{it, sec, r})
	}
	// Keep the longest run of items already in order and report the rest,
	// so one misplaced item gives one error.
	secs := make([]int, len(items))
	for i, x := range items {
		secs[i] = x.sec
	}
	keep := longestNonDecreasing(secs)
	for i, x := range items {
		if keep[i] {
			continue
		}
		label := sectionLabel(x.it, x.sec)
		var d *diag.Diagnostic
		after := ""
		for j := range items {
			if keep[j] && items[j].sec > x.sec {
				d = diags.Errorf(diag.SecOrder, f.Path, x.r, "%s must come before %s", label, sectionLabel(items[j].it, items[j].sec))
				break
			}
			if keep[j] {
				after = sectionLabel(items[j].it, items[j].sec)
			}
		}
		if d == nil {
			d = diags.Errorf(diag.SecOrder, f.Path, x.r, "%s must come after %s", label, after)
		}
		d.Expected = "order: " + orderText(f)
	}
}

// longestNonDecreasing marks one longest non-decreasing subsequence of xs.
func longestNonDecreasing(xs []int) []bool {
	n := len(xs)
	length := make([]int, n)
	prev := make([]int, n)
	best := -1
	for i := range xs {
		length[i], prev[i] = 1, -1
		for j := 0; j < i; j++ {
			if xs[j] <= xs[i] && length[j]+1 > length[i] {
				length[i], prev[i] = length[j]+1, j
			}
		}
		if best < 0 || length[i] > length[best] {
			best = i
		}
	}
	keep := make([]bool, n)
	for i := best; i >= 0; i = prev[i] {
		keep[i] = true
	}
	return keep
}

func sectionLabel(it ast.Item, sec int) string {
	if _, isFn := it.(*ast.FnDecl); isFn {
		return sectionNames[sec]
	}
	return itemKind(it)
}

func orderText(f *SourceFile) string {
	if f.IsSurface {
		return "use, const, type/enum, error, table, state, functions, example"
	}
	return "use, const, type/enum, error, table, state, public functions, private functions, test"
}

// ---------------------------------------------------------------- naming

func checkNames(f *SourceFile, it ast.Item, diags *diag.List) {
	snake := func(id ast.Ident, what string) {
		if !isSnake(id.Name) {
			diags.Errorf(diag.NameValue, f.Path, id.Span.Range(), "%s %s must be snake_case", what, id.Name)
		}
	}
	pascal := func(id ast.Ident, what string) {
		if !isPascal(id.Name) {
			diags.Errorf(diag.NameType, f.Path, id.Span.Range(), "%s %s must be PascalCase", what, id.Name)
		}
	}
	fields := func(fs []ast.Field, what string) {
		for _, fl := range fs {
			snake(fl.Name, what)
		}
	}
	switch d := it.(type) {
	case *ast.ConstDecl:
		if !isConst(d.Name.Name) {
			diags.Errorf(diag.NameConst, f.Path, d.Name.Span.Range(), "constant %s must be UPPER_SNAKE", d.Name.Name)
		}
	case *ast.TypeDecl:
		pascal(d.Name, "type")
		fields(d.Fields, "field")
	case *ast.EnumDecl:
		what := "enum"
		if d.IsError {
			what = "error type"
		}
		pascal(d.Name, what)
		for _, v := range d.Variants {
			pascal(v.Name, "variant")
		}
	case *ast.TableDecl:
		snake(d.Name, "table")
		pascal(d.Row, "row type")
		fields(d.Columns, "column")
	case *ast.StateDecl:
		snake(d.Name, "state")
	case *ast.FnDecl:
		snake(d.Name, "function")
		for _, prm := range d.Params {
			if prm.Label != nil {
				snake(*prm.Label, "label")
			}
			snake(prm.Name, "parameter")
		}
		if d.Body != nil {
			walkBlock(d.Body, 1, func(b *ast.Block, depth int) {}, func(id ast.Ident) { snake(id, "name") })
		}
	case *ast.TestDecl:
		walkBlock(d.Body, 1, func(b *ast.Block, depth int) {}, func(id ast.Ident) { snake(id, "name") })
	}
}

// ---------------------------------------------------------------- sizes

func checkSizes(f *SourceFile, it ast.Item, diags *diag.List) {
	var body *ast.Block
	switch d := it.(type) {
	case *ast.FnDecl:
		if len(d.Params) > MaxParams {
			diags.Errorf(diag.SizeParams, f.Path, d.Params[MaxParams].Name.Span.Range(), "function %s has %d parameters; the limit is %d", d.Name.Name, len(d.Params), MaxParams).Expected = fmt.Sprintf("at most %d parameters", MaxParams)
		}
		body = d.Body
		if body != nil {
			n := body.Span.End.Line - body.Span.Start.Line - 1
			if n > MaxFnLines {
				diags.Errorf(diag.SizeFnLines, f.Path, d.Name.Span.Range(), "function %s has a body of %d lines; the limit is %d", d.Name.Name, n, MaxFnLines).Expected = fmt.Sprintf("at most %d lines", MaxFnLines)
			}
		}
	case *ast.TestDecl:
		body = d.Body
	}
	if body == nil {
		return
	}
	reported := false
	walkBlock(body, 1, func(b *ast.Block, depth int) {
		if depth > MaxNesting && !reported {
			reported = true
			diags.Errorf(diag.SizeNesting, f.Path, ast.Span{Start: b.Span.Start, End: b.Span.Start}.Range(), "blocks are nested %d deep; the limit is %d", depth, MaxNesting).Expected = "move the inner part into a function"
		}
	}, func(ast.Ident) {})
}

// ---------------------------------------------------------------- walker

// walkBlock visits every block (with its nesting depth, the function body
// being 1) and every name a statement or pattern binds.
func walkBlock(b *ast.Block, depth int, onBlock func(*ast.Block, int), onBind func(ast.Ident)) {
	onBlock(b, depth)
	for _, s := range b.Stmts {
		walkStmt(s, depth, onBlock, onBind)
	}
}

func walkStmt(s ast.Stmt, depth int, onBlock func(*ast.Block, int), onBind func(ast.Ident)) {
	ex := func(e ast.Expr) { walkExpr(e, depth, onBlock, onBind) }
	switch st := s.(type) {
	case *ast.LetStmt:
		onBind(st.Name)
		ex(st.Value)
	case *ast.VarStmt:
		onBind(st.Name)
		ex(st.Value)
	case *ast.AssignStmt:
		ex(st.Target)
		ex(st.Value)
	case *ast.ReturnStmt:
		ex(st.Value)
	case *ast.FailStmt:
		ex(st.Value)
	case *ast.ExpectStmt:
		ex(st.Cond)
	case *ast.ForStmt:
		if st.Key != nil {
			onBind(*st.Key)
		}
		onBind(st.Var)
		ex(st.Iter)
		walkBlock(st.Body, depth+1, onBlock, onBind)
	case *ast.ParallelStmt:
		onBind(st.Var)
		for _, a := range st.Args {
			ex(a.Value)
		}
		ex(st.Size)
		walkBlock(st.Body, depth+1, onBlock, onBind)
		if st.Order != nil {
			onBind(*st.Binder)
			walkBlock(st.Order, depth+1, onBlock, onBind)
		}
	case *ast.WhileStmt:
		ex(st.Cond.X)
		walkPat(st.Cond.Pat, onBind)
		walkBlock(st.Body, depth+1, onBlock, onBind)
	case *ast.ExprStmt:
		ex(st.X)
	case *ast.SelectStmt:
		ex(st.Within)
		for _, arm := range st.Arms {
			ex(arm.Chan)
			if arm.Binder != nil {
				onBind(*arm.Binder)
			}
			ex(arm.Body)
		}
	}
}

func walkExpr(e ast.Expr, depth int, onBlock func(*ast.Block, int), onBind func(ast.Ident)) {
	if e == nil {
		return
	}
	ex := func(x ast.Expr) { walkExpr(x, depth, onBlock, onBind) }
	switch x := e.(type) {
	case *ast.SomeExpr:
		ex(x.X)
	case *ast.OldExpr:
		ex(x.X)
	case *ast.Unary:
		ex(x.X)
	case *ast.Binary:
		ex(x.X)
		ex(x.Y)
	case *ast.Member:
		ex(x.X)
	case *ast.Call:
		ex(x.Fn)
		for _, a := range x.Args {
			ex(a.Value)
		}
	case *ast.Index:
		ex(x.X)
		ex(x.Idx)
	case *ast.Slice:
		ex(x.X)
		ex(x.Lo)
		ex(x.Hi)
	case *ast.RecordLit:
		for _, fl := range x.Fields {
			ex(fl.Value)
		}
	case *ast.ArrayLit:
		for _, el := range x.Elems {
			ex(el)
		}
	case *ast.TupleLit:
		for _, el := range x.Elems {
			ex(el)
		}
	case *ast.Paren:
		ex(x.X)
	case *ast.RangeExpr:
		ex(x.Lo)
		ex(x.Hi)
	case *ast.IfExpr:
		ex(x.Cond.X)
		walkPat(x.Cond.Pat, onBind)
		walkBlock(x.Then, depth+1, onBlock, onBind)
		if x.Else != nil {
			if be, ok := x.Else.(*ast.BlockExpr); ok {
				walkBlock(be.Block, depth+1, onBlock, onBind)
			} else {
				ex(x.Else) // else if: same depth as the first branch
			}
		}
	case *ast.MatchExpr:
		ex(x.X)
		for _, arm := range x.Arms {
			walkPat(arm.Pat, onBind)
			ex(arm.Body)
		}
	case *ast.BlockExpr:
		walkBlock(x.Block, depth+1, onBlock, onBind)
	case *ast.LeaveExpr:
		walkStmt(x.Stmt, depth, onBlock, onBind)
	case *ast.GoExpr:
		ex(x.Call)
		if x.In != nil {
			ex(x.In)
		}
		if x.Within != nil {
			ex(x.Within)
		}
	case *ast.FnLit:
		for _, p := range x.Params {
			onBind(p)
		}
		ex(x.Value)
		if x.Body != nil {
			walkBlock(x.Body, depth+1, onBlock, onBind)
		}
	case *ast.Handled:
		ex(x.X)
		if x.Binder != nil {
			onBind(*x.Binder)
		}
		ex(x.Expr)
	}
}

func walkPat(p ast.Pattern, onBind func(ast.Ident)) {
	switch x := p.(type) {
	case *ast.BindPat:
		onBind(x.Name)
	case *ast.SomePat:
		walkPat(x.Inner, onBind)
	case *ast.VariantPat:
		for _, a := range x.Args {
			walkPat(a, onBind)
		}
	}
}

// ---------------------------------------------------------------- .api.blz / .blz pairing

// placed is a declaration and the file it is in.
type placed struct {
	it ast.Item
	f  *SourceFile
}

// declaredOnce gives what files, which are of one module, declare by name. It
// reports a name declared again: the first alone would count, and the other
// would be neither checked nor run.
func declaredOnce(diags *diag.List, files ...*SourceFile) map[string]placed {
	out := map[string]placed{}
	for _, f := range files {
		for _, it := range f.AST.Items {
			n := it.ItemName()
			if n == nil {
				continue
			}
			prev, dup := out[n.Name]
			if !dup {
				out[n.Name] = placed{it, f}
				continue
			}
			where := fmt.Sprintf("line %d", prev.it.ItemSpan().Start.Line)
			if prev.f != f {
				where = fmt.Sprintf("%s:%d", prev.f.Path, prev.it.ItemSpan().Start.Line)
			}
			diags.Errorf(diag.SecDuplicate, f.Path, n.Span.Range(), "%s is already declared at %s", n.Name, where)
		}
	}
	return out
}

func checkPair(m *Module, diags *diag.List) {
	surf := m.Surface
	surfFns := map[string]*ast.FnDecl{}
	var order []string
	surfNames := declaredOnce(diags, surf)
	for _, it := range surf.AST.Items {
		if fn, ok := it.(*ast.FnDecl); ok {
			surfFns[fn.Name.Name] = fn
			order = append(order, fn.Name.Name)
			if fn.Body != nil {
				diags.Errorf(diag.SecBodyInSurface, surf.Path, fn.Name.Span.Range(), "function %s has a body in the .api.blz; bodies go in the .blz", fn.Name.Name)
			}
		}
	}

	public := map[string]bool{}
	for k := range surfFns {
		public[k] = true
	}
	implNames := declaredOnce(diags, m.ImplFiles()...)
	for _, impl := range m.ImplFiles() {
		checkSections(impl, public, diags)
		var implOrder []string
		for _, it := range impl.AST.Items {
			n := it.ItemName()
			if n == nil || implNames[n.Name].it != it {
				continue
			}
			if s, inSurf := surfNames[n.Name]; inSurf {
				checkRedeclared(surf, impl, s.it, it, diags)
			}
			fn, isFn := it.(*ast.FnDecl)
			if !isFn {
				continue
			}
			if sfn := surfFns[fn.Name.Name]; sfn != nil {
				implOrder = append(implOrder, fn.Name.Name)
				if fn.HeaderText != sfn.HeaderText {
					d := diags.Errorf(diag.SecSignature, impl.Path, fn.HeadSpan.Range(), "signature of %s differs from the .api.blz", fn.Name.Name)
					d.Expected = sfn.HeaderText
				}
				if len(fn.Clauses) > 0 {
					diags.Errorf(diag.SecClauseRepeat, impl.Path, fn.Clauses[0].Span.Range(), "clauses of public function %s are written only in the .api.blz", fn.Name.Name)
				}
			}
			if fn.Body == nil {
				diags.Errorf(diag.SecNoBody, impl.Path, fn.Name.Span.Range(), "function %s has no body", fn.Name.Name)
			}
		}
		checkPublicOrder(impl, order, implOrder, diags)
	}
	for _, name := range order {
		if _, ok := implNames[name]; !ok {
			sfn := surfFns[name]
			where := m.Impl.Path
			if len(m.Parts) > 0 {
				where += " or its parts"
			}
			diags.Errorf(diag.SecMissingImpl, surf.Path, sfn.Name.Span.Range(), "public function %s has no body in %s", name, where)
		}
	}
}

// checkPublicOrder reports public functions of one .blz or part that are
// not in the order of the .api.blz. Each file keeps that order for the
// functions it holds.
func checkPublicOrder(impl *SourceFile, order, implOrder []string, diags *diag.List) {
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	for i := 1; i < len(implOrder); i++ {
		if pos[implOrder[i]] < pos[implOrder[i-1]] {
			var fn *ast.FnDecl
			for _, it := range impl.AST.Items {
				if f, ok := it.(*ast.FnDecl); ok && f.Name.Name == implOrder[i] {
					fn = f
				}
			}
			diags.Errorf(diag.SecPublicOrder, impl.Path, fn.Name.Span.Range(), "public function %s must come before %s, as in the .api.blz", implOrder[i], implOrder[i-1]).Expected = fmt.Sprint(order)
			return
		}
	}
}

// checkRedeclared allows a name in both files only for a public function, or
// for a table whose .api.blz line leaves the columns to the .blz.
func checkRedeclared(surf, impl *SourceFile, s, i ast.Item, diags *diag.List) {
	if _, ok := s.(*ast.FnDecl); ok {
		if _, ok := i.(*ast.FnDecl); ok {
			return
		}
	}
	st, sOK := s.(*ast.TableDecl)
	it, iOK := i.(*ast.TableDecl)
	if sOK && iOK && !st.HasBody && it.HasBody {
		if st.Row.Name != it.Row.Name || exprText(st.Capacity) != exprText(it.Capacity) {
			diags.Errorf(diag.SecSignature, impl.Path, it.Name.Span.Range(), "table %s must repeat the .api.blz line exactly", it.Name.Name).Expected = fmt.Sprintf("table %s: %s[max %s]", st.Name.Name, st.Row.Name, exprText(st.Capacity))
		}
		return
	}
	n := i.ItemName()
	diags.Errorf(diag.SecDuplicate, impl.Path, n.Span.Range(), "%s is already declared in %s at line %d", n.Name, surf.Path, s.ItemSpan().Start.Line)
}

func exprText(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.IntLit:
		return x.Text
	case *ast.Name:
		return x.Name
	}
	return "?"
}
