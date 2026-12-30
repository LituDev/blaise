package emit

import (
	"math/big"
	"testing"

	"github.com/LituDev/blaise/internal/types"
)

func rng(lo, hi string) types.Type {
	l, _ := new(big.Int).SetString(lo, 10)
	h, _ := new(big.Int).SetString(hi, 10)
	return &types.Int{Lo: l, Hi: h}
}

func TestNarrowOK(t *testing.T) {
	i64 := rng("-9223372036854775808", "9223372036854775807")
	u64 := rng("0", "18446744073709551615")
	small := rng("-100", "100")
	pos := rng("1", "9")
	notMin := rng("-9223372036854775807", "9223372036854775807")
	for _, c := range []struct {
		name        string
		op          string
		lt, rt, res types.Type
		want        bool
	}{
		{"small sum", "+", small, small, rng("-200", "200"), true},
		{"comparison of I64", "<", i64, i64, nil, true},
		{"U64 operand", "<", u64, small, nil, false},
		{"result past I64", "*", i64, small, rng("-922337203685477580800", "922337203685477580700"), false},
		{"division by a positive", "/", i64, pos, i64, false},
		{"division without INT64_MIN", "/", notMin, small, i64, true},
		{"remainder with INT64_MIN", "%", i64, small, small, false},
		{"shift", ">>", small, pos, small, false},
		{"left shift", "<<", small, pos, small, false},
		{"not an integer", "+", types.F64, small, small, false},
	} {
		if got := narrowOK(c.op, c.lt, c.rt, c.res); got != c.want {
			t.Errorf("%s: narrowOK(%s) = %v, want %v", c.name, c.op, got, c.want)
		}
	}
}

// TestLitWide: C++ has no integer literal wider than 64 bits, so a constant
// past one is built from its two halves (found by blaise fuzz: the emitted
// 18446744073709551616ULL did not compile).
func TestLitWide(t *testing.T) {
	two64 := new(big.Int).Lsh(big.NewInt(1), 64)
	cases := map[string]string{
		"5":                              "((bz::i128)5ULL)",
		"-5":                             "(-(bz::i128)5ULL)",
		two64.String():                   "((bz::i128)(((bz::u128)1ULL << 64) | (bz::u128)0ULL))",
		new(big.Int).Neg(two64).String(): "((bz::i128)(((bz::u128)18446744073709551615ULL << 64) | (bz::u128)0ULL))",
		"18446744073709551615":           "((bz::i128)18446744073709551615ULL)",
	}
	for in, want := range cases {
		v, _ := new(big.Int).SetString(in, 10)
		if got := lit(v); got != want {
			t.Errorf("lit(%s) = %s, want %s", in, got, want)
		}
	}
}

// TestNoFiniteLoops: a Blaise loop that never ends must hang, not be
// deleted by the optimiser as C++ allows (found by blaise fuzz).
func TestNoFiniteLoops(t *testing.T) {
	for name, fl := range map[string][]string{"debug": Flags, "release": ReleaseFlags} {
		found := false
		for _, f := range fl {
			found = found || f == NoFiniteLoops
		}
		if !found {
			t.Errorf("the %s flags lack %s", name, NoFiniteLoops)
		}
	}
}

func TestShift64(t *testing.T) {
	in := func(lo int64, hi *big.Int) types.Type { return &types.Int{Lo: big.NewInt(lo), Hi: hi} }
	n := big.NewInt
	u65 := new(big.Int).Lsh(big.NewInt(1), 65)
	for _, c := range []struct {
		op          string
		lt, rt, res types.Type
		want        bool
	}{
		{">>", in(0, maxU64), in(0, n(63)), in(0, maxU64), true},
		{"<<", in(0, n(1)), in(0, n(63)), in(0, maxU64), true},
		{">>", in(0, maxU64), in(0, n(64)), in(0, maxU64), false},
		{"<<", in(0, n(8)), in(0, n(62)), in(0, u65), false},
		{">>", in(-1, n(8)), in(0, n(3)), in(-1, n(8)), false},
		{">>", in(0, u65), in(0, n(3)), in(0, maxU64), false},
	} {
		if got := shift64(c.op, c.lt, c.rt, c.res); got != c.want {
			t.Errorf("shift64(%s, %s, %s, %s) = %v", c.op, c.lt, c.rt, c.res, got)
		}
	}
}

// What does not fit 64 bits with a sign may fit them without: such operands are
// compared, and combined bit by bit, in registers and not in __int128.
func TestUnsignedOK(t *testing.T) {
	u64 := rng("0", "18446744073709551615")
	past := rng("0", "18446744073709551616")
	small := rng("-1", "9")
	for _, c := range []struct {
		op     string
		lt, rt types.Type
		want   bool
	}{
		{"<", u64, u64, true},
		{"&", u64, u64, true},
		{"%", u64, u64, true},
		{"+", u64, u64, false}, // the sum may not fit, which a sanitized build must see
		{"<", u64, small, false},
		{"==", past, u64, false},
		{"<", types.F64, u64, false},
	} {
		if got := unsignedOK(c.op, c.lt, c.rt); got != c.want {
			t.Errorf("unsignedOK(%s, %v, %v) = %v, want %v", c.op, c.lt, c.rt, got, c.want)
		}
	}
}

func TestBoundWidth(t *testing.T) {
	i64 := rng("-9223372036854775808", "9223372036854775807")
	u64 := rng("0", "18446744073709551615")
	small := rng("-100", "100")
	for _, c := range []struct {
		name string
		args []types.Type
		want string
	}{
		{"min", []types.Type{i64, small}, "bz::L"},
		{"max", []types.Type{u64, u64}, "bz::U"},
		{"max", []types.Type{u64, small}, "bz::I"},
		{"abs", []types.Type{small}, "bz::L"},
		{"abs", []types.Type{i64}, "bz::I"}, // of the lowest I64 it is 2^63
	} {
		if got := boundWidth(c.name, c.args); got != c.want {
			t.Errorf("boundWidth(%s, %v) = %s, want %s", c.name, c.args, got, c.want)
		}
	}
}
