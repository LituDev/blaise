package lexer

import (
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
)

// An integer literal reaches at most 2^127-1, in every base: past it the
// emitted C++ could only hold it wrapped, as the fuzzer found.
func TestIntegerWidth(t *testing.T) {
	cases := []struct {
		src string
		bad bool
	}{
		{"170141183460469231731687303715884105727", false}, // 2^127-1
		{"170_141_183_460_469_231_731_687_303_715_884_105_727", false},
		{"0x7fffffffffffffffffffffffffffffff", false},
		{"18446744073709551616", false},                   // 2^64
		{"170141183460469231731687303715884105728", true}, // 2^127
		{"340282366920938463463374607431768211456", true}, // 2^128
		{"0x80000000000000000000000000000000", true},
		{"0b1" + strings.Repeat("0", 127), true}, // 2^127
		{"0b1" + strings.Repeat("0", 126), false},
		{"1e40", true}, // malformed, as before
		{"99999999999999999999999999999999999999999.5", false}, // a float is not bounded here
	}
	for _, c := range cases {
		var d diag.List
		Lex("t.blz", c.src+"\n", &d)
		if got := d.Len() > 0; got != c.bad {
			t.Errorf("%s: error %v, want %v (%v)", c.src, got, c.bad, d.Items)
		}
	}
}
