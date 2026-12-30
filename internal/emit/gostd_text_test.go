package emit_test

import (
	"bytes"
	"encoding/ascii85"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

func init() {
	opsOf["strs"] = strOps
	opsOf["coding"] = codingOps
}

// words is text of several scripts, some of it not UTF-8.
func words(r *rand.Rand) []byte {
	x := some(r, 12, "a", "B", "ab", " ", "\t\n", "é", "ß", "Σ", "ς", "ǅ", "İ", "ſ", "K", "٣", "Ⅷ", "世", "😀", "\u00a0", "\u2028", "\xff", "\xe2\x82", "\xed\xa0\x80", "\x00")
	for range r.IntN(4) {
		x = utf8.AppendRune(x, rune(r.IntN([]int{0x250, 0x3000, 0x20000, 0x110000}[r.IntN(4)])))
	}
	return x
}

func two(f func(r *rand.Rand) []byte) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return f(r), f(r) }
}

func few(most int, parts ...string) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return some(r, most, parts...), some(r, 2, parts...) }
}

func yes(f func(a, b []byte) []byte) func(a, b []byte) ([]byte, bool) {
	return func(a, b []byte) ([]byte, bool) { return f(a, b), true }
}

func bit(x bool) byte {
	if x {
		return 1
	}
	return 0
}

func place(n int) string {
	if n < 0 {
		return "- "
	}
	return fmt.Sprint(n, " ")
}

var searched = few(40, "a", "b", "ab", "ba", "é", " ", "\r\n", "\xff")

var strOps = []goOp{
	{"upper", two(words), yes(func(a, _ []byte) []byte { return []byte(strings.Map(unicode.ToUpper, string(a))) })},
	{"lower", two(words), yes(func(a, _ []byte) []byte { return []byte(strings.Map(unicode.ToLower, string(a))) })},
	{"fold", func(r *rand.Rand) ([]byte, []byte) {
		a := words(r)
		b := slices.Clone(a)
		for i, c := range string(a) {
			if r.IntN(2) == 0 && c != utf8.RuneError && utf8.RuneLen(unicode.SimpleFold(c)) == utf8.RuneLen(c) {
				copy(b[i:], string(unicode.SimpleFold(c)))
			}
		}
		if r.IntN(4) == 0 {
			b = words(r)
		}
		return a, b
	}, yes(func(a, b []byte) []byte { return []byte{bit(bytes.EqualFold(a, b))} })},
	{"replace", searched, yes(func(a, b []byte) []byte { return bytes.Replace(a, b, []byte("<>"), 2) })},
	{"replace_all", searched, yes(func(a, b []byte) []byte { return bytes.ReplaceAll(a, b, nil) })},
	{"valid", two(words), yes(func(a, _ []byte) []byte { return bytes.ToValidUTF8(a, []byte("?")) })},
	{"quote", few(20, "a", "\"", "\\", "\n", "\x01", "\x7f", "\a\b\f\r\t\v", "'", "~"), yes(func(a, _ []byte) []byte { return strconv.AppendQuote(nil, string(a)) })},
	{"unquote", func(r *rand.Rand) ([]byte, []byte) {
		q := []string{"\"", "\"", "`"}[r.IntN(3)]
		return append(append([]byte(q), some(r, 6, "a", `\n`, `\"`, `\\`, `\x4a`, `\u00e9`, `\U0001f600`, `\101`, `\ud800`, `\400`, `\q`, "é", "\r", "\n")...), q...), nil
	}, func(a, _ []byte) ([]byte, bool) {
		s, err := strconv.Unquote(string(a))
		return []byte(s), err == nil
	}},
	{"utf16", two(words), yes(func(a, _ []byte) []byte { return []byte(string(utf16.Decode(utf16.Encode([]rune(string(a)))))) })},
	{"kinds", two(words), yes(wantKinds)},
	{"places", searched, yes(wantPlaces)},
	{"pieces", searched, yes(wantPieces)},
	{"numbers", func(r *rand.Rand) ([]byte, []byte) {
		b := byte([]int{0, 0, 2, 8, 10, 10, 16, 36, r.IntN(37)}[r.IntN(9)])
		n := r.Uint64() >> r.IntN(64)
		a := strconv.FormatUint(n, max(int(b), 2))
		if b == 0 {
			a = []string{"0x", "0X", "0b", "0o", "0", ""}[r.IntN(6)] + strconv.FormatUint(n, []int{8, 10, 16, 2}[r.IntN(4)])
		}
		if r.IntN(3) == 0 {
			a = []string{"-", "+"}[r.IntN(2)] + a
		}
		return damaged(r, []byte(a), "0189aAfzZ_-+x"), []byte{b}
	}, wantNumbers},
}

