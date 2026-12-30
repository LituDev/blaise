package check

import (
	"slices"
	"testing"

	"github.com/LituDev/blaise/internal/ast"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/types"
)

// What a turn of a loop changes was forgotten at its head, or the checker says so.
func TestUnforgotten(t *testing.T) {
	n, late, rows := &Var{Name: "n"}, &Var{Name: "late"}, &Var{Name: "the rows of items"}
	at := func(ofN, ofRows string) state {
		s := newState()
		s.ver[n], s.ver[rows] = ofN, ofRows
		return s
	}
	pre := at("n.1", "rows.1")
	inBody := at("n.1", "rows.1")
	inBody.ver[late] = "late.1"
	for _, c := range []struct {
		base, end state
		want      string
	}{
		{pre, inBody, ""},
		{at("n.2", "rows.2"), at("n.3", "rows.3"), ""},
		{pre, at("n.2", "rows.1"), "n"},
		{pre, at("n.1", "rows.2"), "the rows of items"},
		{pre, at("n.2", "rows.2"), "n"},
	} {
		if got := unforgotten(pre, c.base, c.end); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

// A literal is read as the language reads it: 010 is ten.
func TestGaps(t *testing.T) {
	for text, want := range map[string]int64{"010": 10, "0x10": 16, "0b11": 3, "1_0": 10} {
		if got := gaps(&ast.IntLit{Text: text}); !slices.Equal(got, []int64{want}) {
			t.Errorf("%s: got %d, want %d", text, got, want)
		}
	}
}

// A variable of a trial run and one of a run around it, made in its place, are two for
// the solver: what is declared of the first is not so of the second.
func TestTrialNames(t *testing.T) {
	c := &checker{diags: &diag.List{}}
	fc := c.newFnCtx(ctx{})
	seen := map[string]bool{}
	declare := func() {
		v := fc.newVar("i", types.Named("U8"), true)
		for range 2 {
			if raw := fc.st.ver[v]; seen[raw] {
				t.Errorf("%s names two versions", raw)
			} else {
				seen[raw] = true
			}
			fc.newVersion(v)
		}
	}
	fc.try(func() {
		fc.try(declare)
		fc.try(declare)
		declare()
	})
	fc.try(declare)
	declare()
}
