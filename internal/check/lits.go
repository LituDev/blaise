package check

import (
	"math/big"
	"strconv"
	"strings"
)

// ParseInt parses a decimal, 0x hexadecimal or 0b binary literal with
// optional _ separators.
func ParseInt(text string) (*big.Int, bool) {
	s := strings.ReplaceAll(text, "_", "")
	base := 10
	switch {
	case strings.HasPrefix(s, "0x"), strings.HasPrefix(s, "0X"):
		base, s = 16, s[2:]
	case strings.HasPrefix(s, "0b"), strings.HasPrefix(s, "0B"):
		base, s = 2, s[2:]
	}
	return new(big.Int).SetString(s, base)
}

// DecodeText returns the bytes a text literal denotes. The lexer has
// already validated its escapes.
func DecodeText(lit string) string {
	if len(lit) >= 2 && lit[0] == '"' && lit[len(lit)-1] == '"' {
		lit = lit[1 : len(lit)-1]
	}
	var b strings.Builder
	for i := 0; i < len(lit); i++ {
		ch := lit[i]
		if ch != '\\' || i+1 >= len(lit) {
			b.WriteByte(ch)
			continue
		}
		i++
		switch lit[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case '\\':
			b.WriteByte('\\')
		case '"':
			b.WriteByte('"')
		case 'u':
			end := strings.IndexByte(lit[i:], '}')
			if end < 0 || i+1 >= len(lit) || lit[i+1] != '{' {
				b.WriteByte('u')
				continue
			}
			n, err := strconv.ParseUint(lit[i+2:i+end], 16, 32)
			if err == nil {
				b.WriteRune(rune(n))
			}
			i += end
		default:
			b.WriteByte(lit[i])
		}
	}
	return b.String()
}
