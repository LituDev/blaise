// Table operations, predicates and table loops.

package emit

import (
	"fmt"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/types"
)

func (f *fnEm) tableOp(ci *check.CallInfo, op string, rt types.Type) string {
	to := f.info.Refs[ci.Recv].(*check.TableObj)
	tbl := tableName(to)
	switch op {
	case "edit", "edit_at", "remove", "drop", "remove_where":
		f.changed = append(f.changed, to.T)
	}
	switch op {
	case "insert":
		v := once(f.value(ci.Args[0], to.T.Row))
		return f.hoist(fmt.Sprintf("bz::or_fail(%s.insert(%s), bz::Full_::Full_)", tbl, v), rt)
	case "get", "edit", "remove":
		return f.hoist(fmt.Sprintf("%s.%s(%s)", tbl, op, f.value(ci.Args[0], to.T.Id)), rt)
	case "drop":
		return f.hoist(fmt.Sprintf("%s.discard(%s)", tbl, f.value(ci.Args[0], to.T.Id)), rt)
	case "at", "edit_at":
		// A view is a reference into the table: never copied into a temporary.
		return fmt.Sprintf("%s.%s(%s)", tbl, op, f.value(ci.Args[0], to.T.Id))
	case "find", "remove_where":
		return f.hoist(fmt.Sprintf("%s.%s(%s)", tbl, op, f.predicate(ci.Args[0], to.T.Row)), rt)
	}
	return fmt.Sprintf("/* unsupported table operation %s */ 0", op)
}

// predicate renders a table predicate as a lambda over a row. The
// statements its value needs are emitted inside the lambda.
func (f *fnEm) predicate(e ast.Expr, row *types.Record) string {
	r := f.newTmp()
	f.rows = append(f.rows, r)
	body := f.apart(1, func() { f.leave(leaveReturn, "", f.value(e, types.Bool)) })
	f.rows = f.rows[:len(f.rows)-1]
	return fmt.Sprintf("[&](const %s& %s) -> bool {\n%s}", ctype(row), r, body)
}

// tableFor walks the live rows of a table in slot order.
func (f *fnEm) tableFor(x *ast.ForStmt, to *check.TableObj) {
	tbl := tableName(to)
	s := f.newTmp()
	// Slots at or above high have never been used (see bz::Table).
	f.openFor("std::uint32_t", s, "0", fmt.Sprintf("%s < %s.high; ++%s", s, tbl, s))
	f.leave(leaveContinue, fmt.Sprintf("!%s.in_use(%s)", tbl, s), "")
	v := f.info.Defs[&x.Var]
	head := "const " + ctype(to.T.Row) + "& "
	if x.Edit {
		f.changed = append(f.changed, to.T)
		head = ctype(to.T.Row) + "& "
	}
	f.decl(head, to.T.Row, ctype(to.T.Row), f.name(v), fmt.Sprintf("%s.row(%s)", tbl, s), refPlace)
	if x.Key != nil {
		k := f.info.Defs[x.Key]
		if f.mayWait() {
			f.decl("const "+ctype(to.T.Id)+" ", to.T.Id, ctype(to.T.Id), f.name(k), fmt.Sprintf("%s{%s, %s.gen(%s)}", ctype(to.T.Id), s, tbl, s), refNone)
		} else {
			f.line("const %s %s{%s, %s.gen(%s)};", ctype(to.T.Id), f.name(k), s, tbl, s)
		}
	}
	f.loopBody(x)
}
