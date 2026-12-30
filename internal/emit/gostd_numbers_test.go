package emit_test

import (
	"fmt"
	"math/big"
	"math/rand/v2"
)

func init() { opsOf["numbers"] = numberOps }

// anyBig is a number of up to n bytes, often one with digits that are all 0s or
// all 1s, where carries go wrong.
func anyBig(r *rand.Rand, n int) []byte {
	x := make([]byte, r.IntN(n+1))
	for i := 0; i < len(x); {
		fill, run := byte(r.Uint32()), 1+r.IntN(20)
		how := r.IntN(4)
		for ; run > 0 && i < len(x); run, i = run-1, i+1 {
			x[i] = [...]byte{byte(r.Uint32()), 0, 0xFF, fill}[how]
		}
	}
	return x
}

func twoBig(n int) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return anyBig(r, n), anyBig(r, n) }
}

func num(b []byte) *big.Int { return new(big.Int).SetBytes(b) }

var numberOps = []goOp{
	{"bigparse", func(r *rand.Rand) ([]byte, []byte) {
		return damaged(r, []byte(num(anyBig(r, 40)).String()), "0123456789-_x"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		for _, c := range a {
			if c < '0' || c > '9' {
				return nil, false
			}
		}
		n, ok := new(big.Int).SetString(string(a), 10)
		if !ok {
			return nil, false
		}
		return n.Bytes(), true
	}},
	{"bigsums", twoBig(100), yes(func(a, b []byte) []byte {
		x, y, z := num(a), num(b), new(big.Int)
		out := fmt.Appendf(nil, "%x ", z.Add(x, y))
		out = fmt.Appendf(out, "%x ", z.Mul(x, y))
		out = fmt.Appendf(out, "%x ", z.Abs(z.Sub(x, y)))
		out = fmt.Appendf(out, "%x ", z.Sqrt(x))
		out = fmt.Appendf(out, "%x ", z.Lsh(x, 67))
		return fmt.Appendf(out, "%x ", z.Rsh(x, 70))
	})},
	{"bigdiv", twoBig(100), func(a, b []byte) ([]byte, bool) {
		x, y := num(a), num(b)
		if y.Sign() == 0 {
			return nil, false
		}
		q, m := new(big.Int).QuoRem(x, y, new(big.Int))
		return fmt.Appendf(nil, "%x %x ", q, m), true
	}},
	{"bigmod", func(r *rand.Rand) ([]byte, []byte) {
		y := anyBig(r, 30)
		if r.IntN(3) == 0 {
			y = [][]byte{{97}, {1, 0, 1}, {0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xC5}, num(nil).Sub(num(nil).Lsh(big.NewInt(1), 127), big.NewInt(1)).Bytes(), {0x02, 0x31}}[r.IntN(5)]
		}
		return anyBig(r, 30), y
	}, func(a, b []byte) ([]byte, bool) {
		x, y, z := num(a), num(b), new(big.Int)
		if y.Sign() == 0 {
			return nil, false
		}
		out := fmt.Appendf(nil, "%x ", z.GCD(nil, nil, x, y))
		one := z.Cmp(big.NewInt(1)) == 0
		out = fmt.Appendf(out, "%x %v", z.Exp(x, x, y), y.ProbablyPrime(20))
		if one {
			if y.Cmp(big.NewInt(1)) == 0 {
				return fmt.Appendf(out, "0 "), true
			}
			out = fmt.Appendf(out, "%x ", z.ModInverse(x, y))
		}
		return out, true
	}},
	{"bigtext", twoBig(100), yes(func(a, _ []byte) []byte { return fmt.Appendf(nil, "%s %s", num(a), num(a).Text(36)) })},
}
