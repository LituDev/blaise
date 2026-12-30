package emit_test

import (
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/check"
	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/emit"
	"github.com/LituDev/blaise/internal/project"
)

// What a .test.blz declares is in the test build only (spec 2): the 16 MiB
// buffers of bench/ports/cjson's json.cases, a module that is a .test.blz alone,
// are not in the program.
func TestTestOnlyLeftOut(t *testing.T) {
	s, err := check.NewSolver()
	if err != nil {
		t.Skipf("z3 not available: %v", err)
	}
	defer s.Close()
	var diags diag.List
	p := project.Load("../../bench/ports/cjson", &diags)
	project.Check(p, &diags)
	prog := check.Check(p, s, &diags)
	if diags.Len() > 0 {
		t.Fatalf("cjson: %d diagnostics", diags.Len())
	}
	src := emit.Program(prog)
	// The lines outside every #if are what the program build has.
	var program strings.Builder
	depth := 0
	for _, line := range strings.Split(src, "\n") {
		switch {
		case strings.HasPrefix(line, "#if"):
			depth++
		case strings.HasPrefix(line, "#endif"):
			depth--
		case depth == 0:
			program.WriteString(line + "\n")
		}
	}
	for _, name := range []string{" s_io{}", " s_scratch{}", "f_feed("} {
		if !strings.Contains(src, name) {
			t.Errorf("%q is not in the source", name)
		}
		if strings.Contains(program.String(), name) {
			t.Errorf("%q is in the program build", name)
		}
	}
	if strings.Contains(src, "cjson_json_cases_") || strings.Contains(emit.CHeader(prog), "cjson_json_cases_") {
		t.Errorf("a module of the test build has functions for C, which the program build does not compile")
	}
	if strings.Contains(src, "used)) bz::Res<bz::Unit, bz::Full_> f_feed(") {
		t.Errorf("feed, of a module of the test build, is exported")
	}
}
