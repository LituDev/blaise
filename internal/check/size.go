// Table lengths. The length of each table is a hidden variable, which changes version on
// insert, remove and calls that write the table, so clauses can relate `t.len` before
// and after.

package check

import (
	"fmt"

	"github.com/LituDev/blaise/internal/types"
)

// sizeOf is the SMT term of the current length of t.
func (fc *fnCtx) sizeOf(t *types.Table) string { return fc.varVal(fc.tables[t].size).smt }

// resize starts a new version of t's length and returns the terms of the
// length before and after.
func (fc *fnCtx) resize(t *types.Table) (before, after string) {
	before = fc.sizeOf(t)
	fc.newVersion(fc.tables[t].size)
	return before, fc.sizeOf(t)
}

// guarded assumes facts that hold when g, and others when not g.
func (fc *fnCtx) guarded(g string, ok, fail []string) {
	for _, f := range ok {
		fc.assume(fmt.Sprintf("(=> %s %s)", g, f))
	}
	for _, f := range fail {
		fc.assume(fmt.Sprintf("(=> (not %s) %s)", g, f))
	}
}
