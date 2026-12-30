// Bounded recursion and the stack estimate (spec 11).

package check

import (
	"cmp"
	"fmt"
	"math/big"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/types"
)

// checkRecursion rejects cycles of calls through more than one function,
// and estimates the stack use of main against stack_max (spec 11).
func (c *checker) checkRecursion() {
	var funcs []*Func
	for _, m := range c.prog.Mods {
		funcs = append(funcs, m.Funcs...)
	}
	state := map[*Func]int{}
	var visit func(f *Func)
	visit = func(f *Func) {
		state[f] = 1
		for g := range f.Callees {
			if g == f {
				continue
			}
			switch state[g] {
			case 0:
				visit(g)
			case 1:
				c.errorf(diag.CheckRecursion, f.File, f.Decl.Name.Span, "%s and %s call each other; only a function calling itself may recurse", f.Name, g.Name)
			}
		}
		state[f] = 2
	}
	for _, f := range funcs {
		if state[f] == 0 {
			visit(f)
		}
	}
	most := c.prog.Proj.Manifest.StackMax
	if most <= 0 || c.endless {
		return
	}
	stack := c.prog.Stack(func(f *Func) int64 { return f.Frame })
	limit := big.NewInt(most)
	over := func(u *big.Int, file *project.SourceFile, sp ast.Span, what, frames string) {
		if u.Cmp(limit) > 0 {
			c.errorf(diag.CheckRecursion, file, sp, "%s may use %s bytes of stack, more than stack_max = %d (frames: %s)", what, u, most, frames).Expected = fmt.Sprintf("stack_max >= %s, or smaller frames or depths; a large value belongs in a state", u)
		}
	}
	// What is entered from outside: main, each test, and for a library
	// every public function, which a caller of unknown depth reaches.
	if main := c.prog.Main; main != nil {
		over(stack.Use(main), main.File, main.Decl.Name.Span, "the program", stack.Path(main))
	}
	// Each task's thread has a stack of its own (spec 13.2).
	for _, t := range c.taskRoots() {
		over(stack.Use(t), t.File, t.Decl.Name.Span, "the task "+t.Name, stack.Path(t))
	}
	// So has one of C's, of a size that nobody here knows.
	for _, f := range c.prog.ThreadCalls {
		over(stack.Use(f), f.File, f.Decl.Name.Span, "the callback "+f.Name, stack.Path(f))
	}
	for _, m := range c.prog.Mods {
		for _, t := range m.Tests {
			below, via := stack.Deepest(t.Callees)
			u := new(big.Int).Add(big.NewInt(t.Frame), below)
			frames := fmt.Sprintf("the test %d", t.Frame)
			if via != nil {
				frames += " -> " + stack.Path(via)
			}
			over(u, t.File, ast.Span{Start: t.Decl.Span.Start, End: t.Decl.Span.Start}, "this test", frames)
		}
		if c.prog.Main != nil || m.Foreign != nil {
			continue
		}
		for _, f := range m.Funcs {
			if m.Public[f.Name] && f.Decl != nil {
				over(stack.Use(f), f.File, f.Decl.Name.Span, f.Name, stack.Path(f))
			}
		}
	}
}

// Stack finds the calls that use the most stack, for frames of the sizes that frame gives:
// those estimated here, or those of the C++ as compiled (spec 11).
type Stack struct {
	frame func(*Func) int64
	funcs int
	memo  map[*Func]*big.Int
	next  map[*Func]*Func // the callee through which a function uses the most
}

// Stack is a search among the functions of p.
func (p *Program) Stack(frame func(*Func) int64) *Stack {
	s := &Stack{frame: frame, memo: map[*Func]*big.Int{}, next: map[*Func]*Func{}}
	for _, m := range p.Mods {
		s.funcs += len(m.Funcs)
	}
	return s
}

// Use is the most stack that a call of f takes.
func (s *Stack) Use(f *Func) *big.Int { return s.use(f, 0) }

// Deepest is the most that one of callees takes, and which.
func (s *Stack) Deepest(callees map[*Func]bool) (*big.Int, *Func) {
	return s.deepest(callees, nil, 0)
}

func (s *Stack) use(f *Func, depth int) *big.Int {
	if r, ok := s.memo[f]; ok {
		return r
	}
	if depth > s.funcs {
		return big.NewInt(0) // a cycle, already reported
	}
	r := new(big.Int).Mul(big.NewInt(s.frame(f)), big.NewInt(max(f.Depth, 1)))
	below, via := s.deepest(f.Callees, f, depth)
	r.Add(r, below)
	s.next[f], s.memo[f] = via, r
	return r
}

func (s *Stack) deepest(callees map[*Func]bool, self *Func, depth int) (*big.Int, *Func) {
	best, via := big.NewInt(0), (*Func)(nil)
	for g := range callees {
		if g == self {
			continue
		}
		if u := s.use(g, depth+1); u.Cmp(best) > 0 || (u.Cmp(best) == 0 && via != nil && before(g, via)) {
			best, via = u, g
		}
	}
	return best, via
}

// before breaks a tie, which two instances of one function may be in, so that the path
// reported is the same on every run.
func before(f, g *Func) bool {
	return cmp.Or(cmp.Compare(f.Name, g.Name), cmp.Compare(f.Mod.Name, g.Mod.Name), cmp.Compare(f.Inst, g.Inst)) < 0
}

