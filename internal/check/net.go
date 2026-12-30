// TCP sockets and the clock: the functions of the Net and Clock
// capabilities (spec 12.1).

package check

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// A listener and a connection are named the way a table's rows are: by a
// slot and a generation in a table the runtime keeps. So they are plain
// values, kept in records, tables and states, and one that was closed is
// stale, not dangling.
var (
	listenerTable = &types.Table{Name: "listeners", Row: &types.Record{Name: "ListenerRow"}}
	connTable     = &types.Table{Name: "connections", Row: &types.Record{Name: "ConnRow"}}
	ListenerId    = &types.RowId{Table: listenerTable, Name: "Listener"}
	ConnId        = &types.RowId{Table: connTable, Name: "Conn"}

	// NetError is why a function of Net did not do what was asked. Wait is
	// not a fault: nothing can be done now without blocking.
	NetErrorEnum = failures("NetError", "Wait", "Closed", "Full", "Stale", "Denied", "InUse", "Invalid", "Failed")
)

// NetMaxDefault is how many listeners and connections a program has open
// at most when project.toml does not say (net_max).
const NetMaxDefault = 256

// waitMax is the longest a deadline is, in milliseconds: an hour.
const waitMax = 3_600_000

var netArgs = map[string][]string{
	"listen": {"port"}, "connect": {"address", "port"}, "accept": {"listener"},
	"port": {"listener"}, "read": {"conn", "into"}, "write": {"conn", "bytes"},
	"close": {"socket"}, "drop": {"socket"},
}

// NetWithin is the deadline of a call of Net, or nil when it does not wait.
func (ci *CallInfo) NetWithin() ast.Expr {
	if !strings.HasPrefix(ci.Builtin, "net.") || !ci.does(waits) {
		return nil
	}
	return ci.Args[len(ci.Args)-1]
}

// netCall checks net.<name>(...).
func (fc *fnCtx) netCall(e *ast.Call, name string, info *CallInfo) val {
	labels, ok := netArgs[name]
	if !ok {
		fc.errorf(diag.CheckUnknown, e.Fn.ExprSpan(), "Net has no member %s; it has listen, connect, accept, port, read, write, close and drop", name)
		return fc.skipArgs(e)
	}
	if name == "listen" && len(e.Args) == 2 {
		labels = []string{"port", "address"} // of one network of the machine's only
	}
	call, waiting := e, deedOf("net."+name)&waits != 0
	var within *ast.Arg
	// One argument more is the deadline, and within says so when its label is not there.
	if n := len(e.Args); waiting && n > 0 && (n == len(labels)+1 || e.Args[n-1].Label != nil && e.Args[n-1].Label.Name == "within") {
		within = &e.Args[n-1]
		short := *e
		short.Args = e.Args[:n-1]
		call = &short
	}
	args, ok := fc.matchArgs(call, name, labels, true)
	if !ok {
		return fc.skipArgs(e)
	}
	if waiting && within == nil {
		fc.errorf(diag.CheckArgs, e.Span, "every wait has a deadline, and this %s has none", name).Expected = "net." + name + "(" + strings.Join(labels, ", ") + ", within: ms)"
		return fc.skipArgs(e)
	}
	info.Builtin = "net." + name
	info.Args = args
	// The deadline is worked out after the others, or alone where they are refused.
	deadline := func() {
		if within != nil {
			info.Args = append(info.Args, fc.within(*within, name))
			within = nil
		}
	}
	defer deadline()
	fc.c.prog.Net = true
	fails := func(t types.Type) val {
		r := fc.freshVal(t)
		r.declared = true
		r.t = &types.Result{Val: t, Err: NetErrorEnum}
		return r
	}
	arg := func(i int, t types.Type) {
		fc.convert(args[i], fc.value(args[i], t), t)
	}
	address := func(i int) {
		v := fc.value(args[i], nil)
		if _, ok := v.t.(*types.Text); !ok {
			fc.unfit(args[i], v, "an address is Text")
		}
	}
	u16 := types.Named("U16")
	switch name {
	case "listen":
		arg(0, u16)
		if len(args) == 2 {
			address(1)
		}
		return fails(ListenerId)
	case "connect":
		address(0)
		arg(1, u16)
		return fails(ConnId)
	case "accept":
		arg(0, ListenerId)
		return fails(ConnId)
	case "port":
		arg(0, ListenerId)
		return fails(u16)
	case "read":
		return fc.netRead(args, info, deadline)
	case "write":
		arg(0, ConnId)
		frame := fc.frame
		v := fc.value(args[1], nil)
		if _, ok := ast.Unparen(args[1]).(*ast.Slice); ok {
			fc.frame = frame // a slice is sent from its base, with no list in between
		}
		ct, ok := v.t.(*types.Coll)
		if !ok || ct.Kind != types.KindList || !isU8(ct.Elem) {
			return fc.unfit(args[1], v, "write sends Bytes")
		}
		r := fails(types.RangeOf(big.NewInt(0), big.NewInt(ct.Cap)))
		if v.len != "" && r.smt != "" {
			r.okFacts = []string{fmt.Sprintf("(<= %s %s)", r.smt, v.len)}
		}
		return r
	}
	v := fc.value(args[0], nil) // close and drop
	if !isSocket(v.t) {
		return fc.unfit(args[0], v, "%s takes a Listener or a Conn", name)
	}
	if name == "drop" {
		return val{t: types.Unit} // of one that may be closed already: no failure
	}
	return val{t: &types.Result{Val: types.Unit, Err: NetErrorEnum}}
}

