package check

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

// Every way to carry on past a problem is recorded as a site, and the
// solver tells which cannot happen. A fallback or a leave is one only when
// it is proven never taken; otherwise it must look at the error.
func TestSites(t *testing.T) {
	s := solverOrSkip(t)
	dir := t.TempDir()
	files := map[string]string{
		"project.toml": "name       = \"sites\"\nkind       = \"lib\"\nstack_max  = 262144\n[dependencies]\n",
		"imports/lib.contract": `import cpp "stdlib.h" {
  error LibError {
    Failed
  }

  fn magnitude(x: I32) -> I32 or LibError
    = "std::abs($x)"
    result negative -> LibError.Failed from inferred
    nothrow from type
}
`,
		"src/app.api.blz": `error AppError {
  Empty
}

fn run(xs: List[U8, max 4], x: I32) -> U8 or AppError
`,
		"src/app.blz": `use lib

fn run(xs: List[U8, max 4], x: I32) -> U8 or AppError {
  var ys: List[U8, max 4] = []
  ys.push(1) else return 0
  ys.push(2) else {}
  let _m = lib.magnitude(x) else |e| match e {
    Failed -> fail Empty
  }
  let first = pick(xs)?
  let small: U8 = 10
  let a: U8 = small + 5
  let _b: Count = first
  let _c: Wrap[U8] = first
  let _k = pick(xs)?
  let _opt = xs.get(0) else 0
  return a
}

fn pick(xs: List[U8, max 4]) -> U8 or AppError {
  let v = xs.get(0) else fail Empty
  return v
}
`,
	}
	for name, text := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var diags diag.List
	p := project.Load(dir, &diags)
	project.Check(p, &diags)
	var prog *Program
	if diags.Len() == 0 {
		prog = CheckWith(p, s, &diags, Options{Audit: true})
	}
	if diags.Len() > 0 {
		var b bytes.Buffer
		diags.WriteText(&b)
		t.Fatalf("diagnostics:\n%s", b.String())
	}
	var got []string
	for _, x := range append(prog.Info.Sites, ContractSites(p)...) {
		got = append(got, fmt.Sprintf("%s:%d %s %s %s", filepath.Base(x.File), x.Span.Start.Line, x.Kind, x.Reach(), x.What))
	}
	sort.Strings(got)
	want := []string{
		"app.blz:5 leave never ys.push(1) else return 0 (discards Full)",
		"app.blz:6 fallback never ys.push(2) else { ... } (discards Full)",
		"lib.contract:8 inferred unknown result negative -> LibError.Failed",
	}
	sort.Strings(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("sites:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
