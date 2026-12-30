package emit_test

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/binary"
	"hash"
	"hash/adler32"
	"hash/crc32"
	"hash/crc64"
	"hash/fnv"
	"math/rand/v2"
)

func init() { opsOf["hashes"] = hashOps }

func hashed(h func() hash.Hash) func(a, _ []byte) ([]byte, bool) {
	return yes(func(a, _ []byte) []byte {
		x := h()
		x.Write(a)
		return x.Sum(nil)
	})
}

func mac(h func() hash.Hash, key, x, out []byte) []byte {
	m := hmac.New(h, key)
	m.Write(x)
	return m.Sum(out)
}

func pairs(m, n int) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return noise(r, m), noise(r, n) }
}

var hashOps = []goOp{
	{"sha1", noises(300), hashed(sha1.New)},
	{"md5", noises(300), hashed(md5.New)},
	{"sha256", noises(300), hashed(sha256.New)},
	{"sha512", noises(500), hashed(sha512.New)},
	{"sha384", noises(500), hashed(sha512.New384)},
	{"sha3", noises(500), yes(func(a, _ []byte) []byte {
		x, y := sha3.Sum256(a), sha3.Sum512(a)
		return append(x[:], y[:]...)
	})},
	{"shake", noises(500), yes(func(a, _ []byte) []byte { return append(sha3.SumSHAKE128(a, 400), sha3.SumSHAKE256(a, 400)...) })},
	{"hmac", pairs(200, 200), yes(func(a, b []byte) []byte {
		return mac(sha512.New, b, a, mac(sha256.New, b, a, mac(sha1.New, b, a, nil)))
	})},
	{"keys", pairs(80, 80), yes(func(a, b []byte) []byte {
		x, _ := pbkdf2.Key(sha256.New, string(a), b, 3, 100)
		y, _ := hkdf.Key(sha256.New, a, b, "for tests", 100)
		return append(x, y...)
	})},
	{"sums", noises(300), yes(func(a, _ []byte) []byte {
		out := binary.BigEndian.AppendUint64(nil, crc64.Checksum(a, crc64.MakeTable(crc64.ISO)))
		out = binary.BigEndian.AppendUint64(out, crc64.Checksum(a, crc64.MakeTable(crc64.ECMA)))
		h, l := fnv.New64a(), fnv.New32a()
		h.Write(a)
		l.Write(a)
		out = l.Sum(h.Sum(out))
		out = binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(a))
		return binary.BigEndian.AppendUint32(out, adler32.Checksum(a))
	})},
	{"cut", pairs(300, 300), yes(func(a, b []byte) []byte {
		all := append(a[:len(a):len(a)], b...)
		x, y, z := sha1.Sum(all), md5.Sum(all), sha512.Sum512(all)
		return append(append(x[:], y[:]...), z[:]...)
	})},
}
