package emit

import (
	"math"
	"math/big"

	"github.com/LituDev/blaise/internal/types"
)

// Integer arithmetic is emitted in bz::i128 by default, which holds every
// intermediate of I64 and U64 operands exactly. When the checker's ranges
// show that both operands and the result fit in 64 signed bits, the
// operation is emitted in std::int64_t instead (bz::L): the same result,
// without 128-bit multiplies and the library call a 128-bit division costs.
// It made rtp_ticks_to_micros in bench/rtpunwrap 4 times faster.

var (
	minI64 = big.NewInt(math.MinInt64)
	maxI64 = big.NewInt(math.MaxInt64)
	maxU64 = new(big.Int).SetUint64(math.MaxUint64)
)

// fits64 reports whether every value of t fits std::int64_t.
func fits64(t types.Type) bool {
	it, ok := t.(*types.Int)
	return ok && it.Lo.Cmp(minI64) >= 0 && it.Hi.Cmp(maxI64) <= 0
}

// loopFits64 reports whether a range loop from lo to hi can count in
// std::int64_t: both bounds fit, and the counter never steps past the
// largest one. An exclusive loop stops at hi; an inclusive one goes one past
// it, so hi must stay under INT64_MAX. A 128-bit counter costs two
// instructions more an iteration, and stops clang vectorizing the loop.
func loopFits64(lo, hi types.Type, inclusive bool) bool {
	if !fits64(lo) || !fits64(hi) {
		return false
	}
	return !inclusive || hi.(*types.Int).Hi.Cmp(maxI64) < 0
}

// shift64 reports whether a shift of lt by rt, with result type res, is exact
// in std::uint64_t: the value is one, the count at most 63, and what a shift
// to the left loses is what its modulus drops. In 128 bits each shift takes
// two instructions more, for a count of 64 and over.
func shift64(op string, lt, rt, res types.Type) bool {
	unsigned := func(t types.Type, hi *big.Int) bool {
		it, ok := t.(*types.Int)
		return ok && it.Lo.Sign() >= 0 && it.Hi.Cmp(hi) <= 0
	}
	return unsigned(lt, maxU64) && unsigned(rt, big.NewInt(63)) && (op == ">>" || unsigned(res, maxU64))
}

// narrowOK reports whether op on operands of types lt and rt, with result
// type res (nil for a comparison), is exact in std::int64_t. Shifts are left
// out: a shift by 64 or more is undefined in C++. Division and remainder
// are left out when the dividend can be INT64_MIN, whose quotient by -1
// overflows (and INT64_MIN % -1 is undefined though its result, 0, fits).
func narrowOK(op string, lt, rt, res types.Type) bool {
	if !fits64(lt) || !fits64(rt) || (res != nil && !fits64(res)) {
		return false
	}
	switch op {
	case ">>", "<<":
		return false
	case "/", "%":
		return lt.(*types.Int).Lo.Cmp(minI64) > 0
	}
	return true
}

// fitsU64 reports whether every value of t fits std::uint64_t.
func fitsU64(t types.Type) bool {
	it, ok := t.(*types.Int)
	return ok && it.Lo.Sign() >= 0 && it.Hi.Cmp(maxU64) <= 0
}

// unsignedOK reports whether op on operands of types lt and rt is exact in
// std::uint64_t whatever they are. Sums, differences and products are left out,
// which would wrap silently where a range is wrong: in 128 bits the sanitized
// build finds that.
func unsignedOK(op string, lt, rt types.Type) bool {
	switch op {
	case "==", "!=", "<", "<=", ">", ">=", "&", "|", "^", "/", "%":
		return fitsU64(lt) && fitsU64(rt)
	}
	return false
}

// boundWidth is the function (bz::L, bz::U or bz::I) that holds every argument
// of min, max, abs or clamp, and what it gives, exactly.
func boundWidth(name string, args []types.Type) string {
	signed, unsigned := true, true
	for _, t := range args {
		signed = signed && fits64(t)
		unsigned = unsigned && fitsU64(t)
	}
	switch {
	case signed && (name != "abs" || args[0].(*types.Int).Lo.Cmp(minI64) > 0):
		return "bz::L"
	case unsigned:
		return "bz::U"
	}
	return "bz::I"
}

// widthOf is the function (bz::L, bz::U or bz::I) that holds every value of t.
// A conversion from 128 bits to a float is a call of the compiler's library.
func widthOf(t types.Type) string {
	switch {
	case fits64(t):
		return "bz::L"
	case fitsU64(t):
		return "bz::U"
	}
	return "bz::I"
}
