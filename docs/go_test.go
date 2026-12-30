package docs_test

import (
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// go.md says of each package of Go's library what became of it, once.
func TestEveryGoPackage(t *testing.T) {
	if !strings.HasPrefix(runtime.Version(), "go1.27") {
		t.Skip("the page is about Go 1.27")
	}
	out, err := exec.Command("go", "list", "std").Output()
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile("go.md")
	if err != nil {
		t.Fatal(err)
	}
	text, _, _ := strings.Cut(string(page), "## Smaller than Go's")
	said := map[string]int{}
	for l := range strings.Lines(text) {
		if row, ok := strings.CutPrefix(l, "| "); ok {
			l, _, _ = strings.Cut(row, "|") // the first column
		}
		for _, m := range regexp.MustCompile("`([a-z0-9/]+)`").FindAllStringSubmatch(l, -1) {
			said[m[1]]++
		}
	}
	for _, p := range strings.Fields(string(out)) {
		if strings.Contains(p, "internal") || strings.HasPrefix(p, "vendor/") {
			continue
		}
		if said[p] != 1 {
			t.Errorf("%s is there %d times", p, said[p])
		}
	}
}