func wantKinds(a, _ []byte) []byte {
	var out []byte
	for i, w := 0, 0; i < len(a); i += w {
		var c rune
		c, w = utf8.DecodeRune(a[i:])
		for _, x := range []bool{
			unicode.IsLetter(c), unicode.IsUpper(c), unicode.IsLower(c), unicode.IsTitle(c), unicode.IsDigit(c), unicode.IsNumber(c),
			unicode.IsMark(c), unicode.IsPunct(c), unicode.IsSymbol(c), unicode.IsSpace(c), unicode.IsControl(c), unicode.IsPrint(c), unicode.IsGraphic(c),
			utf8.RuneLen(c) == w,
		} {
			out = append(out, '0'+bit(x))
		}
	}
	return out
}

func wantPlaces(a, b []byte) []byte {
	s := place(bytes.Index(a, b)) + place(bytes.LastIndex(a, b))
	any := -1 // by bytes, where Go's IndexAny is by characters
	for i, x := range a {
		if bytes.IndexByte(b, x) >= 0 {
			any = i
			break
		}
	}
	s += place(any)
	if len(b) > 0 {
		s += place(bytes.IndexByte(a, b[0])) + place(bytes.LastIndexByte(a, b[0]))
	}
	n := len(a) + 1
	if len(b) > 0 {
		n = bytes.Count(a, b)
	}
	runes := "Malformed"
	if utf8.Valid(a) {
		runes = fmt.Sprint(utf8.RuneCount(a))
	}
	return []byte(s + place(n) + fmt.Sprint(bytes.Compare(a, b)) + fmt.Sprint(bytes.HasPrefix(a, b)) + fmt.Sprint(bytes.HasSuffix(a, b)) +
		fmt.Sprint(utf8.Valid(a)) + fmt.Sprint(utf8.FullRune(a)) + runes)
}

func wantPieces(a, b []byte) []byte {
	in := func(x byte) bool { return bytes.IndexByte(b, x) >= 0 }
	from, to := 0, len(a)
	for from < to && in(a[from]) {
		from++
	}
	for to > from && in(a[to-1]) {
		to--
	}
	s := string(bytes.TrimSpace(a)) + "|" + string(a[from:to]) + "|"
	if x, y, ok := bytes.Cut(a, b); ok {
		s += string(x) + "~" + string(y)
	}
	for _, f := range bytes.Fields(a) {
		s += string(f) + "|"
	}
	if len(b) > 0 {
		for _, f := range bytes.Split(a, b[:1]) {
			s += string(f) + "|"
		}
	}
	return []byte(s)
}

func wantNumbers(a, b []byte) ([]byte, bool) {
	if b[0]%37 == 1 {
		return nil, false
	}
	why := func(err error) string {
		switch {
		case err == nil:
			return ""
		case errors.Is(err, strconv.ErrRange):
			// Go's stops before it sees that the rest is no number.
			if _, ok := new(big.Int).SetString(string(a), int(b[0]%37)); ok {
				return "Range"
			}
		}
		return "Syntax"
	}
	base := int(b[0] % 37)
	i, err := strconv.ParseInt(string(a), base, 64)
	if err != nil {
		i = 0
	}
	s := why(err) + strconv.FormatInt(i, max(base, 2))
	u, err := strconv.ParseUint(string(a), base, 64)
	if err != nil {
		u = 0
	}
	return []byte(s + why(err) + strconv.FormatUint(u, max(base, 2))), true
}

func noises(most int) func(r *rand.Rand) ([]byte, []byte) {
	return func(r *rand.Rand) ([]byte, []byte) { return noise(r, most), nil }
}

func b32(b []byte) *base32.Encoding {
	if string(b) == "h" {
		return base32.HexEncoding
	}
	return base32.StdEncoding
}

func b64(b []byte) *base64.Encoding {
	return map[string]*base64.Encoding{"u": base64.URLEncoding, "r": base64.RawStdEncoding, "v": base64.RawURLEncoding, "": base64.StdEncoding}[string(b)].Strict()
}

func alphabet(r *rand.Rand, names ...string) []byte { return []byte(names[r.IntN(len(names))]) }

