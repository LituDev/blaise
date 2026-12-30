package emit_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

// AES in counter mode and GCM give what Go's give, by the processor's
// instructions and without them.
func TestStdSeals(t *testing.T) {
	h := sha256.New()
	var plain []byte
	for i := range 700 {
		raw := bytes.Repeat([]byte{3}, 32)
		raw[i%32] = byte(i)
		b := must(aes.NewCipher(raw[:16+8*(i%3)]))
		nonce := bytes.Repeat([]byte{9}, 12)
		nonce[i%12] = byte(i)
		h.Write(must(cipher.NewGCM(b)).Seal(nil, nonce, plain, raw[:i%33]))
		counter := bytes.Repeat([]byte{255}, 16)
		counter[15] = 250
		out := make([]byte, len(plain))
		cipher.NewCTR(b, counter).XORKeyStream(out, plain)
		h.Write(out)
		h.Write(after(counter, (len(plain)+15)/16))
		plain = append(plain, byte(i*7))
	}
	want := fmt.Sprintf("%x", h.Sum(nil))
	for _, extra := range [][]string{nil, {"-DBZ_SIMD_PLAIN"}} {
		b, err := exec.Command(buildMain(t, "../testdata/net/seals", extra...)).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", extra, err, b)
		}
		if got := strings.TrimSpace(string(b)); got != want {
			t.Errorf("%v: %s, Go has %s", extra, got, want)
		}
	}
}

// after is a counter n blocks on.
func after(counter []byte, n int) []byte {
	out := bytes.Clone(counter)
	for range n {
		for i := len(out) - 1; i >= 0; i-- {
			out[i]++
			if out[i] != 0 {
				break
			}
		}
	}
	return out
}
