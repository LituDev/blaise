// Package check type-checks a parsed Blaise project and proves its
// obligations: integer ranges, indices and contracts (spec sections 4 to 9).
//
// The result is a Program: the declarations of every module, with the type
// and resolution of every expression, ready for the C++ emitter.
package check

import (
	"math/big"
	"sort"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// ---------------------------------------------------------------- objects

type Object interface{ objName() string }

// Var is a local binding or a parameter.
type Var struct {
	Name    string
	Type    types.Type
	Mutable bool
	Param   bool
	Mode    ast.ParamMode
	ID      int    // unique within its function
	Owned   bool   // bound by let/var or a sink parameter: reading it whole moves it
	Used    bool   // its name is written somewhere it is in scope
	first   string // of an inout View: its first SMT symbol, whose length it keeps
}

type Const struct {
	Name  string
	Mod   *Mod
	Type  types.Type
	Int   *big.Int // value of an integer constant
	Bool  bool
	Text  string // decoded value of a text constant
	Float string // C++ literal of a float constant, sign included
	// Fields are the values of a record constant, in the record's field
	// order, or the elements of an array constant; each is a Const of its
	// own type with no Decl.
	Fields []*Const
	Decl   *ast.ConstDecl
	File   *project.SourceFile
	Param  *types.Record // the capacity parameter this is, in a generic declaration
	state  int           // 0 unresolved, 1 resolving, 2 done
}

type Param struct {
	Name  string
	Label string // external label; equals Name when none is declared
	Mode  ast.ParamMode
	Type  types.Type
	Var   *Var
}

type Func struct {
	Name    string
	Mod     *Mod
	Params  []*Param
	Result  types.Type // types.Unit when nothing is returned
	Err     *types.Enum
	Decl    *ast.FnDecl // the declaration with the body
	Clauses []ast.Clause
	// ClauseFile is the file Clauses were written in: the .api.blz for a
	// public function, which may differ from File.
	ClauseFile *project.SourceFile
	// Sig is the .api.blz declaration of a public function, whose types
	// are resolved through the .blz copy but name modules of the .api.blz.
	Sig      *ast.FnDecl
	Public   bool
	File     *project.SourceFile
	Requires []ast.Expr
	Ensures  []ast.Expr
	NumVars  int

	// Effects (spec 7.3): the tables and states the function may read and
	// write. Writes implies reads. Keys are *TableObj and *StateObj.
	Reads  map[Object]bool
	Writes map[Object]bool
	// readBy and writtenBy are set when the function does not say its effects: the
	// function it calls that has each one it does not have itself (inferEffects).
	readBy, writtenBy map[Object]*Func
	// Depth is the declared recursion depth (recurses max N), 0 if none;
	// DepthErr is the variant its calls fail with beyond that depth.
	Depth    int64
	DepthErr *VariantObj
	// Parallel says that a parallel for is in the body.
	Parallel bool
	// Frame is an estimate of the function's stack frame in bytes, and
	// Callees the functions it calls; both feed the stack computation.
	Frame   int64
	Callees map[*Func]bool
	// Checked is set once the body has been checked, so that what its
	// calls are is known (chanActs).
	Checked bool
	// unsteady: equal arguments may give another result (markUnsteady).
	unsteady bool
	// Foreign is set for a function declared in a contract.
	Foreign *ForeignFn

	// Gen is set for a generic function (generic.go), and Of for an
	// instance of one: Inst numbers it, With says what its parameters are,
	// and TestOnly that only tests reach it.
	Gen      *Gen
	Of       *Func
	Inst     int
	With     string
	TestOnly bool
	bound    map[string]Object // the type and function parameters, by name
	open     bool              // stands for more than one function, in a generic body
	named    bool              // a function parameter some body names
	nesting  int               // how many instances asked for one another to get here
	// lit is the literal a function written where it is passed is; caps are
	// the variables around it that it names, its last parameters.
	lit   *ast.FnLit
	caps  []string
	owner *Func // the function lit is in, or nil in a test
}

type Test struct {
	Name      string
	IsExample bool
	Decl      *ast.TestDecl
	File      *project.SourceFile
	Mod       *Mod
	NumVars   int
	// Frame and Callees feed the stack computation, as a function's do.
	Frame   int64
	Callees map[*Func]bool
	// Touches holds the tables and states the test's own body reads or
	// writes, for the isolation of the tasks it starts (spec 13.3).
	Touches  map[Object]bool
	Parallel bool // a parallel for is in it
}

// VariantObj names one variant of an enum or error.
type VariantObj struct {
	Enum  *types.Enum
	Index int
}

type TypeObj struct{ T types.Type }

// TableObj is a table declaration (spec 10).
type TableObj struct {
	T    *types.Table
	Mod  *Mod
	Decl *ast.TableDecl // the declaration with the columns, when there is one
	File *project.SourceFile
}

// StateObj is a module-level state record (spec 10.3).
type StateObj struct {
	Name string
	Mod  *Mod
	Type types.Type
	Decl *ast.StateDecl
	File *project.SourceFile
}

type ModObj struct{ M *Mod }

// Builtin is a standard library function or a member operation.
type Builtin struct{ Name string }

func (v *Var) objName() string        { return v.Name }
func (c *Const) objName() string      { return c.Name }
func (f *Func) objName() string       { return f.Name }
func (v *VariantObj) objName() string { return v.Enum.Variants[v.Index].Name }
func (t *TypeObj) objName() string    { return t.T.String() }
func (m *ModObj) objName() string     { return m.M.Name }
func (b *Builtin) objName() string    { return b.Name }
func (t *TableObj) objName() string   { return t.T.Name }
func (s *StateObj) objName() string   { return s.Name }

// ---------------------------------------------------------------- program

type Mod struct {
	Name     string // dotted path; "main" for main.blz
	Files    []*project.SourceFile
	Scope    map[string]Object // every top-level name
	Public   map[string]bool   // names declared in the .api.blz
	Types    []types.Type      // records and enums, in source order
	Consts   []*Const
	Funcs    []*Func // the instances of generic functions included
	Tests    []*Test
	Tables   []*TableObj
	States   []*StateObj
	Imports  map[*project.SourceFile]map[string]*Mod
	generics []*Func    // the generic functions, which are not in Funcs
	typeGens []*TypeGen // the generic types, which are not in Types
	// TestOnly is a module that is a .test.blz alone (spec 2): only a .test.blz may
	// use it, and only the test build has it.
	TestOnly bool
	// Std is a module of the standard library, which is not part of what a
	// library project shows to C.
	Std bool
	// Bare is a module of a project with no operating system (os = "none").
	Bare bool
	// Foreign is the import of a module made from imports/<lib>.contract.
	Foreign *Foreign
}

// IsStd reports whether m is the module of the standard library with this name. In the
// library's own project a contract has only the last part of it.
func (m *Mod) IsStd(name string) bool {
	return m.Std && strings.HasSuffix("."+name, "."+m.Name)
}

// Foreign describes a foreign library (spec 14).
type Foreign struct {
	Lang   string   // cpp or process (spec 14)
	Header string   // decoded header name
	Links  []string // decoded library names
}

// CallInfo records how a call was resolved.
type CallInfo struct {
	File    int         // of embed: which of Info.Files
	Func    *Func       // a user function
	Variant *VariantObj // a variant constructor
	Builtin string      // a standard library function or member operation
	Recv    ast.Expr    // the receiver of a member operation
	Args    []ast.Expr  // arguments in parameter order
	T       types.Type  // the type a generic builtin works at (checked_add, narrow, env.parse)
}

// HandleInfo records the fallible expression under a Handled node.
type HandleInfo struct {
	Optional bool       // the handled expression is a T? rather than a T or E
	Val      types.Type // the success type
	Err      *types.Enum
	Binder   *Var
	// Site is set when the else of this expression is a site outside tests
	// (spec 15.1): the emitted program counts the failures it hides.
	Site SiteKind
	// Never is set when the solver proves the else is never taken: a release
	// build then has no test for it, and a test build stops if it is.
	Never bool
	seen  bool // Never was decided
}

type Info struct {
	Types   map[ast.Expr]types.Type // the type of each expression's value
	Want    map[ast.Expr]types.Type // the type an expression is converted to, when different
	Refs    map[ast.Expr]Object     // resolution of Name and Member expressions
	Calls   map[*ast.Call]*CallInfo
	Handled map[*ast.Handled]*HandleInfo
	Sites   []*Site                     // where the program carries on past a problem, outside tests
	Defs    map[*ast.Ident]*Var         // every binding identifier
	Pats    map[ast.Pattern]*VariantObj // variant patterns, and BindPat names that are variants
	Records map[*ast.RecordLit]*types.Record
	Checked map[ast.Expr]bool // conversions that needed the solver; the emitter adds a runtime check
	// Compounds maps `x += e` to the binary expression it stands for.
	Compounds map[*ast.AssignStmt]*ast.Binary
	// WrapOps are the + - * computed modulo 2^n, with their Wrap type;
	// CountAdds the additions to a Count.
	WrapOps   map[*ast.Binary]*types.Int
	CountAdds map[*ast.Binary]bool
	// TableLoops maps a `for` over a table to that table.
	TableLoops map[*ast.ForStmt]*TableObj
	// Moves marks the variable reads that move the value out (spec 6).
	Moves map[ast.Expr]bool
	// Callbacks maps a function passed by name to a foreign callback
	// parameter to that function.
	Callbacks map[ast.Expr]*Func
	// TypeRefs resolves each named type as written; Named are the uses
	// recorded where no expression stands, in effect clauses. Both feed Program.Uses.
	TypeRefs map[*ast.NamedType]types.Type
	Named    []Use
	// Files are those that embed puts in the program.
	Files []Embedded
	// Selects records each select statement (spec 13.5).
	Selects map[*ast.SelectStmt]*SelectInfo
	// Parallels records each parallel for (spec 9.1).
	Parallels map[*ast.ParallelStmt]*ParallelInfo
}

// Root is the variable or the state that the place e is in, through a slice of it too, or
// nil: a table's row, or a value that is no place.
func (in *Info) Root(e ast.Expr) Object {
	for ; e != nil; e = ast.Within(e) {
		switch o := in.Refs[e].(type) {
		case *Var, *StateObj:
			return o
		}
	}
	return nil
}

type Program struct {
	Proj    *project.Project
	Mods    []*Mod // dependency order, the main module last
	Main    *Func
	Info    *Info
	Queries int
	// Heap says a growable list is written somewhere in the program: its
	// memory is then bounded by heap_max, or not at all.
	Heap bool
	// Groups reports whether it has groups of tasks.
	Groups bool
	// Net says a function of Net is called somewhere: the program needs
	// the socket part of the runtime.
	Net bool
	// Hash says hash_of is called somewhere: records and enums need theirs.
	Hash bool
	// Tasks are the `go` expressions of the program (spec 13.2).
	Tasks []*TaskStart
	// ThreadCalls are the functions given to C to call on a thread of its own.
	ThreadCalls []*Func
	deeds       map[*Func]*deeds // deedsOf
}

// ---------------------------------------------------------------- checker

type checker struct {
	// selfContained is set when a type contains itself by value: nothing
	// past the declarations is checked, since walking such a type never
	// ends (sizeOf, holdsTask and the rest assume it does).
	selfContained  bool
	written        []written              // every type written, for checkSizes
	bareSaid       map[string]bool        // what checkBare and refuseBare reported
	lits           map[*ast.FnLit][]*Func // the functions made of each literal
	openLits       []*Func                // those in generic functions, for every type at once
	typeGens       map[types.Type]*TypeGen
	making         int      // the generic types being made, one for a field of another
	madeEarly      []madeOf // of types whose fields were not known yet
	viewOK         bool     // the type being resolved is a parameter that may be a View
	fieldsResolved bool     // record fields are resolved: record constants can be
	defs           []defAt  // every value bound, in the order checked (C030)
	// named records, per file, the modules it uses that it names (C031).
	named  map[*project.SourceFile]map[string]bool
	prog   *Program
	info   *Info
	diags  *diag.List
	solver *Solver
	// unanswered reports the first question that the solver failed on, or is nil. A
	// yes was taken for its answer, so the program is accepted if this is not called.
	unanswered func()
	mods       map[string]*Mod
	builtin    map[string]Object
	// callbacks are the functions passed to foreign code, with where each
	// was first passed.
	callbacks []callbackUse
	opts      Options
	siteSeen  map[string]bool
	uses      map[usesKey]bool          // usesParam, per function and parameter
	chanActs  map[*Func]bool            // chanActsOf
	libs      map[*Func]map[string]bool // foreignReach, once every body is checked
	// unseenLater are the V010 decisions that wait on a function checked
	// after the one they are in (see unseen).
	unseenLater []func()
	// keeps caches keepsLen: per function, whether each parameter's length
	// is left as it was.
	keeps     map[*Func][]bool
	parallels []*parLoop // every parallel for of the program
	unsaid    []*unsaid  // the functions that do not say their effects
	// queue holds the instances of generic functions, checked after every
	// module; insts counts them.
	queue []*Func
	insts int
	// endless is set when instances were stopped at maxNesting.
	endless bool
}

// Check type-checks and proves the project. The project must have loaded
// with no front-end errors. solver may be nil, in which case every
// obligation that range arithmetic alone cannot discharge is reported.
func Check(p *project.Project, solver *Solver, diags *diag.List) *Program {
	return CheckWith(p, solver, diags, Options{})
}

// CheckWith is Check with options.
func CheckWith(p *project.Project, solver *Solver, diags *diag.List, opts Options) *Program {
	return newChecker(p, solver, diags, opts).program()
}

func newChecker(p *project.Project, solver *Solver, diags *diag.List, opts Options) *checker {
	c := &checker{
		prog:     &Program{Proj: p},
		diags:    diags,
		solver:   solver,
		mods:     map[string]*Mod{},
		opts:     opts,
		siteSeen: map[string]bool{},
		uses:     map[usesKey]bool{},
		chanActs: map[*Func]bool{},
		libs:     map[*Func]map[string]bool{},
		named:    map[*project.SourceFile]map[string]bool{},
	}
	c.info = &Info{
		Types:      map[ast.Expr]types.Type{},
		Want:       map[ast.Expr]types.Type{},
		Refs:       map[ast.Expr]Object{},
		Calls:      map[*ast.Call]*CallInfo{},
		Handled:    map[*ast.Handled]*HandleInfo{},
		Parallels:  map[*ast.ParallelStmt]*ParallelInfo{},
		Selects:    map[*ast.SelectStmt]*SelectInfo{},
		Defs:       map[*ast.Ident]*Var{},
		Pats:       map[ast.Pattern]*VariantObj{},
		Records:    map[*ast.RecordLit]*types.Record{},
		Checked:    map[ast.Expr]bool{},
		Compounds:  map[*ast.AssignStmt]*ast.Binary{},
		WrapOps:    map[*ast.Binary]*types.Int{},
		CountAdds:  map[*ast.Binary]bool{},
		TableLoops: map[*ast.ForStmt]*TableObj{},
		Moves:      map[ast.Expr]bool{},
		Callbacks:  map[ast.Expr]*Func{},
		TypeRefs:   map[*ast.NamedType]types.Type{},
	}
	c.prog.Info = c.info
	c.builtin = builtinScope()
	return c
}

// noMoreQuestions reports the question that had no answer, and takes the solver
// away: nothing may ask after this, as nobody would hear that it was not answered.
func (c *checker) noMoreQuestions() {
	if c.unanswered != nil {
		c.unanswered()
	}
	c.solver = nil
}

// program checks everything there is.
func (c *checker) program() *Program {
	defer c.noMoreQuestions() // whichever way it ends
	p := c.prog.Proj

	for _, m := range p.Modules {
		mod := &Mod{Name: m.Name, Scope: map[string]Object{}, Public: map[string]bool{}, TestOnly: m.TestOnly, Std: m.Std, Bare: c.bare()}
		if m.Surface != nil {
			mod.Files = append(mod.Files, m.Surface)
		}
		mod.Files = append(mod.Files, m.ImplFiles()...)
		c.mods[m.Name] = mod
	}
	for _, f := range p.Imports {
		if f.AST == nil || f.AST.Import == nil {
			continue
		}
		name := f.Library()
		if _, dup := c.mods[name]; dup || name == "main" && p.Main != nil { // which is not in mods: nothing uses it
			c.errorf(diag.CheckDecl, f, f.AST.Import.Span, "library %s has the name of a module", name)
			continue
		}
		fm := &Foreign{Lang: f.AST.Import.Lang, Header: DecodeText(f.AST.Import.Header)}
		for _, l := range f.AST.Import.Links {
			fm.Links = append(fm.Links, DecodeText(l))
		}
		c.mods[name] = &Mod{Name: name, Files: []*project.SourceFile{f}, Scope: map[string]Object{}, Public: map[string]bool{}, Foreign: fm, Std: f.Std || p.IsStd()}
	}
	var mainMod *Mod
	if p.Main != nil {
		mainMod = &Mod{Name: "main", Files: []*project.SourceFile{p.Main}, Scope: map[string]Object{}, Public: map[string]bool{}}
		if p.MainTests != nil {
			mainMod.Files = append(mainMod.Files, p.MainTests)
		}
	}
	all := c.order(mainMod)
	c.prog.Mods = all

	for _, m := range all {
		c.resolveImports(m)
		c.declare(m)
		if m.TestOnly {
			// A module that is a .test.blz alone has no .api.blz: what it
			// declares is there for the tests of other modules.
			for name := range m.Scope {
				m.Public[name] = true
			}
		}
	}
	for _, m := range all {
		c.resolveConsts(m)
	}
	for _, m := range all {
		c.resolveFields(m)
	}
	c.checkRecursiveTypes(all)
	if c.selfContained {
		return c.prog
	}
	c.fieldsResolved = true
	c.checkMadeOf()
	for _, m := range all {
		c.resolveConsts(m) // the record constants
	}
	for _, m := range all {
		c.resolveSignatures(m)
	}
	for _, m := range all {
		c.checkForeign(m)
	}
	if mainMod != nil {
		c.checkMain(mainMod)
	}
	c.inferEffects()
	c.duringLibrary()
	for c.inferEffects() {
		c.duringLibrary() // what C may call may call into C
	}
	c.markUnsteady()
	c.checkChanStates()
	for _, m := range all {
		for _, f := range m.generics {
			mark := len(c.diags.Items)
			c.checkFunc(f)
			f.Gen.broken = f.Gen.broken || len(c.diags.Items) > mark
		}
		for _, f := range m.Funcs {
			c.checkFunc(f)
		}
		for _, t := range m.Tests {
			c.checkTest(t)
		}
		for _, so := range m.States {
			c.checkState(so)
		}
	}
	c.checkInstances()
	c.checkGenericUses()
	for _, f := range c.unseenLater {
		f()
	}
	c.checkUnused()
	c.checkUnusedUses(all)
	c.checkCallbacks()
	c.checkTasks()
	c.checkParallels()
	c.checkSizes()
	c.checkRecursion()
	c.checkBare(all)
	uses := c.prog.Uses()
	c.checkTestOnly(all, uses)
	c.checkUnusedItems(all, uses)
	if c.solver != nil {
		c.prog.Queries = c.solver.Queries
	}
	return c.prog
}

// order returns the modules sorted so that each comes after the modules it
// uses, falling back to name order; the main module is last.
func (c *checker) order(mainMod *Mod) []*Mod {
	var names []string
	for n := range c.mods {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []*Mod
	seen := map[string]int{}
	var visit func(m *Mod)
	visit = func(m *Mod) {
		if seen[m.Name] != 0 {
			return
		}
		seen[m.Name] = 1
		for _, f := range m.Files {
			for _, u := range f.AST.Uses {
				dep, ok := c.mods[usePath(u)]
				if !ok {
					continue
				}
				// Tests may use what uses their module.
				if seen[dep.Name] == 1 && dep != m && !f.IsTest {
					c.errorf(diag.CheckDecl, f, u.Span, "%s uses %s in turn, and modules may not use each other", dep.Name, m.Name)
				}
				visit(dep)
			}
		}
		seen[m.Name] = 2
		out = append(out, m)
	}
	for _, n := range names {
		visit(c.mods[n])
	}
	if mainMod != nil {
		out = append(out, mainMod)
	}
	return out
}

func usePath(u *ast.Use) string {
	var parts []string
	for _, id := range u.Path {
		parts = append(parts, id.Name)
	}
	return strings.Join(parts, ".")
}

func (c *checker) resolveImports(m *Mod) {
	m.Imports = map[*project.SourceFile]map[string]*Mod{}
	for _, f := range m.Files {
		imp := map[string]*Mod{}
		for _, u := range f.AST.Uses {
			dep, ok := c.mods[usePath(u)]
			if !ok {
				c.errorf(diag.CheckUnknown, f, u.Span, "no module named %s in this project", usePath(u))
				continue
			}
			if dep == m {
				c.errorf(diag.CheckUnknown, f, u.Span, "a module cannot use itself")
				continue
			}
			if dep.TestOnly && !f.IsTest {
				c.errorf(diag.CheckTestOnly, f, u.Span, "module %s is a .test.blz alone, which only the test build has; only a .test.blz may use it", dep.Name)
				continue
			}
			imp[u.Path[len(u.Path)-1].Name] = dep
		}
		m.Imports[f] = imp
	}
}

func (c *checker) errorf(code string, f *project.SourceFile, sp ast.Span, format string, args ...any) *diag.Diagnostic {
	return c.diags.Errorf(code, f.Path, sp.Range(), format, args...)
}