// Path names the frames along the deepest calls from f, once Use has been asked of it.
func (s *Stack) Path(f *Func) string {
	var parts []string
	for ; f != nil && len(parts) < 8; f = s.next[f] {
		part := fmt.Sprintf("%s %d", f.Name, s.frame(f))
		if f.Depth > 1 {
			part += fmt.Sprintf(" x %d", f.Depth)
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " -> ")
}

// BigTemp is the size from which a temporary collection is kept outside
// the stack when its function cannot be re-entered (OffStack).
const BigTemp = 65536

// OffStack reports whether the emitter keeps a temporary of type t, made
// in fn (nil in a test), in static storage instead of the stack: a large
// one, in a function that does not recurse, so that one activation at most
// uses it on a thread. The stack estimate leaves such a temporary out.
func OffStack(fn *Func, t types.Type) bool {
	if fn != nil && fn.Mod.Bare {
		return false // a kernel gives no storage per thread: stack_max decides
	}
	return (fn == nil || fn.Depth == 0) && sizeOf(t) >= BigTemp
}

// temporary counts a value the emitted code builds outside any variable:
// a converted collection, a literal, a call's result, a slice.
func (fc *fnCtx) temporary(t types.Type, canMove bool) {
	if n := sizeOf(t); n > 64 && !(canMove && OffStack(fc.fn, t)) {
		fc.frame += n
	}
}

// builtInPlace takes a temporary off the frame again when its value starts a
// variable of the same type: C++ makes a literal and a result right there.
func (fc *fnCtx) builtInPlace(e ast.Expr, from, to types.Type) {
	if !types.Identical(from, to) {
		return
	}
	canMove := false
	switch ast.Unparen(e).(type) {
	case *ast.ArrayLit:
		ct, ok := from.(*types.Coll)
		canMove = ok && ct.Kind == types.KindList
	case *ast.Call, *ast.RecordLit:
	default:
		return
	}
	if n := sizeOf(from); n > 64 && !(canMove && OffStack(fc.fn, from)) {
		fc.frame -= n
	}
}

// sizeOf estimates the bytes a value of type t occupies.
func sizeOf(t types.Type) int64 { return SizeOf(t) }

// addressSpace is what a program can have addresses for, on x86-64 and on ARM.
const addressSpace = 1 << 47

// times is n * size, or more than addressSpace when that is: it does not overflow.
func times(n, size int64) int64 {
	if size > addressSpace/n {
		return addressSpace + 1
	}
	return n * size
}

// checkSizes refuses a type, or a table, larger than the address space. The sizes of the
// C++ would begin again at 0. It reports the first, as others are often made of it.
func (c *checker) checkSizes() {
	const tooLarge = "%s is larger than the address space"
	for _, w := range c.written {
		if sizeOf(w.t) > addressSpace {
			c.errorf(diag.CheckDecl, w.file, w.span, tooLarge, w.t)
			return
		}
	}
	for _, m := range c.prog.Mods {
		for _, to := range m.Tables {
			if to.Decl != nil && rows(to.T) > addressSpace {
				c.errorf(diag.CheckDecl, to.File, to.Decl.Name.Span, tooLarge, "table "+to.Decl.Name.Name)
			}
		}
	}
}

// written is a type where the program has it.
type written struct {
	t    types.Type
	file *project.SourceFile
	span ast.Span
}

// rows is the bytes of a table: each row, its generation, its used flag and its
// free-list entry.
func rows(t *types.Table) int64 { return times(t.Cap, sizeOf(t.Row)+9) }

// SizeOf is sizeOf, for the emitter.
func SizeOf(t types.Type) int64 {
	switch x := t.(type) {
	case *types.Int:
		return int64(x.Width() / 8)
	case types.Basic:
		switch x {
		case types.F64:
			return 8
		case types.F32:
			return 4
		}
		return 1
	case *types.Coll:
		if x.Grow {
			return 24 // where it is, its length and its room: the elements are on the heap
		}
		return 8 + times(x.Cap, sizeOf(x.Elem))
	case *types.Text:
		return 8 + x.Max
	case *types.Record:
		var n int64
		for _, f := range x.Fields {
			n += sizeOf(f.Type)
		}
		return n
	case *types.Enum:
		var m int64
		for _, v := range x.Variants {
			var n int64
			for _, p := range v.Payload {
				n += sizeOf(p)
			}
			if n > m {
				m = n
			}
		}
		return 1 + m
	case *types.Optional:
		return 1 + sizeOf(x.Elem)
	case *types.Result:
		return 1 + sizeOf(x.Val) + sizeOf(x.Err)
	}
	return 8 // IDs, views, capabilities
}

// Reserved estimates the bytes the program's tables and states occupy: the
// memory a bin commits before main with `commit = "startup"`, and the most
// it can come to use with `commit = "on_use"`.
func Reserved(p *Program) (tables, states int64) {
	for _, m := range p.Mods {
		for _, to := range m.Tables {
			tables += rows(to.T)
		}
		for _, so := range m.States {
			if so.Type != nil {
				states += sizeOf(so.Type)
			}
		}
	}
	return tables, states
}
