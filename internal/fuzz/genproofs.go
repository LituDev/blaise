package fuzz

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
)

// proofGen makes a program of functions that change a few watched values in
// every way the language has, called with values at the edges of their types.
// Most of its lines need a proof. The checker says which have none, and those
// are taken out (evalproofs.go): what is left is what it believes.
type proofGen struct {
	maker
	given given     // what else its functions have
	twin  bool      // it has a second module (prooftwin.go)
	kinds []string  // the statements this program is made of
	funcs [][]*line // nil for one taken out
	notes int
	depth int // of the block being made
	loops int // around it
}

// line is one of a function. A statement of several has its block between the
// line that ends in { and the one that is }.
type line struct {
	text   string
	note   int      // where the watched values are written, from 1, or 0
	probes []string // in place of the note
	helper string   // for a line of a helper: its name
	never  bool     // the language refuses it
}

func newProofGen(r *rand.Rand) *proofGen {
	g := &proofGen{maker: newMaker(r, proofRules), given: proofGiven[r.IntN(len(proofGiven))]}
	for _, k := range proofKinds { // swarm testing, as in mutate.go
		if r.IntN(2) == 0 {
			g.kinds = append(g.kinds, k)
		}
	}
	g.kinds = append(g.kinds, "set", g.pick(proofKinds...))
	plain, table := gridCells(g.pick(gridInner...))
	g.rules["grid"] = plain
	if g.given.kind != "" {
		g.kinds = append(g.kinds, g.given.kind)
	}
	if p := g.given.place; p != "" {
		g.rules["place"] = append([]string{p, p, p, p}, proofRules["place"]...)
	}
	if r.IntN(2) == 0 {
		if g.twinned(); g.given.place == "" {
			g.rules["grid"] = append(plain, table...)
		}
	}
	for range 4 { // a file has a size
		var body []string
		for range 4 + r.IntN(5) {
			body = append(body, g.statement())
		}
		g.function(body...)
	}
	return g
}

// function adds one of these statements, as many as it has room for.
func (g *proofGen) function(body ...string) {
	start := proofStart
	switch {
	case g.given.place != "":
		start += "\nlet row = items.edit(id) else return"
	case g.given.kind != "": // what nothing uses is refused
		start += "\n" + g.fill("$"+g.given.kind)
	}
	end := g.lines(strings.Replace(proofEnd, "LOOK", g.look(), 1))
	ls := g.lines(start)
	for _, s := range body {
		if more := g.lines(s); height(ls)+height(more)+height(end) <= 60 {
			ls = append(ls, more...)
		}
	}
	g.funcs = append(g.funcs, append(ls, end...))
}

func (g *proofGen) lines(text string) (ls []*line) {
	for _, t := range strings.Split(text, "\n") {
		l := &line{}
		l.text, l.never = strings.CutPrefix(t, "!")
		if t == "note" {
			g.notes++
			l.note = g.notes
		}
		ls = append(ls, l)
	}
	return ls
}

// height is how many lines ls are at most, with probes for notes.
func height(ls []*line) int {
	n := len(ls)
	for _, l := range ls {
		if l.note > 0 {
			n += perNote - 1
		}
	}
	return n
}

// statement makes one, with its blocks. A loop in a loop is made now and then:
// the checker goes over it again for each guess about the outer one.
func (g *proofGen) statement() string {
	text := g.pick(g.rules[g.pick(g.kinds...)]...)
	loop := strings.Contains(text, "$loop")
	if strings.HasSuffix(text, "}") && strings.Contains(text, "\n") && g.depth >= 2 || loop && g.loops > 0 && g.r.IntN(4) != 0 {
		text = g.pick(g.rules["set"]...)
	}
	for _, block := range []string{"$block", "$loop"} {
		for strings.Contains(text, block) {
			text = strings.Replace(text, block, g.block(loop), 1)
		}
	}
	g.set("same", g.pick(g.rules["kept"]...), "held", g.pick("xs", "seen.buf"))
	return g.fill(text)
}

func (g *proofGen) block(loop bool) string {
	was := *g
	g.depth++
	if loop {
		g.loops++
	}
	out := ""
	for range 1 + g.r.IntN(2) {
		out += g.pick("", "", "note\n") + g.statement() + "\n"
	}
	g.depth, g.loops = was.depth, was.loops
	return out + "note"
}

