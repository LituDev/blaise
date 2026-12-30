package fuzz

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/parser"

	"github.com/LituDev/blaise/internal/project"
)

// A finding comes in a whole project, most of which has nothing to do with
// the bug. The reducer removes what it can while the bug stays the same
// (same signature): first whole declarations (a test, a function with its
// line in the surface), then single lines. A removal that no longer checks
// is refused by the checker and simply not kept.

// unit is a set of lines to remove together: per file, line indexes from 0.
type unit map[string][]int

// ReduceOptions bound a reduction.
type ReduceOptions struct {
	Made     Made // what the finding is about
	Jobs     int
	For      time.Duration // stop after this long; 20 minutes when 0
	CXX      string
	Timeout  time.Duration
	Diff     bool
	Log      func(string)
	Work     string // a directory for the evaluators
	Attempts int    // stop after this many programs; 2000 when 0
}

// Reduce returns the smallest tree it finds that still gives sig.
func Reduce(t Tree, sig string, o ReduceOptions) (Tree, error) {
	if o.Jobs <= 0 {
		o.Jobs = Cores()
	}
	if o.For <= 0 {
		o.For = 20 * time.Minute
	}
	if o.Attempts <= 0 {
		o.Attempts = 2000
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	evs := make([]*Evaluator, o.Jobs)
	for i := range evs {
		ev, err := NewEvaluator(filepath.Join(o.Work, fmt.Sprintf("r%d", i)), o.CXX, o.Timeout, o.Diff)
		if err != nil {
			for _, e := range evs[:i] {
				e.Close()
			}
			return nil, err
		}
		ev.Made = o.Made
		evs[i] = ev
	}
	defer func() {
		for _, e := range evs {
			e.Close()
		}
	}()
	r := &reducer{evs: evs, sig: sig, deadline: time.Now().Add(o.For), budget: o.Attempts}
	if res := evs[0].Eval(t); res.Signature != sig {
		return nil, fmt.Errorf("the program does not reproduce the finding: it gives %s %q", res.Kind, res.Signature)
	}
	before := t.size()
	t = r.ddmin(t, itemUnits)
	o.Log(fmt.Sprintf("declarations: %d lines left of %d", t.size(), before))
	t = r.ddmin(t, lineUnits)
	o.Log(fmt.Sprintf("lines: %d lines left of %d (%d programs tried)", t.size(), before, r.tried))
	return t, nil
}

type reducer struct {
	evs      []*Evaluator
	sig      string
	deadline time.Time
	budget   int
	tried    int
}

func (r *reducer) out() bool { return time.Now().After(r.deadline) || r.tried >= r.budget }

// ddmin removes chunks of the units split from t, halving the chunks down
// to single units. Candidates are tried in parallel, one per evaluator; the
// first that keeps the bug is taken and the units are split again.
func (r *reducer) ddmin(t Tree, split func(Tree) []unit) Tree {
	units := split(t)
	for size := max(1, len(units)/2); ; {
		progress := false
		for i := 0; i < len(units) && !r.out(); {
			var cands []Tree
			var at []int
			for j := i; j < len(units) && len(cands) < len(r.evs); j += size {
				cands = append(cands, remove(t, units[j:min(j+size, len(units))]))
				at = append(at, j)
			}
			ok := r.first(cands)
			if ok < 0 {
				i = at[len(at)-1] + size
				continue
			}
			t = cands[ok]
			progress = true
			units = split(t)
			i = at[ok] // the units after the removed chunk moved down to here
		}
		if r.out() {
			return t
		}
		if size == 1 {
			if !progress {
				return t
			}
			continue // a pass that removed something may enable another
		}
		size = max(1, size/2)
	}
}

// first evaluates the candidates in parallel and returns the index of the
// first one that still shows the bug, or -1.
func (r *reducer) first(cands []Tree) int {
	keep := make([]bool, len(cands))
	var wg sync.WaitGroup
	for i, c := range cands {
		wg.Add(1)
		go func() {
			defer wg.Done()
			keep[i] = r.evs[i].Eval(c).Signature == r.sig
		}()
	}
	wg.Wait()
	r.tried += len(cands)
	for i, k := range keep {
		if k {
			return i
		}
	}
	return -1
}

// remove deletes the lines of the units from a copy of t.
func remove(t Tree, us []unit) Tree {
	drop := map[string]map[int]bool{}
	for _, u := range us {
		for f, ls := range u {
			if drop[f] == nil {
				drop[f] = map[int]bool{}
			}
			for _, l := range ls {
				drop[f][l] = true
			}
		}
	}
	c := t.clone()
	for f, d := range drop {
		lines := strings.SplitAfter(c[f], "\n")
		var b strings.Builder
		for i, l := range lines {
			if !d[i] {
				b.WriteString(l)
			}
		}
		c[f] = b.String()
	}
	return c
}

// itemUnits makes a unit of each declaration of the mutable files, with
// its doc comment, and with the declaration of the same name in the
// module's surface when there is one. Imports stay: removing one only
// breaks the names it brings in.
func itemUnits(t Tree) []unit {
	var out []unit
	for _, f := range t.Mutable() {
		base, _ := project.SplitName(f)
		surface := base + project.SurfaceExt
		sItems := map[string][]int{}
		if s, ok := t[surface]; ok {
			for _, it := range items(surface, s) {
				if it.name != "" {
					sItems[it.name] = it.lines
				}
			}
		}
		for _, it := range items(f, t[f]) {
			u := unit{f: it.lines}
			if ls, ok := sItems[it.name]; ok && it.name != "" {
				u[surface] = ls
			}
			out = append(out, u)
		}
	}
	return out
}

type item struct {
	name  string
	lines []int
}

func items(file, src string) []item {
	var d diag.List
	af := parser.ParseFile(file, src, &d)
	if d.Len() > 0 || af == nil {
		return nil
	}
	lines := strings.Split(src, "\n")
	var out []item
	for _, it := range af.Items {
		sp := it.ItemSpan()
		first, last := sp.Start.Line-1, sp.End.Line-1
		if sp.End.Col == 1 && last > first {
			last-- // the span ends at the start of the next line
		}
		for first > 0 && strings.HasPrefix(strings.TrimSpace(lines[first-1]), "///") {
			first--
		}
		var ls []int
		for l := first; l <= last && l < len(lines); l++ {
			ls = append(ls, l)
		}
		name := ""
		if n := it.ItemName(); n != nil {
			name = n.Name
		}
		out = append(out, item{name, ls})
	}
	return out
}

// lineUnits makes a unit of each indented line of the mutable files: the
// statements inside declarations.
func lineUnits(t Tree) []unit {
	var out []unit
	files := t.Mutable()
	sort.Strings(files)
	for _, f := range files {
		for i, l := range strings.Split(t[f], "\n") {
			s := strings.TrimSpace(l)
			if s == "" || s == l {
				continue
			}
			out = append(out, unit{f: {i}})
		}
	}
	return out
}

func (t Tree) size() int {
	n := 0
	for _, f := range t.Mutable() {
		n += strings.Count(t[f], "\n")
	}
	return n
}

// reduce reduces a finding of the campaign and saves the result beside it.
func (f *fuzzer) reduce(work string, fd *Finding) {
	f.o.Log(fmt.Sprintf("reducing %s (%s)", fd.Dir, fd.Signature))
	t, err := Reduce(fd.tree, fd.Signature, ReduceOptions{
		Made: fd.Made(),
		For:  5 * time.Minute, // a campaign has other findings to reduce
		Jobs: f.o.Jobs, CXX: f.o.CXX, Timeout: f.o.Timeout, Diff: f.o.Diff, Log: f.o.Log,
		Work: filepath.Join(work, "reduce"),
	})
	if err != nil {
		f.o.Log(fmt.Sprintf("cannot reduce %s: %v", fd.Dir, err))
		return
	}
	if err := SaveReduced(fd, t); err != nil {
		f.o.Log(fmt.Sprintf("cannot save the reduction of %s: %v", fd.Dir, err))
	}
}

// SaveReduced writes t, formatted, to the finding's reduced/ directory and
// names it in its report.
func SaveReduced(fd *Finding, t Tree) error {
	t = t.clone()
	t.formatSources()
	dir := filepath.Join(fd.Dir, "reduced")
	if err := t.Write(dir); err != nil {
		return err
	}
	fd.Reduced = dir
	return fd.writeReport()
}

// LoadFinding reads a finding saved by a campaign.
func LoadFinding(dir string) (*Finding, error) {
	b, err := os.ReadFile(filepath.Join(dir, "finding.json"))
	if err != nil {
		return nil, err
	}
	fd := &Finding{}
	if err := json.Unmarshal(b, fd); err != nil {
		return nil, err
	}
	fd.Dir = dir
	src := filepath.Join(dir, "project")
	if fd.Reduced != "" {
		if _, err := os.Stat(fd.Reduced); err == nil {
			src = fd.Reduced
		}
	}
	fd.tree, err = ReadTree(src)
	if err != nil {
		return nil, err
	}
	return fd, nil
}

// Tree is the program that shows the finding: the reduced one when there is one.
func (fd *Finding) Tree() Tree { return fd.tree }
