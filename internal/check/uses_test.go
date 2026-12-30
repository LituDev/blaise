package check

import (
	"fmt"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

func usesOf(t *testing.T, dir, symbol string) []string {
	t.Helper()
	var diags diag.List
	p := project.Load(dir, &diags)
	prog := CheckWith(p, nil, &diags, Options{})
	want := map[any]bool{}
	for _, k := range prog.Lookup(symbol) {
		want[k] = true
	}
	var out []string
	for _, u := range prog.Uses() {
		if want[u.Key] {
			out = append(out, fmt.Sprintf("%s:%d:%d %s", u.File, u.Span.Start.Line, u.Span.Start.Col, u.In))
		}
	}
	return out
}

func TestUses(t *testing.T) {
	for _, c := range []struct {
		dir, symbol string
		want        []string
	}{
		{"../../examples/lrucache", "CacheError.Miss", []string{
			"src/cache/lru.blz:15:48 get",
			`src/cache/lru.test.blz:16:17 test "evicting keeps the list consistent"`,
			`src/cache/lru.api.blz:36:17 example "the least recently used entry is evicted"`,
		}},
		// Effect clauses are found in the file they are written in.
		{"../../examples/lrucache", "order", []string{
			"src/cache/lru.blz:23:19 unlink",
		}},
		// The function a go starts is a use.
		{"../../examples/crunch", "crunch", []string{
			`src/main.test.blz:3:20 test "one task sums the squares of the odd numbers"`,
		}},
		{"../../examples/lrucache", "Order", []string{
			"src/cache/lru.api.blz:17:14 order",
			"src/cache/lru.api.blz:17:22 order",
		}},
	} {
		got := usesOf(t, c.dir, c.symbol)
		joined := strings.Join(got, "\n")
		for _, w := range c.want {
			if !strings.Contains(joined, w) {
				t.Errorf("%s: uses lack %q:\n%s", c.symbol, w, joined)
			}
		}
	}
	if got := usesOf(t, "../../examples/lrucache", "CacheError.Miss"); len(got) != 3 {
		t.Errorf("Miss: %d uses, want 3:\n%s", len(got), strings.Join(got, "\n"))
	}
	if got := usesOf(t, "../../examples/lrucache", "lru.put"); len(got) != 13 {
		t.Errorf("put: %d uses, want 13", len(got))
	}
}
