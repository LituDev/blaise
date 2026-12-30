package main

import (
	"strings"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
	"github.com/LituDev/blaise/internal/project"
)

// The size of light tasks is said of a program that is accepted, and of no other: the
// second has a light task whose function calls itself, so its frames would have no end.
func TestMemoryLine(t *testing.T) {
	for dir, light := range map[string]bool{"../../examples/hello": true, "../../internal/testdata/unproven/golight": false} {
		var diags diag.List
		p := project.Load(dir, &diags)
		if diags.Len() > 0 {
			t.Fatal(dir, "is not read")
		}
		line := memoryLine(p, dir)
		if !strings.Contains(line, "// memory: ") || strings.Contains(line, "// light tasks: ") != light {
			t.Errorf("%s: it says %q", dir, line)
		}
	}
}
