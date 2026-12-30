// Moves of non-copyable values (spec 6).

package check

import (
	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// moveFrom marks a whole variable read in a moving position (a binding,
// an assignment, a sink argument, a record field, a pushed or inserted
// value) as moved, unless its type is copied freely (spec 6).
func (fc *fnCtx) moveFrom(e ast.Expr) {
	n, ok := ast.Unparen(e).(*ast.Name)
	if !ok {
		return
	}
	v, ok := fc.c.info.Refs[n].(*Var)
	if !ok || types.Copyable(v.Type) {
		return
	}
	if !v.Owned {
		fc.lentAway(v, n.Span)
		return
	}
	fc.st.moved[v] = true
	delete(fc.st.pending, v) // a task moved on is joined by its new owner
	fc.c.info.Moves[n] = true
	fc.gave(n, v)
}

// lentAway reports v, which this function was lent, given away at sp when what it holds has
// one owner. Anything else is copied there.
func (fc *fnCtx) lentAway(v *Var, sp ast.Span) {
	switch {
	case isTask(v.Type):
		if !isGroup(v.Type) {
			return // refused where the parameter is declared
		}
		fc.errorf(diag.CheckTask, sp, "%s is joined by the caller, who lent it; to join it here or to give it away, take it as sink", v.Name)
	case holdsGrow(v.Type):
		fc.errorf(diag.CheckMoved, sp, "%s is not this function's to give away, and a growable list is never copied without being asked; take it as sink, or append it to a new list", v.Name)
	case holdsOwned(v.Type) && v.Param:
		fc.errorf(diag.CheckMoved, sp, "%s is not this function's to give away, and an owned handle is never copied; take it as sink", v.Name)
	case holdsOwned(v.Type):
		fc.errorf(diag.CheckMoved, sp, "%s is lent by the pattern that names it, and an owned handle is never copied; to own it, write let %s = ... else ...", v.Name, v.Name)
	}
}

// checkLoopMoves reports variables declared before a loop and moved in its
// body without being given a new value: the next iteration would use them.
func (fc *fnCtx) checkLoopMoves(base state, leaves bool, sp ast.Span) {
	if leaves {
		return
	}
	for v := range fc.st.moved {
		if _, outer := base.ver[v]; outer && !base.moved[v] {
			if holdsOwned(v.Type) {
				fc.errorf(diag.CheckMoved, sp, "%s is moved inside this loop, so the next iteration would use it; assign it a new value", v.Name)
				continue
			}
			fc.errorf(diag.CheckMoved, sp, "%s is moved inside this loop, so the next iteration would use it; use copy(%s) or assign it a new value", v.Name, v.Name)
		}
	}
}
