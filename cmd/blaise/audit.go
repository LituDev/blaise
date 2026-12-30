package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

// runAudit lists every place where the program carries on past a problem
// instead of failing (spec 15.1), and asks the solver which can happen.
func runAudit(args []string) int {
	fl := flag.NewFlagSet("audit", flag.ExitOnError)
	asJSON := fl.Bool("json", false, "print the sites as JSON")
	_ = fl.Parse(args)
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	var diags diag.List
	p := project.Load(dir, &diags)
	project.Check(p, &diags)
	if diags.Len() > 0 {
		return report(&diags, *asJSON)
	}
	solver, err := check.NewSolver()
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise: %v; no site can be shown not to happen\n", err)
		solver = nil
	}
	defer solver.Close()
	solver.UseCache(check.DefaultCacheDir())
	prog := check.CheckWith(p, solver, &diags, check.Options{Audit: true})
	if diags.Len() > 0 {
		return report(&diags, *asJSON)
	}
	sites := append(append([]*check.Site(nil), prog.Info.Sites...), check.ContractSites(p)...)
	sort.SliceStable(sites, func(i, j int) bool {
		a, b := sites[i], sites[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Span.Start.Line != b.Span.Start.Line {
			return a.Span.Start.Line < b.Span.Start.Line
		}
		return a.Span.Start.Col < b.Span.Start.Col
	})
	if *asJSON {
		type entry struct {
			Kind  check.SiteKind `json:"kind"`
			File  string         `json:"file"`
			Line  int            `json:"line"`
			Col   int            `json:"col"`
			Func  string         `json:"func"`
			What  string         `json:"what"`
			Reach string         `json:"reach"`
		}
		out := []entry{}
		for _, s := range sites {
			out = append(out, entry{s.Kind, s.File, s.Span.Start.Line, s.Span.Start.Col, s.Func, s.What, s.Reach()})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	counts := map[string]int{}
	for _, s := range sites {
		r := s.Reach()
		counts[r]++
		fmt.Printf("%s:%d:%d: %-8s %-8s in %s: %s\n", s.File, s.Span.Start.Line, s.Span.Start.Col, r, s.Kind, s.Func, s.What)
	}
	fmt.Printf("%d sites: %d always happen, %d can happen, %d never happen, %d unknown\n",
		len(sites), counts["always"], counts["can"], counts["never"], counts["unknown"])
	return 0
}
