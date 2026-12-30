// What every loop has in common: for, while, a for over a table and a parallel for.
// loopHead forgets what a turn may change, turns finds the invariants and checks the
// loop from its head, turn checks one body, and exitLoop says what is known after.

package check

import (
	"slices"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
)

// loopHead forgets what n, the code that is run at each turn of the loop, may change.
func (fc *fnCtx) loopHead(sp ast.Span, n any) *loopPlan {
	lp := &loopPlan{span: sp, pre: fc.st.clone(), changed: fc.changedIn(n)}
	fc.havoc(lp.changed)
	return lp
}

// turns finds what every turn of the loop n keeps, and then checks a turn that
// starts with that: run assumes what holds in the body and calls turn. What is
// known afterwards is what is known at the head.
func (fc *fnCtx) turns(lp *loopPlan, n any, run func(*loopCtx)) *loopCtx {
	lp.head = fc.st.clone()
	if n != nil {
		lp.inv = fc.infer(n, lp, run)
	}
	lp.before = len(fc.facts)
	fc.assumeAll(lp.inv, lp.ctr)
	mark, loop := len(fc.facts), &loopCtx{}
	run(loop)
	fc.facts, fc.st = fc.facts[:mark], lp.head
	return loop
}

// turn checks one turn of the loop.
func (fc *fnCtx) turn(lp *loopPlan, loop *loopCtx, body *ast.Block) {
	fc.turnOf(lp, loop, func() bool {
		_, leaves := fc.blockValue(body, nil, true)
		return leaves
	})
}

// turnOf is turn for a body that check checks, which reports whether it leaves. It
// looks at what the turn did, for every way one ends and another begins: the end of
// the body and each continue.
func (fc *fnCtx) turnOf(lp *loopPlan, loop *loopCtx, check func() bool) {
	loop.span, loop.ctr = lp.span, lp.ctr
	fc.loops = append(fc.loops, loop)
	if !check() {
		fc.edgeHere(true)
	}
	fc.st = lp.head.clone()
	fc.alsoMoved(loop.backs)
	fc.checkLoopMoves(lp.head, false, lp.span)
	for _, e := range slices.Concat(loop.backs, loop.breaks) {
		if name := unforgotten(lp.pre, lp.head, e.st); name != "" {
			fc.errorf(diag.ProveSolver, lp.span, "a fault of the compiler, and not of the program: this loop changes %s, and the proof took it to stay the same", name).Expected = "a report of this program"
			break
		}
	}
	fc.loops = fc.loops[:len(fc.loops)-1]
}
