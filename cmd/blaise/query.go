package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
	"github.com/LituDev/blaise/internal/query"
)

// queryFlags parses the flags shared by summary, doc and refs: --json and
// --dir, the project directory. The positional argument is the symbol.
func queryFlags(name string, args []string) (asJSON *bool, dir *string, fl *flag.FlagSet) {
	fl = flag.NewFlagSet(name, flag.ExitOnError)
	asJSON = fl.Bool("json", false, "print JSON")
	dir = fl.String("dir", ".", "the project directory")
	// Flags may come before or after the symbol: parse up to each
	// positional argument, set it aside, and go on after it.
	var pos []string
	for rest := args; ; {
		_ = fl.Parse(rest)
		if fl.NArg() == 0 {
			break
		}
		pos = append(pos, fl.Arg(0))
		rest = fl.Args()[1:]
	}
	_ = fl.Parse(append([]string{"--"}, pos...))
	return asJSON, dir, fl
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

// runSummary prints the public surface of one module, or of all of them;
// for std, the names of the modules of the standard library.
func runSummary(args []string) int {
	asJSON, dir, fl := queryFlags("summary", args)
	if fl.Arg(0) == "std" {
		names := project.StdModules()
		if *asJSON {
			printJSON(names)
		} else {
			fmt.Println(strings.Join(names, "\n"))
		}
		return 0
	}
	var diags diag.List
	p := project.Load(*dir, &diags)
	mods, err := query.Summary(p, fl.Arg(0))
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise: %v\n", err)
		return 1
	}
	if *asJSON {
		printJSON(mods)
		return 0
	}
	var parts []string
	for _, m := range mods {
		parts = append(parts, m.Format())
	}
	fmt.Print(strings.Join(parts, "\n"))
	if fl.Arg(0) == "" {
		fmt.Print(memoryLine(p, *dir))
	}
	return 0
}

// memoryLine says how much memory the whole program reserves and when a bin
// commits it, or nothing when the project does not type-check. The sizes
// are the checker's estimates, the ones stack_max is tested against.
func memoryLine(p *project.Project, dir string) string {
	var scratch diag.List
	project.Check(p, &scratch)
	if scratch.Len() > 0 {
		return ""
	}
	prog := check.Check(p, nil, &scratch)
	if prog == nil {
		return ""
	}
	tables, states := check.Reserved(prog)
	line := fmt.Sprintf("\n// memory: tables %d bytes, state %d bytes, stack_max %d bytes", tables, states, p.Manifest.StackMax)
	if p.Manifest.Kind == "bin" {
		line += ", commit " + p.Manifest.Commit
	}
	switch {
	case prog.Heap && p.Manifest.HeapMax > 0:
		line += fmt.Sprintf(", heap_max %d bytes", p.Manifest.HeapMax)
	case prog.Heap:
		line += ", heap unbounded (growable lists, no heap_max)"
	}
	line += "\n"
	if prog.HasLight() {
		// These are found by emitting the program, which must be accepted: the check
		// above has no solver, so it leaves some expressions with no type.
		var diags diag.List
		if _, whole := analyze(dir, &diags); diags.Len() == 0 {
			line += emit.LightSizes(whole)
		}
	}
	return line
}

// runDoc prints the declarations a symbol names, with their documentation
// and without bodies.
func runDoc(args []string) int {
	asJSON, dir, fl := queryFlags("doc", args)
	if fl.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: blaise doc [--json] [--dir dir] <symbol>")
		return 2
	}
	var diags diag.List
	p := project.Load(*dir, &diags)
	items := query.Find(p, fl.Arg(0))
	if len(items) == 0 {
		// Not a declaration: a module name gives its surface.
		mods, err := query.Summary(p, fl.Arg(0))
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise: nothing is named %s\n", fl.Arg(0))
			return 1
		}
		if *asJSON {
			printJSON(mods)
			return 0
		}
		for _, m := range mods {
			fmt.Print(m.Format())
		}
		return 0
	}
	if *asJSON {
		printJSON(items)
		return 0
	}
	for i, it := range items {
		if i > 0 {
			fmt.Println()
		}
		fmt.Printf("// %s, %s:%d\n%s\n", it.Module, it.File, it.Line, it.Format())
	}
	return 0
}

// runRefs lists every place a declaration is named. It runs the checker
// without the solver, so it works on a program that does not prove yet.
func runRefs(args []string) int {
	asJSON, dir, fl := queryFlags("refs", args)
	if fl.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: blaise refs [--json] [--dir dir] <symbol>")
		return 2
	}
	var diags diag.List
	p := project.Load(*dir, &diags)
	project.Check(p, &diags)
	prog := check.CheckWith(p, nil, &diags, check.Options{})
	keys := prog.Lookup(fl.Arg(0))
	if len(keys) == 0 {
		fmt.Fprintf(os.Stderr, "blaise: nothing is named %s\n", fl.Arg(0))
		return 1
	}
	want := map[any]bool{}
	for _, k := range keys {
		want[k] = true
	}
	type entry struct {
		File string `json:"file"`
		Line int    `json:"line"`
		Col  int    `json:"col"`
		Kind string `json:"kind"` // decl or use
		In   string `json:"in,omitempty"`
		Text string `json:"text"`
	}
	src := map[string]string{}
	for _, f := range append(append([]*project.SourceFile(nil), p.Files...), p.Imports...) {
		src[f.Path] = f.Src
	}
	lineOf := func(file string, n int) string {
		ls := strings.Split(src[file], "\n")
		if n < 1 || n > len(ls) {
			return ""
		}
		return strings.TrimSpace(ls[n-1])
	}
	out := []entry{}
	for _, it := range query.Find(p, fl.Arg(0)) {
		out = append(out, entry{it.File, it.Line, 1, "decl", "", lineOf(it.File, it.Line)})
	}
	for _, u := range prog.Uses() {
		if want[u.Key] {
			out = append(out, entry{u.File, u.Span.Start.Line, u.Span.Start.Col, "use", u.In, lineOf(u.File, u.Span.Start.Line)})
		}
	}
	if *asJSON {
		printJSON(out)
		return 0
	}
	uses := 0
	for _, e := range out {
		where := "declared"
		if e.Kind == "use" {
			uses++
			where = "in " + e.In
		}
		fmt.Printf("%s:%d:%d: %s: %s\n", e.File, e.Line, e.Col, where, e.Text)
	}
	fmt.Printf("%d uses\n", uses)
	return 0
}
