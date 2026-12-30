package emit_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"fmt"
	"math"
	"math/bits"
	"math/rand/v2"
	"net/http"
	"net/netip"
	"regexp"
	"time"
)

// moments is what Go takes but for an hour of one digit and a zone of -22:60.
var moments = regexp.MustCompile(`T\d\d:.*(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

func init() { opsOf["things"] = thingOps }

func testGCM() cipher.AEAD {
	block, _ := aes.NewCipher([]byte("0123456789abcdef"))
	g, _ := cipher.NewGCM(block)
	return g
}

var gcmNonce = bytes.Repeat([]byte{7}, 12)

func anyIP(r *rand.Rand) string {
	var b [16]byte
	for i := range b {
		if r.IntN(3) > 0 {
			b[i] = byte(r.Uint32())
		}
	}
	if r.IntN(3) == 0 {
		for i := range 16 {
			b[i] = 0
		}
		copy(b[r.IntN(8)*2:], []byte{1, 2})
	}
	switch r.IntN(4) {
	case 0:
		return netip.AddrFrom4([4]byte(b[:4])).String()
	case 1:
		return "::ffff:" + netip.AddrFrom4([4]byte(b[:4])).String()
	case 2:
		return []string{"127.0.0.1", "10.1.2.3", "172.16.9.9", "192.168.1.1", "::1", "::", "fd00::1", "ff02::1", "224.0.0.1", "1:2:3:4:5:6:7::", "::2:3:4:5:6:7:8", "1::8"}[r.IntN(12)]
	}
	return netip.AddrFrom16(b).String()
}

var thingOps = []goOp{
	{name: "aes"},
	{"gcm", pairs(100, 40), yes(func(a, b []byte) []byte { return testGCM().Seal(nil, gcmNonce, a, b) })},
	{"ungcm", func(r *rand.Rand) ([]byte, []byte) {
		a, b := noise(r, 60), noise(r, 20)
		return damaged(r, testGCM().Seal(nil, gcmNonce, a, b), "\x00a"), b
	}, func(a, b []byte) ([]byte, bool) {
		x, err := testGCM().Open(nil, gcmNonce, a, b)
		return x, err == nil
	}},
	{"ip", func(r *rand.Rand) ([]byte, []byte) { return damaged(r, []byte(anyIP(r)), ":.0123456789abcdefg"), nil }, func(a, _ []byte) ([]byte, bool) {
		x, err := netip.ParseAddr(string(a))
		if err != nil {
			return nil, false
		}
		// Go says these of the version 4 address inside ::ffff:1.2.3.4 too.
		six := x.Is4In6()
		return fmt.Appendf(nil, "%v%v%v%v", x, x.IsPrivate() && !six, x.IsLoopback() && !six, x.IsMulticast() && !six), true
	}},
	{"range", func(r *rand.Rand) ([]byte, []byte) {
		x := netip.MustParseAddr(anyIP(r))
		y := x.As16()
		if i := r.IntN(17); i < 16 {
			y[i] ^= 1 << r.IntN(8)
		}
		z := netip.AddrFrom16(y)
		if x.Is4() {
			z = z.Unmap()
		}
		return damaged(r, fmt.Appendf(nil, "%v/%d", x, r.IntN(x.BitLen()+1)), "/0123456789:."), []byte(z.String())
	}, func(a, b []byte) ([]byte, bool) {
		p, err := netip.ParsePrefix(string(a))
		if err != nil {
			return nil, false
		}
		return fmt.Append(nil, p.Contains(netip.MustParseAddr(string(b)))), true
	}},
	{"moment", func(r *rand.Rand) ([]byte, []byte) {
		t := time.UnixMilli(r.Int64N(253402300799999))
		zone := time.FixedZone("", (r.IntN(2800)-1400)*60)
		f := []string{time.RFC3339, time.RFC3339Nano, "2006-01-02T15:04:05.000Z07:00"}[r.IntN(3)]
		return damaged(r, []byte(t.In(zone).Format(f)), "0123456789-:.TZ"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		t, err := time.Parse(time.RFC3339, string(a))
		if err != nil || !moments.Match(a) || t.Year() < 1970 || t.UTC().Year() < 1970 || t.UTC().Year() > 9999 || string(a[0:4]) < "1970" {
			return nil, false
		}
		t = t.UTC()
		return fmt.Appendf(nil, "%s%s%dtrue", t.Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z"), t.Format(http.TimeFormat), t.YearDay()), true
	}},
	{"length", func(r *rand.Rand) ([]byte, []byte) {
		return damaged(r, []byte(time.Duration(r.Int64()>>r.IntN(63)*int64(1-2*r.IntN(2))).String()), "0123456789.hmsnu-"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		d, err := time.ParseDuration(string(a))
		return fmt.Appendf(nil, "%d%s", int64(d), d), err == nil
	}},
	{"floats", func(r *rand.Rand) ([]byte, []byte) {
		one := func() uint64 {
			switch r.IntN(3) {
			case 0:
				return r.Uint64()
			case 1:
				return math.Float64bits(float64(r.IntN(41)-20) / 2)
			}
			return math.Float64bits([]float64{0, math.Copysign(0, -1), math.Inf(1), math.Inf(-1), 5e-324, 2.2e-308, 0.49999999999999994, 4503599627370497.5}[r.IntN(8)])
		}
		return binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint64(nil, one()), one()), nil
	}, yes(wantFloats)},
}

func init() {
	thingOps[0].args = func(r *rand.Rand) ([]byte, []byte) {
		key := make([]byte, []int{16, 24, 32}[r.IntN(3)])
		for i := range key {
			key[i] = byte(r.Uint32())
		}
		return noise(r, 100), key
	}
	thingOps[0].want = yes(func(a, b []byte) []byte {
		block, _ := aes.NewCipher(b)
		text := make([]byte, len(a))
		cipher.NewCTR(block, bytes.Repeat([]byte{255}, 16)).XORKeyStream(text, a)
		out := bytes.Clone(text)
		text = text[:len(text)/16*16]
		coded := make([]byte, len(text))
		cipher.NewCBCEncrypter(block, bytes.Repeat([]byte{9}, 16)).CryptBlocks(coded, text)
		return append(append(out, coded...), text...)
	})
}

func wantFloats(a, _ []byte) []byte {
	n, m := binary.BigEndian.Uint64(a), binary.BigEndian.Uint64(a[8:])
	x, y := math.Float64frombits(n), math.Float64frombits(m)
	frac, exp := math.Frexp(x)
	if math.IsInf(x, 0) || math.IsNaN(x) {
		exp = 0
	}
	var out []byte
	for _, z := range []float64{math.Trunc(x), math.Round(x), math.RoundToEven(x), math.Copysign(x, y), math.FMA(x, y, x), math.Remainder(x, y), frac, math.Ldexp(x, 5)} {
		if !math.IsNaN(z) {
			out = binary.BigEndian.AppendUint64(out, math.Float64bits(z))
		}
	}
	high, _ := bits.Mul64(n, m)
	return fmt.Appendf(out, "%d%d%d%d%d%v%v", exp, high, bits.ReverseBytes64(n), bits.Len64(n>>(m&63)), bits.RotateLeft64(n, int(m&63)), math.Signbit(x), math.IsInf(x, 0))
}
