package project

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
)

var update = flag.Bool("update", false, "rewrite expected.txt files of the broken projects")

func projectDirs(t *testing.T, pattern string) []string {
	t.Helper()
	dirs, err := filepath.Glob(pattern)
	var out []string
	for _, d := range dirs {
		if st, e := os.Stat(d); e == nil && st.IsDir() {
			out = append(out, d)
		}
	}
	if err != nil || len(out) == 0 {
		t.Fatalf("no projects match %s", pattern)
	}
	return out
}

func run(dir string) *diag.List {
	var diags diag.List
	Check(Load(dir, &diags), &diags)
	diags.Sort()
	return &diags
}

// The spec examples (section 19) and the examples corpus must parse, follow
// the layout rules and be formatted.
func TestCleanProjects(t *testing.T) {
	dirs := append(projectDirs(t, "../testdata/spec/*"), projectDirs(t, "../../examples/*")...)
	dirs = append(dirs, projectDirs(t, "../../bench/ports/*")...)
	dirs = append(dirs, "../../std")
	for _, dir := range dirs {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			d := run(dir)
			if d.Len() > 0 {
				var b bytes.Buffer
				d.WriteText(&b)
				t.Errorf("unexpected diagnostics:\n%s", b.String())
			}
		})
	}
}

// Each broken project holds several independent errors. All of them must be
// reported in one run; expected.txt is the full list.
func TestBrokenProjects(t *testing.T) {
	for _, dir := range projectDirs(t, "../testdata/broken/*") {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			var b bytes.Buffer
			run(dir).WriteText(&b)
			path := filepath.Join(dir, "expected.txt")
			if *update {
				if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run go test ./internal/project -update)", err)
			}
			if b.String() != string(want) {
				t.Errorf("diagnostics differ from %s\n--- got\n%s--- want\n%s", path, b.String(), want)
			}
		})
	}
}

// internal/testdata/spec holds copies of the programs in spec section 19. They must
// stay identical to the spec text.
func TestSpecExamplesMatchSpec(t *testing.T) {
	b, err := os.ReadFile("../../SPEC.md")
	if err != nil {
		t.Fatal(err)
	}
	spec := string(b)
	start := strings.Index(spec, "## 19. Complete examples")
	end := strings.Index(spec, "## 20.")
	if start < 0 || end < start {
		t.Fatal("section 19 not found in SPEC.md")
	}
	projects := map[string]string{"19.1": "rtp", "19.2": "config", "19.3": "tree"}
	re := regexp.MustCompile("(?s)### (19\\.\\d)[^\\n]*|`(src/[^`]+)`\\n\\n```\\n(.*?)```")
	cur, n := "", 0
	for _, m := range re.FindAllStringSubmatch(spec[start:end], -1) {
		if m[1] != "" {
			cur = projects[m[1]]
			continue
		}
		n++
		path := filepath.Join("../testdata/spec", cur, m[2])
		got, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		if string(got) != m[3] {
			t.Errorf("%s differs from spec section 19", path)
		}
	}
	if n != 9 {
		t.Errorf("found %d files in section 19, want 9", n)
	}
}
