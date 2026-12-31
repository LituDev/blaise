package emit_test

import (
	"bytes"
	"crypto/mldsa"
	"crypto/mlkem"
	"encoding/binary"
	"math/bits"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

func init() {
	if !newOpenSSL() {
		vaultOps = slices.DeleteFunc(vaultOps, func(op goOp) bool { return strings.HasPrefix(op.name, "kem") || strings.HasPrefix(op.name, "dsa") })
	}
	opsOf["vaults"] = vaultOps
	readsOf["dsasign"] = func(got, a, b []byte) string {
		p := unpart(a)
		key := must(mldsa.NewPrivateKey(levelOf(b), p[0]))
		if err := mldsa.Verify(key.PublicKey(), p[1], got, &mldsa.Options{Context: string(p[2])}); err != nil {
			return err.Error()
		}
		return ""
	}
}

func levelOf(b []byte) mldsa.Parameters {
	switch string(b) {
	case "44":
		return mldsa.MLDSA44()
	case "65":
		return mldsa.MLDSA65()
	}
	return mldsa.MLDSA87()
}

func randomBytes(r *rand.Rand, n int) []byte {
	xs := make([]byte, n)
	for i := range xs {
		xs[i] = byte(r.Uint32())
	}
	return xs
}

func anyLevel(r *rand.Rand) []byte { return []byte([]string{"44", "65", "87"}[r.IntN(3)]) }

// siphash is SipHash-2-4 as its paper has it.
func siphash(a, _ []byte) ([]byte, bool) {
	k, l, xs := binary.LittleEndian.Uint64(a), binary.LittleEndian.Uint64(a[8:]), a[16:]
	v := [4]uint64{k ^ 0x736f6d6570736575, l ^ 0x646f72616e646f6d, k ^ 0x6c7967656e657261, l ^ 0x7465646279746573}
	turn := func(n int) {
		for range n {
			v[0], v[2] = v[0]+v[1], v[2]+v[3]
			v[1], v[3] = bits.RotateLeft64(v[1], 13)^v[0], bits.RotateLeft64(v[3], 16)^v[2]
			v[0] = bits.RotateLeft64(v[0], 32)
			v[2], v[0] = v[2]+v[1], v[0]+v[3]
			v[1], v[3] = bits.RotateLeft64(v[1], 17)^v[2], bits.RotateLeft64(v[3], 21)^v[0]
			v[2] = bits.RotateLeft64(v[2], 32)
		}
	}
	whole := append(bytes.Clone(xs), make([]byte, 7-len(xs)%8)...)
	whole = append(whole, byte(len(xs)))
	for ; len(whole) > 0; whole = whole[8:] {
		m := binary.LittleEndian.Uint64(whole)
		v[3] ^= m
		turn(2)
		v[0] ^= m
	}
	v[2] ^= 0xff
	turn(4)
	return strconv.AppendUint(nil, v[0]^v[1]^v[2]^v[3], 10), true
}

func goodSignature(a, _ []byte) ([]byte, bool) {
	p := unpart(a)
	for _, level := range []mldsa.Parameters{mldsa.MLDSA44(), mldsa.MLDSA65(), mldsa.MLDSA87()} {
		if k, err := mldsa.NewPublicKey(level, p[0]); err == nil {
			return []byte("good"), mldsa.Verify(k, p[1], p[3], &mldsa.Options{Context: string(p[2])}) == nil
		}
	}
	return nil, false
}

func signedOrNearly(r *rand.Rand) (a, b []byte) {
	key := must(mldsa.NewPrivateKey(levelOf(anyLevel(r)), randomBytes(r, 32)))
	p := [][]byte{key.PublicKey().Bytes(), randomBytes(r, r.IntN(200)), randomBytes(r, r.IntN(3)*100), nil}
	p[3] = must(key.Sign(nil, p[1], &mldsa.Options{Context: string(p[2])}))
	if i := r.IntN(8); i < 4 && len(p[i]) > 0 {
		p[i][r.IntN(len(p[i]))] ^= 1 << r.IntN(8)
	} else if i == 4 {
		p[r.IntN(4)] = randomBytes(r, r.IntN(100))
	}
	return parts(p...), nil
}

var vaultOps = []goOp{
	{"kemkey", func(r *rand.Rand) (a, b []byte) {
		return randomBytes(r, 64), []byte([]string{"768", "1024"}[r.IntN(2)])
	}, func(a, b []byte) ([]byte, bool) {
		if string(b) == "768" {
			return must(mlkem.NewDecapsulationKey768(a)).EncapsulationKey().Bytes(), true
		}
		return must(mlkem.NewDecapsulationKey1024(a)).EncapsulationKey().Bytes(), true
	}},
	{"kemopen", func(r *rand.Rand) (a, b []byte) {
		seed := randomBytes(r, 64)
		var sent []byte
		if r.IntN(2) == 0 {
			_, sent = must(mlkem.NewDecapsulationKey768(seed)).EncapsulationKey().Encapsulate()
		} else {
			_, sent = must(mlkem.NewDecapsulationKey1024(seed)).EncapsulationKey().Encapsulate()
		}
		switch r.IntN(4) {
		case 0:
			sent[r.IntN(len(sent))] ^= 4
		case 1:
			sent = sent[:len(sent)-r.IntN(2)]
		}
		return append(seed, sent...), nil
	}, func(a, _ []byte) ([]byte, bool) {
		var got []byte
		var err error
		if len(a)-64 == mlkem.CiphertextSize768 {
			got, err = must(mlkem.NewDecapsulationKey768(a[:64])).Decapsulate(a[64:])
		} else {
			got, err = must(mlkem.NewDecapsulationKey1024(a[:64])).Decapsulate(a[64:])
		}
		return got, err == nil
	}},
	{"dsakey", func(r *rand.Rand) (a, b []byte) { return randomBytes(r, 32), anyLevel(r) },
		func(a, b []byte) ([]byte, bool) {
			return must(mldsa.NewPrivateKey(levelOf(b), a)).PublicKey().Bytes(), true
		}},
	{"dsasign", func(r *rand.Rand) (a, b []byte) {
		return parts(randomBytes(r, 32), randomBytes(r, r.IntN(300)), randomBytes(r, r.IntN(256))), anyLevel(r)
	}, nil},
	{"dsaverify", signedOrNearly, goodSignature},
	{"sip", func(r *rand.Rand) (a, b []byte) { return randomBytes(r, 16+r.IntN(70)), nil }, siphash},
}
