package fuzz

import (
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/diag"
)

// A cell that is refused for another reason than its own asks nothing. So each of them is
// written as the language asks; the checker takes each row whole with a value that
// changes nothing, and the change of each column where nothing is used after it.
func TestGrid(t *testing.T) {
	ev := madeEvaluator(t, Proofs, 5*time.Second)
	wrong := []string{diag.SynUnexpected, diag.FmtUnformatted, diag.CheckUnknown, diag.CheckGeneric, diag.ProveSeen}
	for _, inner := range gridInner[2:] { // each of them, in a place that takes any value
		g := &proofGen{maker: newMaker(rand.New(rand.NewPCG(1, 1)), proofRules), given: proofGiven[0]}
		g.function(g.fill(gridCell("let", "plain", inner)))
		if d, prog, res := ev.diagnose(g.tree()); prog == nil {
			t.Errorf("%s: %s %s", inner, res.Detail, firstDiag(d))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(gridColumns)) {
		col := gridColumns[name]
		cells := []string{col.setup + "if $maybe { let _ = " + col.value + " }"}
		for _, row := range slices.Sorted(maps.Keys(gridRows)) {
			if cell := gridCell(row, name, "$I"); cell != "" {
				cells = append(cells, cell)
			}
		}
		for some := range slices.Chunk(cells, 6) {
			g := &proofGen{maker: newMaker(rand.New(rand.NewPCG(1, 1)), proofRules), given: proofGiven[0]}
			g.given.table, g.given.writes = proofTable, "items, seen"
			for _, cell := range some {
				g.function("n = items.len % 9", g.fill(cell+"\nbig = []"))
			}
			d, _, res := ev.diagnose(g.tree())
			if res.Kind != "" {
				t.Errorf("%s %s", res.Kind, res.Detail)
			}
			src, at := g.source()
			for _, it := range d.Items {
				l := at[it.Range.Start.Line]
				if name == "plain" || l == nil || l.helper != "" || some[0] == cells[0] && slices.Contains(g.funcs[0], l) || slices.Contains(wrong, it.Code) {
					t.Errorf("%s: %s %s: %s", name, it.Code, it.Message, strings.Split(src, "\n")[it.Range.Start.Line-1])
				}
			}
		}
	}
}
