package fuzz

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/LituDev/blaise/internal/emit"
)

var goKind = regexp.MustCompile(`\bgo (light|heavy) `)

// evalTasks runs the program t with every task heavy, which is ordinary code on
// threads, and then with every task light, on one worker and on several, under
// the sanitizers and as a release. Each must print what the first did.
func (e *Evaluator) evalTasks(t Tree) Result {
	heavy, res, ok := e.runAs(t, "heavy", emit.Flags, true, "")
	if !ok || heavy.Kind != Passed {
		return res
	}
	flags := [][]string{emit.Flags}
	if e.Diff {
		flags = append(flags, slices.Concat(emit.ReleaseFlags, emit.HostFlags))
	}
	for i, fl := range flags {
		for _, workers := range []string{"1", "4"} {
			light, res, ok := e.runAs(t, "light", fl, i == 0, workers)
			switch {
			case !ok:
				return res
			case light.Kind.IsFinding() || light.Kind == Skipped:
				return light
			case light.Stdout == heavy.Stdout && light.Kind == Passed:
				continue
			}
			// A program that is not the same from run to run says nothing.
			if again, _, _ := e.runAs(t, "heavy", emit.Flags, true, ""); again.Stdout != heavy.Stdout {
				return Result{Kind: Timeout, Detail: "the heavy tasks differ from run to run"}
			}
			how := "light tasks answer something else"
			if light.Kind == Timeout {
				how = "light tasks do not end"
			}
			if i > 0 {
				how += " in a release"
			}
			return Result{Kind: LightDiffers, Signature: "light-differs " + how,
				Detail: fmt.Sprintf("%s workers\nheavy:\n%s\nlight:\n%s\n%s", workers, heavy.Stdout, light.Stdout, light.Detail), Stdout: heavy.Stdout}
		}
	}
	return heavy
}

// runAs builds the program t with its tasks started as kind, unless the last
// call did, and runs it. ran is false when there was nothing to run, and res
// says why.
func (e *Evaluator) runAs(t Tree, kind string, flags []string, sanitized bool, workers string) (out, res Result, ran bool) {
	as := fmt.Sprintf("%s-%t", kind, sanitized)
	if id := treeID(t); e.built[as] != id {
		t = t.clone()
		for r, s := range t {
			t[r] = goKind.ReplaceAllString(s, "go "+kind+" ")
		}
		prog, res, ok := e.load(t)
		if !ok {
			return res, res, false
		}
		if _, res, ok = e.build(prog, as, flags, sanitized); !ok {
			return res, res, false
		}
		if e.built == nil {
			e.built = map[string]string{}
		}
		e.built[as] = id
	}
	out = e.run(filepath.Join(e.Dir, as, "prog"), "BLAISE_WORKERS="+workers)
	return out, out, true
}

// treeID tells one program from another, whatever its tasks are started as.
func treeID(t Tree) string { return goKind.ReplaceAllString(t["src/main.blz"], "go ") }
