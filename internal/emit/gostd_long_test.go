package emit_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"math/rand/v2"
	"testing"
)

// longArgs are longer inputs for operations of opsOf whose functions take many
// bytes at a time once there are enough.
var longArgs = map[string]func(r *rand.Rand) (a, b []byte){
	"sha1":   noises(2000),
	"md5":    noises(2000),
	"sha256": noises(2000),
	"sha512": noises(2000),
	"sha384": noises(2000),
	"sha3":   noises(2000),
	"shake":  noises(2000),
	"cut":    pairs(1000, 1000),
	"sums":   noises(2000),
	"gcm":    pairs(3000, 1000),
	"hex":    noises(300),
	"aes": func(r *rand.Rand) ([]byte, []byte) {
		key := make([]byte, 16+8*r.IntN(3))
		for i := range key {
			key[i] = byte(r.Uint32())
		}
		return noise(r, 2000), key
	},
	"unhex": func(r *rand.Rand) ([]byte, []byte) {
		x := []byte(hex.EncodeToString(noise(r, 100)))
		if r.IntN(2) == 0 {
			x = bytes.ToUpper(x)
		}
		return damaged(r, x, "gG@`/: \xff"), nil
	},
	"base64": func(r *rand.Rand) ([]byte, []byte) { return noise(r, 300), nil },
	"unbase64": func(r *rand.Rand) ([]byte, []byte) {
		return damaged(r, base64.StdEncoding.AppendEncode(nil, noise(r, 150)), "-_=*@[`{:, \xff"), nil
	},
	"places": func(r *rand.Rand) ([]byte, []byte) {
		a := bytes.Repeat([]byte("plain text, "), r.IntN(30))
		if r.IntN(4) > 0 {
			at := r.IntN(len(a) + 1)
			a = append(a[:at:at], append([]byte([]string{"é", "\xff", "漢", "\xed\xa0\x80", "😀", "\xe6\xbc", "\xc0\x80"}[r.IntN(7)]), a[at:]...)...)
		}
		b := bytes.Clone(a[:r.IntN(len(a)+1)])
		if len(b) > 0 && r.IntN(2) == 0 {
			b[r.IntN(len(b))] ^= 128
		}
		if r.IntN(2) == 0 {
			b = b[len(b)/2:]
		}
		return a, b
	},
}

// The same functions on longer inputs, by the processor's own instructions and
// without them.
func TestStdLongAgainstGo(t *testing.T) {
	var ops []goOp
	for _, all := range opsOf {
		for _, op := range all {
			if args := longArgs[op.name]; args != nil {
				op.args = args
				ops = append(ops, op)
			}
		}
	}
	if len(ops) != len(longArgs) {
		t.Fatalf("%d operations of %d", len(ops), len(longArgs))
	}
	for name, extra := range map[string][]string{"fast": {"-O1"}, "plain": {"-O1", "-DBZ_SIMD_PLAIN"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			againstGo(t, buildMain(t, "../testdata/net/gostd", extra...), ops, 3000)
		})
	}
}
