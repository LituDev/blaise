package gbnf

import "fmt"

// item is an Earley item: production, how much of it is matched, and the
// input position where it started.
type item struct {
	prod, dot, origin int32
}

// set is the Earley set at one input position.
type set struct {
	items   []item
	seen    map[item]bool
	waiting map[int][]item // nonterminal -> items whose next symbol it is
}

func newSet() *set {
	return &set{seen: map[item]bool{}, waiting: map[int][]item{}}
}

// Error says where the input stopped matching.
type Error struct {
	Line, Col int
	Near      string
}

func (e *Error) Error() string {
	return fmt.Sprintf("%d:%d: the grammar does not accept the input here: %q", e.Line, e.Col, e.Near)
}

// Recognize reports whether the grammar derives src from its root. When it
// does not, the error gives the furthest position any parse reached.
func (g *Grammar) Recognize(src string) error {
	sets := make([]*set, len(src)+1)
	sets[0] = newSet()
	for _, pi := range g.byLHS[g.root] {
		g.addItem(sets, 0, item{int32(pi), 0, 0})
	}
	last := 0
	for i := 0; i <= len(src); i++ {
		s := sets[i]
		if s == nil {
			continue
		}
		last = i
		for k := 0; k < len(s.items); k++ {
			it := s.items[k]
			pr := &g.prods[it.prod]
			if int(it.dot) == len(pr.rhs) {
				g.complete(sets, i, it)
				continue
			}
			next := pr.rhs[it.dot]
			if next.term != nil {
				if i < len(src) && next.term[src[i]] {
					g.addItem(sets, i+1, item{it.prod, it.dot + 1, it.origin})
				}
				continue
			}
			for _, pi := range g.byLHS[next.nt] {
				g.addItem(sets, i, item{int32(pi), 0, int32(i)})
			}
			if g.nullable[next.nt] {
				g.addItem(sets, i, item{it.prod, it.dot + 1, it.origin})
			}
		}
	}
	if end := sets[len(src)]; end != nil {
		for _, it := range end.items {
			pr := &g.prods[it.prod]
			if pr.lhs == g.root && it.origin == 0 && int(it.dot) == len(pr.rhs) {
				return nil
			}
		}
	}
	return errorAt(src, last)
}

func (g *Grammar) addItem(sets []*set, i int, it item) {
	if sets[i] == nil {
		sets[i] = newSet()
	}
	s := sets[i]
	if s.seen[it] {
		return
	}
	s.seen[it] = true
	s.items = append(s.items, it)
	pr := &g.prods[it.prod]
	if int(it.dot) < len(pr.rhs) && pr.rhs[it.dot].term == nil {
		nt := pr.rhs[it.dot].nt
		s.waiting[nt] = append(s.waiting[nt], it)
	}
}

// complete advances every item of the origin set that waited for the
// nonterminal it just finished. An item added to the current set later,
// while it is still being processed, is advanced by the nullable rule in
// Recognize or by this loop reading the list as it grows.
func (g *Grammar) complete(sets []*set, i int, done item) {
	lhs := g.prods[done.prod].lhs
	origin := sets[done.origin]
	for k := 0; k < len(origin.waiting[lhs]); k++ {
		w := origin.waiting[lhs][k]
		g.addItem(sets, i, item{w.prod, w.dot + 1, w.origin})
	}
}

func errorAt(src string, at int) *Error {
	line, col := 1, 1
	for k := 0; k < at && k < len(src); k++ {
		if src[k] == '\n' {
			line++
			col = 1
		} else {
			col++
		}
	}
	end := at
	for end < len(src) && end < at+30 && src[end] != '\n' {
		end++
	}
	return &Error{Line: line, Col: col, Near: src[at:end]}
}
