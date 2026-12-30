package check

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProofCacheFiles(t *testing.T) {
	dir := t.TempDir()
	key := func(i int) string { return fmt.Sprintf("ab%030x%032x", i, 0) }
	pc := &proofCache{dir: dir}
	pc.put(key(1), Proven)
	pc.put(key(2), Refuted)
	pc.put(key(3), Unknown)
	path := filepath.Join(dir, "ab.txt")
	// What a crash or a full disk can leave: half a line, then others
	// appended to it, and a verdict that is none.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(f, "%s x\n%s", key(5)[:keyLen], key(4)[:10])
	f.Close()
	pc.put(key(6), Proven)
	pc.put(key(7), Proven)
	again := &proofCache{dir: dir}
	for i, want := range map[int]Answer{1: Proven, 2: Refuted, 7: Proven} {
		if a, ok := again.get(key(i)); !ok || a != want {
			t.Errorf("key %d: got %v %v, want %v", i, a, ok, want)
		}
	}
	for _, i := range []int{3, 4, 5, 6} {
		if a, ok := again.get(key(i)); ok {
			t.Errorf("key %d was never whole on disk, yet gives %v", i, a)
		}
	}
}

func TestProofCacheIsBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "00.txt")
	line := func(i int) string { return fmt.Sprintf("00%030x p\n", i) }
	var b strings.Builder
	n := 2 * shardMax / len(line(0))
	for i := range n {
		b.WriteString(line(i))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	pc := &proofCache{dir: dir}
	if _, ok := pc.get(line(n - 1)[:keyLen] + strings.Repeat("0", 32)); !ok {
		t.Error("the newest answer is gone")
	}
	if _, ok := pc.get(line(0)[:keyLen] + strings.Repeat("0", 32)); ok {
		t.Error("the oldest answer is still there")
	}
	if st, err := os.Stat(path); err != nil || st.Size() > shardMax {
		t.Errorf("the file was not cut: %v %v", st, err)
	}
}