// source writes the program, and tells which line of a function, or which other
// declaration, is on each of its lines.
func (g *proofGen) source() (text string, at map[int]*line) {
	code := "const STEPS: Array[U32, 3] = [1, 2, 3]\n\n" + proofTypes + g.fields() + "}\n\n" + gridTypes + "error Bad { Room, Odd }\n\n" + g.given.table + "state seen: Seen = Seen { n: 0, buf: [] }\n\n" + g.main() + proofHelpers + twinHelpers + gridHelpers
	lines := map[string][]*line{}
	for k, f := range g.funcs {
		if f == nil {
			continue
		}
		code += fmt.Sprintf("\n\nfn f%d(out: Out%s, a: U64, b: I64, d: U32)\n  writes %s\n{", k, g.given.params, g.given.writes)
		of, in := make([]*line, 3), "\n  "
		for _, l := range f {
			if l.closes() {
				in = in[:len(in)-2]
			}
			said := l.probes
			switch {
			case l.note == 0:
				said = []string{l.text}
			case said == nil:
				said = []string{fmt.Sprintf("note(out, at: %d, s: %s)", l.note, g.look())}
			}
			for _, t := range said {
				if l.closes() && deeper(t) { // as blaise fmt has it
					t = "  " + t
				}
				code += in + t
				of = append(of, l)
			}
			if l.opens() {
				in += "  "
			}
		}
		code += "\n}"
		lines[fmt.Sprintf("f%d", k)] = of
	}
	at = map[int]*line{}
	n, uses := 0, ""
	if g.twin {
		n, uses = 2, "use twin\n\n"
	}
	decls := reached(code)
	for _, d := range decls {
		of := lines[nameOf(d)]
		for i := range strings.Count(d, "\n") + 2 {
			n++
			if of == nil {
				at[n] = &line{helper: nameOf(d)}
			} else if i < len(of) {
				at[n] = of[i]
			}
		}
	}
	return uses + strings.Join(decls, "\n\n") + "\n", at
}

// deeper reports whether the line, which ends a block, ends a bracket further on that it
// does not open.
func deeper(line string) bool {
	left := 0
	for _, c := range strings.TrimSuffix(strings.TrimLeft(line, "})] "), "{") {
		switch c {
		case '(', '[', '{':
			left--
		case ')', ']', '}':
			left++
		}
	}
	return left > 0
}

// look is a Look of what is watched, and fields are those of the type. The row
// takes the place of the array.
func (g *proofGen) look() string {
	var fs []string
	for k := range watched {
		fs = append(fs, fmt.Sprintf("v%d: %s", k, g.says(k)))
	}
	return "Look { " + strings.Join(fs, ", ") + " }"
}

func (g *proofGen) fields() string {
	out := ""
	for k, v := range watched {
		out += fmt.Sprintf("  %-4s %s\n", fmt.Sprintf("v%d:", k), v[1])
	}
	return out
}

func (g *proofGen) says(k int) string {
	if k == len(watched)-1 && g.given.place != "" {
		return g.given.place
	}
	return watched[k][0]
}

// main calls every function with every edge, and note writes what they saw.
func (g *proofGen) main() string {
	out := fmt.Sprintf("fn main(sys: System) -> Exit\n  writes %s\n{\n  %s\n  return Exit.Success\n}\n%s\nfn all(out: Out%s)\n  writes %[1]s\n{\n",
		g.given.writes, g.given.start, g.given.more, g.given.params)
	for k, f := range g.funcs {
		for _, e := range edges {
			if f != nil {
				out += fmt.Sprintf("  f%d(out, %s%s)\n", k, g.given.args, e)
			}
		}
	}
	out += "}\n\nfn note(out: Out, at: U32, s: Look) {\n  out.write(\"@\")\n  out.write(describe(at))\n"
	for k := range watched {
		out += fmt.Sprintf("  out.write(\" \")\n  out.write(describe(s.v%d))\n", k)
	}
	return out + "  out.write_line(\"\")\n}\n"
}

func (l *line) opens() bool  { return strings.HasSuffix(l.text, "{") }
func (l *line) closes() bool { return strings.HasPrefix(l.text, "}") }

// drop takes out the statements that lines of gone are in: with the head of a
// block, or with its end, goes all of it.
func (g *proofGen) drop(gone func(*line) bool) {
	for k, ls := range g.funcs {
		head, end := make([]int, len(ls)), make([]int, len(ls)) // of each line's block
		var open []int
		for i, l := range ls {
			head[i], end[i] = i, i
			switch {
			case l.closes():
				at := len(open) - 1
				head[i], end[open[at]] = open[at], i
				if !l.opens() { // or it is an else
					open = open[:at]
				}
			case l.opens():
				open = append(open, i)
			}
		}
		out := map[*line]bool{}
		for i, l := range ls {
			if gone(l) {
				for _, l := range ls[head[i] : end[head[i]]+1] {
					out[l] = true
				}
			}
		}
		g.funcs[k] = slices.DeleteFunc(ls, func(l *line) bool { return out[l] })
	}
}
