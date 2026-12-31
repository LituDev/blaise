// What each function of the language does, besides giving a value.

package check

import "strings"

// deed is what a call of one does, for the rules that ask: is a failure answered
// (quiet.go), may a light task be put aside (waits.go), may a part of a parallel
// for do it (parallelreach.go), what may be read after it (order.go).
type deed uint8

const (
	// changes: the place it is called on, or given to write in. The call is a
	// statement of its own in the C++.
	changes deed = 1 << iota
	lends        // that place is lent to be written
	shows        // what another thread or the outside sees: it sends, prints, joins, closes
	looks        // at what another thread or the outside changes
	makes        // a channel or a group of tasks
	waits        // for something else, with a deadline
	grows        // the list, whose elements are on the heap if it has no max
)

// deedOf is what the builtin named b in a CallInfo does. One that only reads or
// computes does nothing.
func deedOf(b string) deed {
	switch b {
	case "list.push", "list.append", "list.append_back", "list.append_filled", "list.reserve":
		return changes | grows
	case "list.pop", "list.truncate", "text.append":
		return changes
	case "chan.send", "chan.recv", "task.join", "net.connect", "net.accept", "net.read", "net.write":
		return shows | waits
	case "chan.take", "chan.close", "net.listen", "net.close", "net.drop", "out.write", "out.write_line":
		return shows
	case "chan.closed", "net.port":
		return looks
	case "chan", "tasks":
		return makes
	}
	if name, ok := strings.CutPrefix(b, "table."); ok {
		switch op := tableOps[name]; {
		case op.rows:
			return changes
		case op.write:
			return lends
		}
	}
	if strings.HasPrefix(b, "write_") {
		return changes
	}
	return 0
}

// does reports whether the call does one of the things d.
func (ci *CallInfo) does(d deed) bool { return deedOf(ci.Builtin)&d != 0 }
