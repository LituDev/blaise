package check

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// internal/testdata/juliet/cases.tsv lists 200 cases of the NIST Juliet C/C++ suite
// ported to Blaise, each as a faulty and a healthy function. The projects
// themselves are checked and run by the tests that walk internal/testdata/unproven
// and internal/testdata/run; this test holds the list to them: every faulty function
// that is said to be rejected has a diagnostic of the stated code inside it,
// every faulty function that compiles has a test showing what happens, and
// every healthy function exists and has a test.
func TestJulietManifest(t *testing.T) {
	root := "../testdata"
	raw, err := os.ReadFile(filepath.Join(root, "juliet", "cases.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")[1:]
	if len(rows) != 200 {
		t.Fatalf("%d cases listed, want 200", len(rows))
	}

	// Diagnostics expected of the faulty project, by file and line.
	type diagAt struct {
		line int
		code string
	}
	expected := map[string][]diagAt{}
	re := regexp.MustCompile(`^(src/\w+\.blz):(\d+):\d+: (\w+) `)
	claimed := map[string]bool{}
	for _, proj := range []string{"juliet"} {
		exp, err := os.ReadFile(filepath.Join(root, "unproven", proj, "expected.txt"))
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(exp)), "\n") {
			m := re.FindStringSubmatch(l)
			if m == nil {
				t.Fatalf("%s expected.txt: cannot read %q", proj, l)
			}
			n, _ := strconv.Atoi(m[2])
			f := filepath.Join("unproven", proj, m[1])
			expected[f] = append(expected[f], diagAt{n, m[3]})
		}
	}

	files := map[string][]string{}
	lines := func(rel string) []string {
		if files[rel] == nil {
			b, err := os.ReadFile(filepath.Join(root, rel))
			if err != nil {
				t.Fatal(err)
			}
			files[rel] = strings.Split(string(b), "\n")
		}
		return files[rel]
	}
	// span gives the lines of a case's function in a file: from its header
	// to the line before the next case's trace comment.
	span := func(rel, fn string) (int, int) {
		ls := lines(rel)
		for i, l := range ls {
			if strings.HasPrefix(l, "fn "+fn+"(") {
				end := len(ls)
				for j := i + 1; j < len(ls); j++ {
					if strings.HasPrefix(ls[j], "// Juliet:") || strings.HasPrefix(ls[j], "test ") {
						end = j
						break
					}
				}
				return i + 1, end
			}
		}
		return 0, 0
	}
	// hasTest looks in the module's .test.blz, where its tests are.
	hasTest := func(rel, prefix string) bool {
		rel = strings.TrimSuffix(rel, ".blz") + ".test.blz"
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			return false
		}
		for _, l := range lines(rel) {
			if strings.HasPrefix(l, `test "`+prefix) {
				return true
			}
		}
		return false
	}

	seen := map[string]bool{}
	for _, row := range rows {
		f := strings.Split(row, "\t")
		if len(f) != 8 {
			t.Fatalf("row with %d fields: %q", len(f), row)
		}
		name, juliet, verdict, faulty, healthy := f[0], f[3], f[4], f[5], f[6]
		if seen[name] {
			t.Errorf("%s listed twice", name)
		}
		seen[name] = true
		if !strings.HasPrefix(juliet, "CWE") {
			t.Errorf("%s: no Juliet file", name)
		}
		lo, hi := span(faulty, name+"_bad")
		if lo == 0 {
			t.Errorf("%s: no %s_bad in %s", name, name, faulty)
			continue
		}
		if verdict == "run" {
			if !strings.HasPrefix(faulty, "run/") || !hasTest(faulty, name+" bad") {
				t.Errorf("%s: a faulty function that compiles needs a test in the run project", name)
			}
		} else {
			for _, code := range strings.Split(verdict, "+") {
				found := false
				for _, d := range expected[faulty] {
					if d.code == code && d.line >= lo && d.line <= hi {
						found = true
						claimed[faulty+":"+strconv.Itoa(d.line)] = true
					}
				}
				if !found {
					t.Errorf("%s: no %s expected inside %s_bad (%s:%d-%d)", name, code, name, faulty, lo, hi)
				}
			}
		}
		if lo, _ := span(healthy, name+"_good"); lo == 0 {
			t.Errorf("%s: no %s_good in %s", name, name, healthy)
		}
		if !hasTest(healthy, name+" good") {
			t.Errorf("%s: no test of %s_good in %s", name, name, healthy)
		}
	}
	// Nothing is rejected that the list does not account for.
	for f, ds := range expected {
		for _, d := range ds {
			if !claimed[f+":"+strconv.Itoa(d.line)] {
				t.Errorf("%s:%d: %s belongs to no listed case", f, d.line, d.code)
			}
		}
	}
}
