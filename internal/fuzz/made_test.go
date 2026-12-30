package fuzz

import (
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/LituDev/blaise/internal/emit"
)

func madeEvaluator(t *testing.T, made Made, limit time.Duration) *Evaluator {
	t.Helper()
	if testing.Short() {
		t.Skip("builds C++")
	}
	ev, err := NewEvaluator(t.TempDir(), os.Getenv("CXX"), limit, false)
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(ev.Close)
	ev.Made = made
	return ev
}

// The programs of each kind pass its oracle: the same with light and with heavy
// tasks, the same as an ordinary loop, and what ran is held for possible.
func TestMade(t *testing.T) {
	crowd := func(_ *Evaluator, r *rand.Rand) Tree { return GenCrowd(r) }
	for name, k := range map[string]struct {
		made  Made
		gen   func(*Evaluator, *rand.Rand) Tree // or nil, for what a campaign makes
		wants string
	}{
		"tasks":  {Tasks, func(_ *Evaluator, r *rand.Rand) Tree { return GenTasks(r) }, ""},
		"crowds": {Tasks, crowd, `(?m)^[0-9]+$`}, // an error, which it prints too, would be the same everywhere
		"loops":  {Loops, nil, madeHalf},
		"proofs": {Proofs, nil, "@"},
	} {
		var ran atomic.Int32
		t.Cleanup(func() {
			if n := ran.Load(); !testing.Short() && n < 4 {
				t.Errorf("%s: %d programs of 6 ran", name, n) // the generator does not know every rule
			}
		})
		for seed := range uint64(6) {
			t.Run(fmt.Sprint(name, seed), func(t *testing.T) {
				t.Parallel()
				ev, r := madeEvaluator(t, k.made, 20*time.Second), rand.New(rand.NewPCG(seed, 2))
				var tree Tree
				var res Result
				if k.gen != nil {
					tree = k.gen(ev, r)
					res = ev.Eval(tree)
				} else {
					tree, res = ev.made(r)
				}
				switch {
				case res.Kind == Refused:
					t.Skip(res.Detail)
				case res.Kind != Passed:
					t.Fatalf("%s %s\n%s\n%s", res.Kind, res.Signature, res.Detail, tree["src/main.blz"])
				case !regexp.MustCompile(k.wants).MatchString(res.Stdout):
					t.Errorf("it printed %q", res.Stdout)
				}
				ran.Add(1)
			})
		}
	}
}

// Two threads in one C library stop the program: one that keeps them apart passes, and
// does not when its two libraries are one.
func TestLibs(t *testing.T) {
	ev := madeEvaluator(t, Tasks, 20*time.Second)
	for seed := range uint64(40) {
		tree := genLibs(rand.New(rand.NewPCG(seed, 3)))
		res := ev.Eval(tree)
		if res.Kind != Passed && res.Kind != Refused {
			t.Fatalf("%s %s\n%s", res.Kind, res.Signature, res.Detail)
		}
		main := tree["src/main.blz"]
		if res.Kind != Passed || !strings.Contains(main, "one.") || !strings.Contains(main, "two.") {
			continue
		}
		tree["imports/two.contract"] = tree["imports/one.contract"]
		ev.built = nil
		if res := ev.Eval(tree); res.Kind.IsFinding() && strings.Contains(res.Detail+res.Signature, "two threads") {
			return
		}
	}
	t.Error("no program was stopped")
}

// A statement that the language refuses is a finding when the checker takes it, and no
// part of the program when it does not.
func TestNeverAccepted(t *testing.T) {
	ev := madeEvaluator(t, Proofs, 5*time.Second)
	for does, want := range map[string]bool{"!n = 1": true, "!n = missing": false} {
		g := &proofGen{given: proofGiven[0]}
		g.function(does)
		if res, ok := ev.settle(g); (res.Kind == Accepted) != want || ok == want {
			t.Errorf("%s gives %q %s", does, res.Kind, res.Detail)
		}
	}
}

// Each mistake of the emitter, and of what runs the parts of a loop, is found
// within a few made programs. So is a program that does something else than the
// checker believes: the checker is asked about it.
func TestMadeFindsMistakes(t *testing.T) {
	type mistake struct {
		made         Made
		right, wrong string // in the runtime
		statement    string // the program, for proofs
	}
	all := map[string]mistake{
		"no wait for a turn":        {Loops, "if (wait && !s.full) {", "if (wait) return std::addressof(s.v);\n    if (wait && !s.full) {", ""},
		"the first failure in time": {Loops, "if (fault_ && failed_ < n) return;", "if (fault_) return;", ""},
		"no second block fails":     {Loops, "if (!after.ok()) fault.emplace(after.err());", "", ""},
		"truncate leaves less":      {Proofs, "  xs.len = n;\n", "  xs.len = n / 2;\n", "xs.truncate(2)"},
		"pop leaves the last":       {Proofs, "data[--len]", "data[len - 1]", "n = xs.pop() else 0"},
	}
	for _, name := range emit.Mistakes {
		all[name] = mistake{made: Tasks}
	}
	for name, m := range all {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ev := madeEvaluator(t, m.made, 5*time.Second) // a loop may never end
			if m.made == Tasks {
				ev.mistake = name
			} else if ev.runtime = strings.ReplaceAll(emit.Runtime, m.right, m.wrong); ev.runtime == emit.Runtime {
				t.Fatalf("the runtime has no %q", m.right)
			}
			for seed := range uint64(12) {
				r := rand.New(rand.NewPCG(seed, 2))
				var res Result
				switch m.made {
				case Tasks:
					res = ev.Eval(GenTasks(r))
				case Loops:
					res = ev.Eval(GenLoops(r))
				default: // each time about other values
					g := &proofGen{given: proofGiven[0]}
					g.function(m.statement)
					res = ev.prove(g, r)
				}
				if res.Kind.IsFinding() {
					t.Logf("program %d: %s", seed+1, res.Signature)
					return
				}
			}
			t.Error("not found in 12 programs")
		})
	}
}
