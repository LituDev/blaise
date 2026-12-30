package check

import (
	"maps"
	"path/filepath"
	"testing"
)

// The same program asks the solver the same questions each time, whatever the order of
// Go's maps: the cache then knows them all, and a proof near the limit does not fail in
// one run only.
func TestSameQuestions(t *testing.T) {
	for _, dir := range dirs(t, "../testdata/proven/*", "../testdata/run/par*", "../../examples/kv", "../../examples/drift") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			t.Parallel()
			var asked [2]map[string]Answer
			for i := range asked {
				s, m := solverOrSkip(t), NewMemCache(1<<20)
				s.UseMemCache(m)
				checkDir(t, s, dir)
				asked[i] = m.cur
			}
			if len(asked[0]) == 0 {
				t.Fatal("nothing was asked")
			}
			maps.DeleteFunc(asked[1], func(k string, _ Answer) bool { _, ok := asked[0][k]; return ok })
			if n := len(asked[1]); n > 0 {
				t.Errorf("of %d questions the second run asked %d that the first did not", len(asked[0]), n)
			}
		})
	}
}
