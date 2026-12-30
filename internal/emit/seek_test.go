package emit_test

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSeek has tasks open the files: many small ones in nested folders, one that is
// split, and what must be passed over.
func TestSeek(t *testing.T) {
	bin := buildMain(t, "../../examples/seek")
	dir := t.TempDir()
	var want []string
	for i := range 300 {
		name := filepath.Join("t", fmt.Sprint(i%7), fmt.Sprint(i%11), fmt.Sprintf("f%d.txt", i))
		text := "nothing\n"
		if i%3 == 0 {
			text += fmt.Sprintf("a needle %d\n", i)
			want = append(want, fmt.Sprintf("%s:a needle %d", filepath.ToSlash(name), i))
		}
		put(t, filepath.Join(dir, name), []byte(text))
	}
	row := strings.Repeat("x", 99) + "\n"
	large := strings.Repeat(row, 200000) + "the needle\n" + strings.Repeat(row, 200000) + "last needle"
	put(t, filepath.Join(dir, "t/large"), []byte(large))
	want = append(want, "t/large:the needle", "t/large:last needle")
	put(t, filepath.Join(dir, "t/binary"), []byte("\x00"+large))
	put(t, filepath.Join(dir, "t/.hidden/a"), []byte("needle\n"))
	put(t, filepath.Join(dir, "t/empty"), nil)
	got := strings.Split(strings.TrimSpace(strings.ReplaceAll(runIn(t, dir, bin, "needle", "t"), "\\", "/")), "\n")
	sort.Strings(got)
	sort.Strings(want)
	same(t, "lines", strings.Join(got, "\n"), strings.Join(want, "\n"))
	same(t, "count", runIn(t, dir, bin, "-c", "needle", "t"), fmt.Sprintln(len(want)))
	same(t, "one file", runIn(t, dir, bin, "-c", "needle", "t/large"), "2\n")
	same(t, "none", runIn(t, dir, bin, "-c", "thimble", "t"), "0\n")
	same(t, "no such folder", runIn(t, dir, bin, "x", "gone"), "File(NotFound)\n")
}
