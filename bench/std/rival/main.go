// The jobs of bench/std/src/main.blz with Go's standard library.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"slices"
	"time"
	"unicode/utf8"
)

const size = 1 << 20

func must[T any](x T, err error) T {
	if err != nil {
		panic(err)
	}
	return x
}

func check(yes bool) {
	if !yes {
		panic("wrong")
	}
}

func text() []byte {
	words := []string{"the ", "of ", "and ", "water ", "café ", "running ", "in ", "to ", "machine ", "light\n", "a ", "is ", "people ", "through ", "was ", "history, "}
	x := uint64(88172645463325252)
	var out []byte
	for len(out)+16 <= size {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out = append(out, words[x>>60]...)
	}
	for len(out) < size {
		out = append(out, '.')
	}
	return out
}

func main() {
	xs := text()
	other := bytes.Clone(xs)
	block := must(aes.NewCipher(bytes.Repeat([]byte{7}, 32)))
	gcm := must(cipher.NewGCM(block))
	nonce := make([]byte, 12)
	sealed := gcm.Seal(nil, nonce, xs, nil)
	in64 := []byte(base64.StdEncoding.EncodeToString(xs))
	inHex := []byte(hex.EncodeToString(xs))
	var packed bytes.Buffer
	w := gzip.NewWriter(&packed)
	must(w.Write(xs))
	check(w.Close() == nil)
	doc := []byte("[")
	for len(doc)+100 < size {
		doc = append(doc, "{\"id\": 12345, \"name\": \"some name\", \"tags\": [\"a\", \"b\"], \"ok\": true, \"x\": -1.25e3},\n"...)
	}
	for len(doc)+2 < size {
		doc = append(doc, ' ')
	}
	doc = append(doc, "1]"...)
	numbers := make([]int64, 131072)
	// Each makes room for what it gives, as the ones in Blaise do.
	jobs := []struct {
		name string
		do   func()
	}{
		{"Sha256", func() { sha256.Sum256(xs) }},
		{"Sha512", func() { sha512.Sum512(xs) }},
		{"Sha1", func() { sha1.Sum(xs) }},
		{"Md5", func() { md5.Sum(xs) }},
		{"Sha3", func() { sha3.Sum256(xs) }},
		{"Crc32", func() { crc32.ChecksumIEEE(xs) }},
		{"AesGcmSeal", func() { gcm.Seal(nil, nonce, xs, nil) }},
		{"AesGcmOpen", func() { must(gcm.Open(nil, nonce, sealed, nil)) }},
		{"AesCbc", func() {
			out := bytes.Clone(xs)
			cipher.NewCBCEncrypter(block, make([]byte, 16)).CryptBlocks(out, out)
		}},
		{"Base64Encode", func() { base64.StdEncoding.AppendEncode(nil, xs) }},
		{"Base64Decode", func() { must(base64.StdEncoding.AppendDecode(nil, in64)) }},
		{"HexEncode", func() { hex.AppendEncode(nil, xs) }},
		{"HexDecode", func() { must(hex.AppendDecode(nil, inHex)) }},
		{"Gzip", func() {
			var b bytes.Buffer
			w := gzip.NewWriter(&b)
			must(w.Write(xs))
			check(w.Close() == nil)
		}},
		{"Gunzip", func() { must(io.ReadAll(must(gzip.NewReader(bytes.NewReader(packed.Bytes()))))) }},
		{"Json", func() { check(json.Valid(doc)) }},
		{"Utf8Valid", func() { check(utf8.Valid(xs)) }},
		{"RuneCount", func() { check(utf8.RuneCount(xs) > 0) }},
		{"IndexByte", func() { check(bytes.IndexByte(xs, 0) < 0) }},
		{"Index", func() { check(!bytes.Contains(xs, []byte("through the water of machines"))) }},
		{"Count", func() { check(bytes.Count(xs, []byte("and")) > 0) }},
		{"Compare", func() { check(bytes.Compare(xs, other) == 0) }}, //nolint:staticcheck // it is what is timed
		{"Sort", func() {
			x := uint64(88172645463325252)
			for i := range numbers {
				x ^= x << 13
				x ^= x >> 7
				x ^= x << 17
				numbers[i] = int64(x >> 2)
			}
			slices.Sort(numbers)
		}},
	}
	for _, j := range jobs {
		best := 0.0
		for range 5 {
			start, n := time.Now(), 0
			for time.Since(start) < 60*time.Millisecond {
				j.do()
				n++
			}
			best = max(best, float64(n)*size/1e6/time.Since(start).Seconds())
		}
		fmt.Printf("%s %.0f\n", j.name, best)
	}
}
