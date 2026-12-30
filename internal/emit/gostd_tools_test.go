package emit_test

import (
	"bytes"
	"encoding/asn1"
	"fmt"
	"index/suffixarray"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"text/scanner"
	"text/tabwriter"
)

func init() { opsOf["tools"] = toolOps }

func wantTokens(a, _ []byte) ([]byte, bool) {
	if len(a) == 0 {
		return []byte("End1 1 "), true
	}
	var s scanner.Scanner
	s.Init(bytes.NewReader(a))
	s.Mode = scanner.GoTokens &^ scanner.SkipComments
	s.Error = func(*scanner.Scanner, string) {}
	var out []byte
	for {
		tok := s.Scan()
		kind := strings.TrimPrefix(scanner.TokenString(tok), "\"")
		if tok >= 0 {
			kind = "Mark"
		} else if tok == scanner.EOF {
			kind = "End"
		}
		out = fmt.Appendf(out, "%s%d %d ", kind, s.Line, s.Column)
		if s.ErrorCount > 0 {
			return append(out, '!'), true
		}
		out = append(out, s.TokenText()...)
		if tok == scanner.EOF {
			return out, true
		}
	}
}

func wantDER(a, _ []byte) ([]byte, bool) {
	var out []byte
	for len(a) > 0 {
		var e asn1.RawValue
		rest, err := asn1.Unmarshal(a, &e)
		if err != nil {
			return nil, false
		}
		out = fmt.Appendf(out, "%s%d%c", []string{"Universal", "Application", "Context", "Private"}[e.Class], e.Tag, "|+"[map[bool]int{true: 1}[e.IsCompound]])
		switch {
		case e.Class == 0 && e.Tag == asn1.TagInteger && !e.IsCompound:
			var n int64
			if _, err := asn1.Unmarshal(e.FullBytes, &n); err != nil {
				return nil, false
			}
			out = strconv.AppendInt(out, n, 10)
		case e.Class == 0 && e.Tag == asn1.TagOID && !e.IsCompound:
			var id asn1.ObjectIdentifier
			if _, err := asn1.Unmarshal(e.FullBytes, &id); err != nil {
				return nil, false
			}
			out = append(out, id.String()...)
		default:
			out = append(out, e.Bytes...)
		}
		out, a = append(out, '\n'), rest
	}
	return out, true
}

func goDER(r *rand.Rand) []byte {
	var out []byte
	for range 1 + r.IntN(4) {
		var v any
		switch r.IntN(4) {
		case 0:
			v = r.Int64() >> r.IntN(64) * int64(1-2*r.IntN(2))
		case 1:
			v = asn1.ObjectIdentifier{r.IntN(3), r.IntN(40), r.IntN(1 << 30), r.IntN(200)}
		case 2:
			v = noise(r, 300)
		default:
			v = asn1.RawValue{Class: r.IntN(4), Tag: 32 + r.IntN(1<<20), IsCompound: r.IntN(2) == 0, Bytes: noise(r, 5)}
		}
		b, err := asn1.Marshal(v)
		if err != nil {
			panic(err)
		}
		out = append(out, b...)
	}
	return out
}

var toolOps = []goOp{
	{"tabs", func(r *rand.Rand) ([]byte, []byte) {
		return append(some(r, 25, "a", "word", "é", "\t", "\t", "\n", " "), '\n'), []byte{byte(r.IntN(8)), byte(r.IntN(4)), byte(r.IntN(3)), byte(r.IntN(2))}
	}, func(a, b []byte) ([]byte, bool) {
		var out bytes.Buffer
		flags, fill := uint(0), byte(' ')
		switch b[2] {
		case 1:
			fill = '\t'
		case 2:
			flags |= tabwriter.AlignRight
		}
		if b[3] == 1 {
			flags |= tabwriter.Debug
		}
		w := tabwriter.NewWriter(&out, int(b[0]), 8, int(b[1]), fill, flags)
		_, _ = w.Write(a)
		err := w.Flush()
		return out.Bytes(), err == nil
	}},
	{"scan", one(func(r *rand.Rand) []byte {
		if r.IntN(3) == 0 {
			return some(r, 6, "0x", "0b", "0o", "0", "1", "9", "_", ".", "e", "E+", "p", "-", "f", " ")
		}
		// Go reads one character ahead, so a wrong one counts for the token
		// before it.
		return some(r, 10, "abc", "é", "_x1", " ", "\n", "\t", "12", "3.5", ".5", "0x1F", "1e9", "\"a\\n\"", "'x'", "'\\''", "`r\n`", "// c\n", "/* d\n */", "+", "/", "\"", "\\", "'ab'", "\"\\u12\"", "\"\\101\"")
	}), wantTokens},
	{"suffixes", func(r *rand.Rand) ([]byte, []byte) {
		return some(r, 200, "a", "b", "ab", "\x00", "\xff"), some(r, 4, "a", "b", "\x00", "c")
	}, func(a, b []byte) ([]byte, bool) {
		var out []byte
		if len(b) == 0 {
			b = nil
		}
		// The order is that of the ends themselves.
		var at []int
		for i := range a {
			if bytes.HasPrefix(a[i:], b) {
				at = append(at, i)
			}
		}
		if n := len(suffixarray.New(a).Lookup(b, -1)); len(b) > 0 && n != len(at) {
			panic("Go finds others")
		}
		sortEnds(a, at)
		for _, i := range at {
			out = fmt.Appendf(out, "%d ", i)
		}
		return out, true
	}},
	{"der", one(goDER), wantDER},
	{"der?", one(func(r *rand.Rand) []byte { return damaged(r, goDER(r), "\x00\x80\xff\x02") }), wantDER},
	{"derint", one(func(r *rand.Rand) []byte { return strconv.AppendInt(nil, int64(r.Uint64())>>r.IntN(64), 10) }), func(a, _ []byte) ([]byte, bool) {
		n, _ := strconv.ParseInt(string(a), 10, 64)
		out, err := asn1.Marshal(n)
		return out, err == nil
	}},
	{"derid", one(func(r *rand.Rand) []byte {
		return fmt.Appendf(nil, "%d.%d%s", r.IntN(4), r.IntN(60), some(r, 3, ".1", ".840", ".113549", ".0"))
	}), func(a, _ []byte) ([]byte, bool) {
		var id asn1.ObjectIdentifier
		for s := range strings.SplitSeq(string(a), ".") {
			n, _ := strconv.Atoi(s)
			id = append(id, n)
		}
		out, err := asn1.Marshal(id)
		return out, err == nil
	}},
}

func sortEnds(a []byte, at []int) {
	slices.SortFunc(at, func(i, j int) int { return bytes.Compare(a[i:], a[j:]) })
}
