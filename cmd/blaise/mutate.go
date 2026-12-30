package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/mutate"
	"github.com/LituDev/blaise/internal/project"
)

// runMutate changes one operator or constant at a time and reports the
// changes that neither the checker nor a test notices (spec 15.2).
func runMutate(args []string) int {
	fl := flag.NewFlagSet("mutate", flag.ExitOnError)
	asJSON := fl.Bool("json", false, "print every mutant and its outcome as JSON")
	all := fl.Bool("all", false, "list the mutants that were noticed too")
	jobs := fl.Int("jobs", 0, "compilers run at once (default: the number of CPUs)")
	maxN := fl.Int("max", 0, "try at most this many mutants")
	timeout := fl.Duration("timeout", 10*time.Second, "how long one test run may take")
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
		fmt.Fprintf(os.Stderr, "blaise mutate: %v\n", err)
		return 2
	}
	defer solver.Close()
	solver.UseCache(check.DefaultCacheDir())
	o := mutate.Options{CXX: os.Getenv("CXX"), Jobs: *jobs, Max: *maxN, Timeout: *timeout}
	if !*asJSON {
		o.Progress = func(done, total int) { fmt.Fprintf(os.Stderr, "\rmutants: %d/%d", done, total) }
	}
	results, err := mutate.Run(p, solver, o)
	if !*asJSON {
		fmt.Fprintln(os.Stderr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise mutate: %v\n", err)
		return 1
	}
	if *asJSON {
		type entry struct {
			File    string         `json:"file"`
			Line    int            `json:"line"`
			Col     int            `json:"col"`
			Func    string         `json:"func"`
			From    string         `json:"from"`
			To      string         `json:"to"`
			Outcome mutate.Outcome `json:"outcome"`
			Detail  string         `json:"detail,omitempty"`
		}
		out := []entry{}
		for _, r := range results {
			out = append(out, entry{r.File, r.Span.Start.Line, r.Span.Start.Col, r.Func, r.From, r.To, r.Outcome, r.Detail})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	counts := map[mutate.Outcome]int{}
	for _, r := range results {
		counts[r.Outcome]++
		switch {
		case r.Outcome == mutate.Survived:
			fmt.Printf("%s survived\n", r.Mutant)
		case *all:
			fmt.Printf("%s caught by the %s: %s\n", r.Mutant, r.Outcome, r.Detail)
		}
	}
	fmt.Printf("%d mutants: %d caught by the checker, %d by the tests, %d survived\n",
		len(results), counts[mutate.Checker], counts[mutate.Tests], counts[mutate.Survived])
	return 0
}