var codingOps = []goOp{
	{"hex", noises(40), yes(func(a, _ []byte) []byte { return hex.AppendEncode(nil, a) })},
	{"unhex", func(r *rand.Rand) ([]byte, []byte) {
		return damaged(r, hex.AppendEncode(nil, noise(r, 20)), "0fFgG"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		x, err := hex.AppendDecode(nil, a)
		return x, err == nil
	}},
	{"dump", noises(70), yes(func(a, _ []byte) []byte { return []byte(hex.Dump(a)) })},
	{"base32", func(r *rand.Rand) ([]byte, []byte) { return noise(r, 40), alphabet(r, "", "h") }, yes(func(a, b []byte) []byte { return b32(b).AppendEncode(nil, a) })},
	{"unbase32", func(r *rand.Rand) ([]byte, []byte) {
		b := alphabet(r, "", "h")
		return damaged(r, b32(b).AppendEncode(nil, noise(r, 20)), "A2=1\n"), b
	}, func(a, b []byte) ([]byte, bool) {
		// Go's takes text after the padding, or padding of the wrong length.
		x, err := b32(b).AppendDecode(nil, a)
		return x, err == nil && b32(b).EncodedLen(len(x)) == len(a)-bytes.Count(a, []byte("\n"))
	}},
	{"base64", func(r *rand.Rand) ([]byte, []byte) { return noise(r, 40), alphabet(r, "", "u", "r", "v") }, yes(func(a, b []byte) []byte { return b64(b).AppendEncode(nil, a) })},
	{"unbase64", func(r *rand.Rand) ([]byte, []byte) {
		b := alphabet(r, "", "u", "r", "v")
		return damaged(r, b64(b).AppendEncode(nil, noise(r, 20)), "A2=+-_/"), b
	}, func(a, b []byte) ([]byte, bool) {
		x, err := b64(b).AppendDecode(nil, a)
		return x, err == nil
	}},
	{"ascii85", func(r *rand.Rand) ([]byte, []byte) { return append(noise(r, 20), make([]byte, r.IntN(9))...), nil }, yes(func(a, _ []byte) []byte {
		out := make([]byte, ascii85.MaxEncodedLen(len(a)))
		return out[:ascii85.Encode(out, a)]
	})},
	{"unascii85", func(r *rand.Rand) ([]byte, []byte) {
		x := append(noise(r, 20), make([]byte, r.IntN(9))...)
		out := make([]byte, ascii85.MaxEncodedLen(len(x)))
		return damaged(r, out[:ascii85.Encode(out, x)], "!uvz \n"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		out := make([]byte, 4*len(a)+4)
		n, _, err := ascii85.Decode(out, a, true)
		return out[:n], err == nil
	}},
	{"varints", func(r *rand.Rand) ([]byte, []byte) {
		var x []byte
		for range r.IntN(4) {
			x = binary.AppendUvarint(x, r.Uint64()>>r.IntN(64))
		}
		return damaged(r, x, "\x00\x01\x02\x80\xff"), nil
	}, func(a, _ []byte) ([]byte, bool) {
		var out []byte
		for len(a) > 0 {
			u, n := binary.Uvarint(a)
			if n <= 0 {
				return nil, false
			}
			i, _ := binary.Varint(a)
			a = a[n:]
			out = fmt.Append(binary.AppendVarint(binary.AppendUvarint(out, u), i), u)
			out = fmt.Append(out, i)
		}
		return out, true
	}},
	{"csv", few(14, "a", "b c", ",", ",", "\"", "\"\"", "\"x\"", "\n", "\r\n", "\r", "é"), func(a, _ []byte) ([]byte, bool) {
		var out []byte
		r := csv.NewReader(bytes.NewReader(a))
		r.FieldsPerRecord = -1
		for {
			fields, err := r.Read()
			if err == io.EOF {
				return out, true
			}
			if err != nil {
				return nil, false
			}
			for i, f := range fields {
				out = append(append(out, f...), 1+bit(i == len(fields)-1))
			}
		}
	}},
	{"uncsv", few(4, "a", " ", ",", "\"", "\n", "\r", "\\.", "é", "\u00a0"), yes(func(a, _ []byte) []byte {
		var out bytes.Buffer
		w := csv.NewWriter(&out)
		_ = w.Write([]string{string(a), ""}) // alone, an empty one is quoted
		w.Flush()
		return bytes.TrimSuffix(out.Bytes(), []byte(",\n"))
	})},
	{"pem", func(r *rand.Rand) ([]byte, []byte) { return noise(r, 150), some(r, 3, "A ", "KEY") }, yes(func(a, b []byte) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: string(b), Bytes: a})
	})},
	{"unpem", func(r *rand.Rand) ([]byte, []byte) {
		var out []byte
		for range r.IntN(3) {
			heads := map[string]string{}
			if r.IntN(3) == 0 {
				heads["Proc-Type"] = "4,ENCRYPTED"
			}
			out = append(out, some(r, 2, "text\n", "\n", "-----BEGIN \n")...)
			out = append(out, pem.EncodeToMemory(&pem.Block{Type: "KEY", Headers: heads, Bytes: noise(r, 80)})...)
		}
		return damaged(r, out, "A-\n ="), nil
	}, func(a, _ []byte) ([]byte, bool) {
		var out []byte
		for {
			b, rest := pem.Decode(a)
			if b == nil {
				return out, true
			}
			out, a = append(append(out, b.Bytes...), b.Type...), rest
		}
	}},
}
