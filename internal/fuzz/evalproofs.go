package fuzz

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"

	"github.com/LituDev/blaise/internal/emit"
)

// A program that checks never stops at a test of a proof. A random one rarely
// has the index that a false fact would let through, so this asks for it. What
// a run has seen is possible: where the watched values were 5 and 2, the line
//
//	if n == 5 && xs.len == 2 { unseen(ar[9]) }
//
// must be refused. One that is not refused is a fact that is false, and the
// program that keeps it stops there: an ordinary proof-trap.

// EvalProofs makes a program from r, and gives it with what became of it. A
// finding is about the program given, which Eval runs again.
func (e *Evaluator) EvalProofs(r *rand.Rand) (Tree, Result) {
	e.fresh()
	g := newProofGen(r)
	res := e.prove(g, r)
	if !res.Kind.IsFinding() {
		return g.tree(), res
	}
	all := g.funcs
	for k, f := range all { // one of them shows it, mostly
		g.funcs = make([][]*line, len(all))
		g.funcs[k] = f
		if one := e.evalProofs(g.tree()); one.Signature == res.Signature {
			return g.tree(), one
		}
	}
	g.funcs = all
	return g.tree(), res
}

func (e *Evaluator) prove(g *proofGen, r *rand.Rand) Result {
	if res, ok := e.settle(g); !ok {
		return res
	}
	res := e.evalProofs(g.tree())
	if res.Kind != Passed && res.Kind != Timeout || !g.ask(r, res.Stdout) {
		return res
	}
	d, _, crash := e.diagnose(g.tree())
	if crash.Kind != "" {
		return crash
	}
	src, at := g.source()
	refused := map[*line][]string{}
	for _, it := range d.Items {
		if !strings.HasPrefix(it.Code, "V") { // before any proof
			return Result{Kind: Refused, Detail: firstDiag(d)}
		}
		n := it.Range.Start.Line
		refused[at[n]] = append(refused[at[n]], strings.TrimSpace(strings.Split(src, "\n")[n-1]))
	}
	believed := false
	for _, l := range slices.Concat(g.funcs...) {
		l.probes = slices.DeleteFunc(l.probes, func(p string) bool { return slices.Contains(refused[l], p) })
		believed = believed || len(l.probes) > 0
	}
	if !believed {
		return res
	}
	if out, ok := e.settle(g); !ok {
		return out
	}
	return e.evalProofs(g.tree())
}

func (g *proofGen) tree() Tree {
	src, _ := g.source()
	t := Tree{"project.toml": program("heap_max = 1048576\ntask_max = 4\nlight_max = 1\nchan_max = 1\n", "fn main() {}")["project.toml"], "src/main.blz": src}
	if g.twin {
		return withTwin(t)
	}
	return t
}

// settle takes out the statements that the checker refuses, until it refuses none.
func (e *Evaluator) settle(g *proofGen) (Result, bool) {
	for range 12 {
		_, at := g.source()
		d, prog, crash := e.diagnose(g.tree())
		if crash.Kind != "" {
			return crash, false
		}
		if prog != nil {
			for _, l := range slices.Concat(g.funcs...) {
				if l.never {
					return Result{Kind: Accepted, Signature: "accepted " + words.FindString(l.text[strings.Index(l.text, ".")+1:]), Detail: l.text}, false
				}
			}
			return Result{}, true
		}
		gone, helpers := map[*line]bool{}, map[string]bool{}
		for _, it := range d.Items {
			l := at[it.Range.Start.Line]
			if l == nil || !strings.HasSuffix(it.File, "main.blz") {
				return Result{Kind: Refused, Detail: it.Code + " " + it.Message}, false
			}
			gone[l], helpers[l.helper] = true, true
		}
		if len(gone) == 0 {
			break
		}
		g.drop(func(l *line) bool { // a call of a helper that is refused goes too
			for h := range helpers {
				if slices.Contains(words.FindAllString(l.text, -1), h) {
					return true
				}
			}
			return gone[l]
		})
	}
	return Result{Kind: Refused, Detail: "statements refused over and over"}, false
}

// evalProofs builds the program t and runs it.
func (e *Evaluator) evalProofs(t Tree) Result {
	prog, res, ok := e.load(t)
	if !ok {
		return res
	}
	bin, res, ok := e.build(prog, "out", emit.Flags, true)
	if !ok {
		return res
	}
	return e.run(bin)
}

// perNote is how many of the states seen at a note are asked about.
const perNote = 2

// ask puts, in place of each note that wrote something, probes for some of the
// states it wrote. It reports whether there are any.
func (g *proofGen) ask(r *rand.Rand, out string) bool {
	seen := map[int][][]string{}
	for l := range strings.Lines(out) {
		f := strings.Fields(l)
		if len(f) != 1+len(watched) || f[0][0] != '@' {
			continue // the last line of a program stopped at the time limit
		}
		n, err := strconv.Atoi(f[0][1:])
		if err != nil {
			continue
		}
		if !slices.ContainsFunc(seen[n], func(s []string) bool { return slices.Equal(s, f[1:]) }) {
			seen[n] = append(seen[n], f[1:])
		}
	}
	any := false
	for _, l := range slices.Concat(g.funcs...) {
		if l.note == 0 {
			continue
		}
		l.probes = []string{}
		states := seen[l.note]
		r.Shuffle(len(states), func(i, j int) { states[i], states[j] = states[j], states[i] })
		for _, s := range states[:min(perNote, len(states))] {
			l.probes = append(l.probes, g.probe(r, s, states))
			any = true
		}
	}
	return any
}

// probe is reached when some of the watched values are as in the state s, one of
// states. It asks about a few, as a false fact is mostly about one or two: three
// of those that change from one state to another, when there are, and two more.
func (g *proofGen) probe(r *rand.Rand, s []string, states [][]string) string {
	var pick, rest []int
	for _, k := range r.Perm(len(watched)) {
		if len(pick) < 3 && slices.ContainsFunc(states, func(o []string) bool { return o[k] != s[k] }) {
			pick = append(pick, k)
		} else {
			rest = append(rest, k)
		}
	}
	var is []string
	for _, k := range append(pick, rest[:5-len(pick)]...) {
		switch s[k] {
		case "true":
			is = append(is, g.says(k))
		case "false":
			is = append(is, "!"+g.says(k))
		default:
			is = append(is, g.says(k)+" == "+s[k])
		}
	}
	return fmt.Sprintf("if %s { unseen(ar[9]) }", strings.Join(is, " && "))
}
