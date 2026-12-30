package main

import (
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"time"

	"github.com/LituDev/blaise/internal/fuzz"
)

// runFuzz mutates seed projects and runs every mutant that still checks
// under the sanitizers; see package fuzz. With -replay it runs one saved
// finding again, and with -reduce-only it reduces one.
func runFuzz(args []string) int {
	fl := flag.NewFlagSet("fuzz", flag.ExitOnError)
	fl.Usage = func() {
		fmt.Fprint(os.Stderr, `usage: blaise fuzz [flags] [seed project dirs]
       blaise fuzz -replay <finding dir>
       blaise fuzz -reduce-only <finding dir>

Mutates the seed projects (by default every project under examples/) and
builds and runs the tests of each mutant the checker accepts, with the
address and undefined-behaviour sanitizers. A sanitizer report, a failed
runtime test of a proven fact, a crash, or emitted C++ that does not
compile is a bug in the compiler or its runtime: it is saved under -out
with the project that shows it, then reduced. The exit code is 1 when
there is a finding.

With -tasks it makes programs of its own instead, of tasks that wait in every
kind of place, and runs each with light and with heavy tasks: another answer
is a bug. With -loops it makes programs of parallel for, and compares each loop on
one thread, on several and with an ordinary loop. With -proofs it makes programs that
change values in every way, runs them, and asks the checker about the values
that were there: one it holds for impossible is a wrong proof.

`)
		fl.PrintDefaults()
	}
	jobs := fl.Int("jobs", 0, "workers (default: the number of CPUs less one)")
	dur := fl.Duration("for", 10*time.Minute, "how long to fuzz; 0 runs until interrupted")
	maxN := fl.Int("max", 0, "stop after this many programs")
	timeout := fl.Duration("timeout", 10*time.Second, "how long one test run may take")
	out := fl.String("out", "fuzz-findings", "where findings are written")
	diff := fl.Bool("diff", true, "also build each mutant for release and compare the outputs")
	tasks := fl.Bool("tasks", false, "make programs of tasks that wait, and compare light tasks with heavy ones")
	loops := fl.Bool("loops", false, "make programs of parallel for, and compare them on one thread, on several and with ordinary loops")
	proofs := fl.Bool("proofs", false, "make programs that change values in every way, and look for values that the checker holds for impossible")
	reduce := fl.Bool("reduce", true, "reduce each finding at the end")
	corpus := fl.Int("corpus", 2000, "mutants kept to build on; a larger corpus keeps rarer programs around")
	seed := fl.Uint64("rand", 0, "seed of the random choices (default: from the clock)")
	replay := fl.String("replay", "", "run the finding saved in this directory again")
	reduceOnly := fl.String("reduce-only", "", "reduce the finding saved in this directory")
	_ = fl.Parse(args)
	logf := func(s string) { fmt.Fprintln(os.Stderr, s) }

	if *replay != "" || *reduceOnly != "" {
		dir := *replay + *reduceOnly
		fd, err := fuzz.LoadFinding(dir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
			return 2
		}
		work, err := os.MkdirTemp("", "blaise-fuzz-")
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
			return 2
		}
		defer os.RemoveAll(work)
		if *replay != "" {
			ev, err := fuzz.NewEvaluator(work, os.Getenv("CXX"), *timeout, *diff)
			if err != nil {
				fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
				return 2
			}
			defer ev.Close()
			ev.Made = fd.Made()
			res := ev.Eval(fd.Tree())
			fmt.Printf("%s\n%s\n\n%s\n", res.Kind, res.Signature, res.Detail)
			if res.Signature == fd.Signature {
				fmt.Println("reproduces the finding")
				return 1
			}
			fmt.Printf("does not reproduce the finding (%s)\n", fd.Signature)
			return 0
		}
		t, err := fuzz.Reduce(fd.Tree(), fd.Signature, fuzz.ReduceOptions{
			Made: fd.Made(),
			Jobs: *jobs, CXX: os.Getenv("CXX"), Timeout: *timeout, Diff: *diff, Log: logf, Work: work,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
			return 2
		}
		if err := fuzz.SaveReduced(fd, t); err != nil {
			fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
			return 2
		}
		fmt.Println(fd.Reduced)
		return 0
	}

	seeds := fl.Args()
	var made fuzz.Made
	switch {
	case *tasks:
		made = fuzz.Tasks
	case *loops:
		made = fuzz.Loops
	case *proofs:
		made = fuzz.Proofs
	}
	if len(seeds) == 0 && made == "" {
		ms, _ := filepath.Glob("examples/*/project.toml")
		for _, m := range ms {
			seeds = append(seeds, filepath.Dir(m))
		}
		sort.Strings(seeds)
	}
	if len(seeds) == 0 && made == "" {
		fmt.Fprintln(os.Stderr, "blaise fuzz: no seed: name project directories, or run it at the root of the repository")
		return 2
	}
	stop := make(chan struct{})
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	go func() {
		<-sigs
		logf("stopping; interrupt again to quit now")
		close(stop)
		<-sigs
		os.Exit(130)
	}()
	stats, err := fuzz.Run(fuzz.Options{
		Seeds: seeds, Made: made, Out: *out, Jobs: *jobs, For: *dur, Max: *maxN, Timeout: *timeout,
		CXX: os.Getenv("CXX"), Diff: *diff, Reduce: *reduce, Rand: *seed, Corpus: *corpus, Log: logf,
	}, stop)
	if err != nil {
		fmt.Fprintf(os.Stderr, "blaise fuzz: %v\n", err)
		return 2
	}
	kinds := make([]string, 0, len(stats.ByKind))
	for k := range stats.ByKind {
		kinds = append(kinds, string(k))
	}
	sort.Strings(kinds)
	fmt.Printf("%d programs in %s:", stats.Tried, stats.Elapsed.Round(time.Second))
	for _, k := range kinds {
		fmt.Printf(" %d %s", stats.ByKind[fuzz.Kind(k)], k)
	}
	fmt.Printf("\n%d findings\n", len(stats.Findings))
	for _, fd := range stats.Findings {
		where := fd.Dir
		if fd.Reduced != "" {
			where = fd.Reduced
		}
		fmt.Printf("  %s (%d hits)\n    %s\n", fd.Signature, fd.Hits, where)
	}
	if len(stats.Findings) > 0 {
		return 1
	}
	return 0
}
