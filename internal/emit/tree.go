// The statement tree of a body.
//
// The emitter does not write a body as text: each declaration, branch, loop,
// wait and way out becomes a node, and each variable named in a C++ fragment is
// a marked reference to its sym, put there by the code that names it. Every
// function has such a tree, and its C++ is written from it (write.go).
//
// A light task's version of a function that waits has a tree of its own, made by
// the same code. It is a function that goes on from a number, over a frame that
// holds what must outlive a wait. What does is computed on the tree
// (lightlive.go). Nothing is guessed from the text of the C++.

package emit

import (
	"fmt"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

// A reference to a sym in a C++ fragment is its name between these two.
// dropMark is one that becomes the release of what the sym holds.
const (
	refOpen  = '\x02'
	refClose = '\x03'
	dropMark = '\x04'
)

// refKind says what a C++ expression that a reference is bound to is.
type refKind int

const (
	refNone  refKind = iota // a value: the reference holds it
	refPath                 // a name, or a field of one: the same thing when named again (isPath)
	refPlace                // a place that must be found once, such as an element
)

// sym is a variable of a light body: a local, a temporary or a parameter.
type sym struct {
	name     string
	typ      string // its C++ type, with no const and no &
	isConst  bool
	ref      refKind // it is a reference
	init     string  // what a refPath one names
	owns     bool    // it must be released
	addr     bool    // it holds an address of something in deps
	big      bool    // too large for a stack: the frame, if a wait follows
	bare     bool    // made with no value
	static   bool    // in static storage: it is no concern of the frame
	param    bool
	counter  bool       // the variable of a loop
	deps     symSet     // what it may look at (see looks)
	declared bool       // the tree has its declaration
	t        types.Type // nil for a value of the runtime's
	bytes    int64      // about how large it is

	crosses bool   // a wait follows in its scope
	live    bool   // it is needed after one
	path    string // where in the frame, or in the room on the stack
}

type symSet map[*sym]bool

func (s symSet) add(more symSet) {
	for x := range more {
		s[x] = true
	}
}

func (s symSet) clone() symSet {
	out := make(symSet, len(s))
	out.add(s)
	return out
}

type nodeKind int

const (
	nText  nodeKind = iota // a statement, or some lines that belong together
	nDecl                  // sym head init
	nIf                    // arms
	nBlock                 // body
	nLoop                  // body, with a variable when sym is set
	nLeave                 // return, break or continue, if cond holds
	nWait                  // wait
)

type node struct {
	kind  nodeKind
	text  string // nText: the lines. nLoop: what follows the variable
	write *sym   // nText: the scalar it gives a new value, whole, which is value
	sym   *sym   // nDecl, nLoop
	head  string // nDecl: how an ordinary function declares it
	init  string // nDecl, nLoop
	arms  []arm
	body  *block
	leave leaveKind
	cond  string
	value string // nLeave: what the function gives
	wait  *wait
}

type arm struct {
	cond string // "" for else
	body *block
}

type block struct {
	up    *block
	nodes []*node
	loop  bool
	id    int
}

type leaveKind int

const (
	leaveReturn leaveKind = iota
	leaveBreak
	leaveContinue
)

// wait is a place where the task may be put aside.
type wait struct {
	kind string // recv, send, join, call, socket or select
	at   string // for a person: the line, and what it waits for
	res  *sym   // the result, made after the wait
	ms   string // read before it
	on   string // the channel or task: read after it, each time it is tried
	send string // the value sent, likewise
	give string // of a socket: what the call gives, once it is over
	args string // of a call: read before it
	fn   *check.Func
	held []string // what others use while the task is away
	id   int
	slot string // where the callee's frame is

	scope []*sym // the syms declared before it that can still be named
	live  symSet
}

// tree is that of one body, while it is made.
type tree struct {
	syms   map[string]*sym
	order  []*sym
	root   *block
	cur    *block
	blocks int
	inText bool               // what is made becomes text in a fragment (apart)
	places map[string]refKind // C++ expressions known to be places

	mistake string // one to make on purpose (Mistaken)
}

func newTree(mistake string) *tree {
	li := &tree{mistake: mistake, syms: map[string]*sym{}, places: map[string]refKind{}}
	li.root = li.newBlock(nil)
	li.cur = li.root
	return li
}

func (li *tree) newBlock(up *block) *block {
	b := &block{up: up, id: li.blocks}
	li.blocks++
	return b
}

func (li *tree) add(n *node) { li.cur.nodes = append(li.cur.nodes, n) }

// sym is the sym called name, made when it is new.
func (li *tree) sym(name string) *sym {
	s := li.syms[name]
	if s == nil {
		s = &sym{name: name, deps: symSet{}}
		li.syms[name] = s
		li.order = append(li.order, s)
	}
	return s
}

func mark(name string) string { return string(refOpen) + name + string(refClose) }

// bareRef is the name in s when s is one reference and nothing else, and
// otherwise s.
func bareRef(s string) string {
	if len(s) > 2 && s[0] == refOpen && strings.IndexByte(s, refClose) == len(s)-1 {
		return s[1 : len(s)-1]
	}
	return s
}

// refs lists the syms that the C++ fragments name.
func (li *tree) refs(code ...string) symSet {
	out := symSet{}
	for _, c := range code {
		for {
			i := strings.IndexAny(c, "\x02\x04")
			if i < 0 {
				break
			}
			n := strings.IndexByte(c[i:], refClose)
			out[li.sym(c[i+1:i+n])] = true
			c = c[i+n+1:]
		}
	}
	return out
}

// mayWait reports whether what is being made is the version of a function for
// light tasks, at a place where the task may be put aside.
func (f *fnEm) mayWait() bool { return f.light && !f.li.inText }

// name is v as a C++ fragment names it.
func (f *fnEm) name(v *check.Var) string { return mark(f.li.sym(varName(v)).name) }

// ---------------------------------------------------------------- statements

// decl declares name, of C++ type typ, as head name = init; with no init it
// gets the value a new one has. t is its Blaise type, or nil for a type that
// holds nothing to release and no address; ref says what a reference is bound
// to.
func (f *fnEm) decl(head string, t types.Type, typ, name, init string, ref refKind) *node {
	n := &node{}
	f.li.add(n)
	f.declAt(n, head, t, typ, name, init, ref)
	return n
}

// declAt makes n, which is in the tree, the declaration that decl would add.
func (f *fnEm) declAt(n *node, head string, t types.Type, typ, name, init string, ref refKind) {
	s := f.li.sym(bareRef(name))
	s.typ, s.deps = plainType(typ), symSet{}
	s.bare = init == "" && fresh(t) == ""
	if f.mayWait() {
		s.isConst, s.ref = strings.HasPrefix(head, "const "), ref
		if ref == refNone && t != nil {
			s.owns = mustRelease(t)
		}
		if s.t, s.bytes = t, 8; t != nil {
			s.bytes = check.SizeOf(t)
		}
		s.addr = ref != refNone || t != nil && holdsAddress(t)
		if s.addr {
			s.deps.add(f.li.refs(init))
			s.init = init
		}
	}
	*n = node{kind: nDecl, sym: s, head: head, init: init}
}

// variable declares name, a value of type t, which init gives.
func (f *fnEm) variable(t types.Type, name, init string) {
	f.decl(ctype(t)+" ", t, ctype(t), name, init, refNone)
}

// declBare declares name with no value of its own.
func (f *fnEm) declBare(t types.Type, typ, name string) {
	f.decl(typ+" ", t, typ, name, "", refNone)
	f.li.sym(bareRef(name)).bare = true
}

// declStatic declares a temporary too large for the stack, in static storage. In
// the frame of a light task it is the task's own, since the task may go on in
// another thread.
func (f *fnEm) declStatic(t types.Type, name string) {
	f.declBare(t, ctype(t), name)
	f.li.sym(bareRef(name)).big = true
}

// constant notes that name is in static storage and never changes.
func (f *fnEm) constant(name string) { f.li.sym(bareRef(name)).static = true }

func plainType(typ string) string {
	return strings.TrimSuffix(strings.TrimPrefix(typ, "const "), "&")
}

// assign gives target a new value.
func (f *fnEm) assign(target, val string) {
	n := &node{kind: nText, text: fmt.Sprintf("%s = %s;", target, val)}
	if i := strings.IndexByte(target, refOpen); i >= 0 {
		root := f.li.sym(target[i+1 : i+strings.IndexByte(target[i:], refClose)])
		// Only a scalar is given its value whole: anything else may look at
		// what it held.
		if mark(root.name) == target && isScalar(root.typ) && root.ref == refNone {
			n.write, n.value = root, val
		}
	}
	f.li.add(n)
}

// line adds a statement.
func (f *fnEm) line(format string, args ...any) {
	f.li.add(&node{kind: nText, text: fmt.Sprintf(format, args...)})
}

// text is the C++ of the statements emit makes: a whole body, or that of a
// function of its own inside one.
func (f *fnEm) text(emit func()) string { return f.write(1, false, emit) }

// apart is the C++ of the statements emit makes, for a fragment of a statement
// around them. Variables stay references in it, and a wait cannot be in it. ind
// is how deep the statements stand in the fragment.
func (f *fnEm) apart(ind int, emit func()) string { return f.write(ind, true, emit) }

func (f *fnEm) write(ind int, marked bool, emit func()) string {
	li := f.li
	cur, blocks, inText := li.cur, li.blocks, li.inText
	b := li.newBlock(nil)
	li.cur, li.inText = b, true
	emit()
	li.cur, li.blocks, li.inText = cur, blocks, inText
	o := &writer{li: li, plain: true, marked: marked, lines: lines{ind: ind}}
	o.block(b)
	return o.b.String()
}

// group adds what emit makes as one statement, indented by ind.
func (f *fnEm) group(ind int, emit func()) {
	f.line("%s", strings.TrimSuffix(f.apart(ind, emit), "\n"))
}

// enter opens a block, whose statements follow until close.
func (f *fnEm) enter(n *node, loop bool) {
	b := f.li.newBlock(f.li.cur)
	b.loop = loop
	if n.kind == nIf {
		n.arms = append(n.arms, arm{cond: n.cond, body: b})
	} else {
		n.body = b
	}
	if n.kind != nIf || len(n.arms) == 1 {
		f.li.add(n)
	}
	f.li.cur = b
}

func (f *fnEm) openBlock() { f.enter(&node{kind: nBlock}, false) }

func (f *fnEm) openIf(cond string) { f.enter(&node{kind: nIf, cond: cond}, false) }

// orElse closes the arm of an if and opens the next; with no cond, the last.
func (f *fnEm) orElse(cond string) {
	f.close()
	n := f.li.cur.nodes[len(f.li.cur.nodes)-1]
	n.cond = cond
	f.enter(n, false)
}

func (f *fnEm) openWhile() { f.enter(&node{kind: nLoop, text: "while (true) {"}, true) }

// openFor opens a loop over the variable i, of the scalar type typ.
func (f *fnEm) openFor(typ, i, from, rest string) {
	s := f.li.sym(bareRef(i))
	s.typ, s.counter = typ, true
	f.enter(&node{kind: nLoop, sym: s, text: "; " + rest + ") {", init: from}, true)
}

func (f *fnEm) close() { f.li.cur = f.li.cur.up }

// leave leaves the function or a loop, when cond holds if there is one.
func (f *fnEm) leave(kind leaveKind, cond, value string) {
	f.li.add(&node{kind: nLeave, leave: kind, cond: cond, value: value})
}

func leaveText(kind leaveKind, value string) string {
	switch {
	case kind == leaveBreak:
		return "break;"
	case kind == leaveContinue:
		return "continue;"
	case value == "":
		return "return;"
	}
	return "return " + value + ";"
}

// ---------------------------------------------------------------- what an expression is

// placeOf says what the C++ expression s, emitted for e, is when a reference
// is bound to it. What it cannot tell is a value, which is then kept whole.
func (f *fnEm) placeOf(e ast.Expr, s string) refKind {
	if k, ok := f.li.places[s]; ok {
		return k
	}
	if isPath(s) {
		return refPath
	}
	x := ast.Unparen(e)
	switch x.(type) {
	case *ast.Name, *ast.Member, *ast.Index:
	default:
		return refNone
	}
	if strings.HasPrefix(s, "std::move(") {
		return refNone
	}
	if _, isConst := f.info.Refs[x].(*check.Const); isConst || f.info.Root(x) != nil {
		return refPlace
	}
	return refNone
}

// isPath reports whether s is a reference to a sym, or a field of one.
//
// Such a path is spelled again after a wait where C++ would have kept a
// reference, and the two are one address, whatever happened to the value:
//
//   - It has no index, no call and no pointer in it, only fields, and a field
//     is at a fixed distance from the start of its variable. What a growable
//     list or an optional holds is reached by an index or by *, and is a
//     refPlace: its address is taken once, as C++ would.
//   - Its variable does not move. It is in the frame, which stays where it is,
//     or a parameter: a member of the frame, or for an inout one an address in
//     the caller's frame, which the caller holds (wait.held). Its name is its
//     own (varName ends in a number), so no other variable is meant later.
//   - It is needed for as long as the path is: it is in the path's deps.
//
// So moving the value out of the variable, or giving it another, shows through
// the path exactly when it shows through the reference of an ordinary
// function. That neither happens while the reference is used is for the
// checker (6.1), and for forStmt, which walks a copy if the body changes the
// list.
func isPath(s string) bool {
	if s == "" || s[0] != refOpen {
		return false
	}
	rest := s[strings.IndexByte(s, refClose)+1:]
	for _, field := range strings.Split(rest, ".") {
		if field != "" && !isIdent(field) {
			return false
		}
	}
	return rest == "" || rest[0] == '.'
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, c := range s {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

// isPlace notes that the C++ expression s is one, and gives it back.
func (f *fnEm) isPlace(s string) string {
	if !strings.HasPrefix(s, "std::move(") {
		f.li.places[s] = refPlace
	}
	return s
}

func isScalar(typ string) bool {
	switch typ {
	case "bool", "float", "double", "std::size_t", "bz::i128":
		return true
	}
	return (strings.HasPrefix(typ, "std::int") || strings.HasPrefix(typ, "std::uint")) && strings.HasSuffix(typ, "_t")
}

// holds is types.Holds, for what a call that can fail gives too.
func holds(t types.Type, is func(types.Type) bool) bool {
	r, ok := t.(*types.Result)
	return types.Holds(t, is) || ok && r.Err != nil && types.Holds(r.Err, is)
}

// mustRelease reports whether a value of type t holds something to release.
// The C++ checks the answer (bz::light::room).
func mustRelease(t types.Type) bool { return !types.Lent(t) && holds(t, isOwned) }

// holdsAddress reports whether a value of type t may hold the address of a
// variable.
func holdsAddress(t types.Type) bool {
	return holds(t, func(t types.Type) bool {
		_, isView := t.(*types.View)
		return isView || types.Lent(t)
	})
}
