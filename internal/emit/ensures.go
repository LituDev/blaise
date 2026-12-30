// Run-time checks of the ensures clauses of foreign contracts (spec 14).
// The checker translates them, in the same walk that gives them their SMT
// meaning (check/clause_cpp.go); this file only places the tests. A clause
// it could not translate leaves the program untrusted (Trusted), so the
// release build keeps every proven site's test.

package emit

import (
	"fmt"

	"github.com/LituDev/blaise/internal/check"
)

// ensured is a clause that must hold after a call, and what to say when it does not.
type ensured struct{ holds, why string }

// foreignEnsures gives the snapshots to take before a call to the foreign
// function f and the tests to run after it, on the result r_: none when f's
// clauses are not tested.
func foreignEnsures(f *check.Func) (olds []string, checks []ensured) {
	ec := f.Foreign.Ensures
	if ec == nil {
		return nil, nil
	}
	for i, cond := range ec.Conds {
		msg := cquote(fmt.Sprintf("%s broke its contract: ensures %s", fullName(f), check.ExprString(f.Ensures[i])))
		checks = append(checks, ensured{cond, msg})
	}
	return ec.Olds, checks
}

// ensuresCheckable reports whether every ensures clause of f is tested at
// run time: f is not foreign, has none, or its clauses translated.
func ensuresCheckable(f *check.Func) bool {
	return f.Foreign == nil || len(f.Ensures) == 0 || f.Foreign.Ensures != nil
}
