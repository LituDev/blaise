package fuzz

import (
	"fmt"
	"slices"
	"strings"

	"github.com/LituDev/blaise/internal/emit"
)

// evalLoops runs the program t, which GenLoops made, on one thread and on
// several, with its parts held back so that they end in other orders. It must
// write the same each time, and its two halves must be the same.
func (e *Evaluator) evalLoops(t Tree) Result {
	prog, res, ok := e.load(t)
	if !ok {
		return res
	}
	delay := []string{"-DBZ_PART_DELAY"}
	flags := [][]string{slices.Concat(emit.Flags, delay)}
	if e.Diff {
		flags = append(flags, slices.Concat(emit.ReleaseFlags, emit.HostFlags, delay))
	}
	var one Result
	for i, fl := range flags {
		bin, res, ok := e.build(prog, "out", fl, i == 0)
		if !ok {
			return res
		}
		for n, threads := range []string{"1", "2", "8", "8"} {
			res := e.run(bin, "BLAISE_WORKERS="+threads, fmt.Sprintf("BLAISE_PART_DELAY=%d", n))
			if res.Kind.IsFinding() || res.Kind == Skipped {
				return res
			}
			if i == 0 && n == 0 {
				one = res
				if one.Kind != Passed {
					return one
				}
				loops, ordinary, _ := strings.Cut(one.Stdout, madeHalf+"\n")
				if loops != ordinary {
					return Result{Kind: LoopDiffers, Signature: LoopDiffers.sig("an ordinary loop"), Stdout: one.Stdout,
						Detail: "parallel for:\n" + loops + "\nan ordinary loop:\n" + ordinary}
				}
				continue
			}
			if res.Kind == Passed && res.Stdout == one.Stdout {
				continue
			}
			what := "one thread"
			if res.Kind == Timeout {
				what = "one thread, which ends"
			}
			return Result{Kind: LoopDiffers, Signature: LoopDiffers.sig(what), Stdout: one.Stdout,
				Detail: fmt.Sprintf("%s threads, build %d\none:\n%s\nseveral:\n%s", threads, i, one.Stdout, res.Detail)}
		}
	}
	return one
}

func (k Kind) sig(from string) string { return string(k) + " from " + from }