// netRead checks net.read(conn, into: buf): it appends what has arrived,
// as much as there is room for, and gives how many bytes that was.
// deadline checks its last argument, before anything is read: like an inout argument,
// the buffer is the one that it leaves.
func (fc *fnCtx) netRead(args []ast.Expr, info *CallInfo, deadline func()) val {
	fc.convert(args[0], fc.value(args[0], ConnId), ConnId)
	root, cur, suffix := fc.place(args[1], false)
	held := heldPlaces{}
	held.hold(fc, 1, args[1], root)
	deadline()
	if held[1].changed(fc) {
		_, cur, _ = fc.place(args[1], false)
	}
	if root == nil {
		return bad()
	}
	ct, ok := cur.t.(*types.Coll)
	if !ok || ct.Kind != types.KindList || !isU8(ct.Elem) || ct.Grow {
		return fc.unfit(args[1], cur, "read appends to Bytes[max N]")
	}
	oldLen := cur.len
	newRaw := fc.rewrite(root, suffix)
	n := types.RangeOf(big.NewInt(0), big.NewInt(ct.Cap))
	info.T = n
	r := fc.freshVal(n)
	r.declared = true
	r.t = &types.Result{Val: n, Err: NetErrorEnum}
	if !fieldPath(suffix) || oldLen == "" || r.smt == "" {
		return r
	}
	newLen := fc.symVal(newRaw+suffix, ct).len
	r.okFacts = []string{fmt.Sprintf("(= %s (+ %s %s))", newLen, oldLen, r.smt)}
	r.errFacts = []string{fmt.Sprintf("(= %s %s)", newLen, oldLen)}
	return r
}

// clockCall checks clock.millis(): milliseconds on a clock that only goes
// forward. Only the difference between two readings means something.
func (fc *fnCtx) clockCall(e *ast.Call, name string, info *CallInfo) val {
	if name != "millis" {
		fc.errorf(diag.CheckUnknown, e.Fn.ExprSpan(), "Clock has no member %s; it has millis", name)
		return fc.skipArgs(e)
	}
	args, ok := fc.matchArgs(e, name, nil, true)
	if !ok {
		return fc.skipArgs(e)
	}
	info.Builtin = "clock.millis"
	info.Args = args
	r := fc.freshVal(types.Named("U64"))
	r.declared = true
	return r
}
