package project

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LituDev/blaise/internal/diag"
)

// TestWindowsLines: a file whose lines end as on Windows is as good as another.
func TestWindowsLines(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"project.toml": "name      = \"a\"\r\nkind      = \"bin\"\r\nstack_max = 262144\r\n",
		"src/main.blz": "/// What it gives.\r\nfn main(sys: System) -> Exit {\r\n  return Exit.Success // always\r\n}\r\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var diags diag.List
	Check(Load(dir, &diags), &diags)
	for _, d := range diags.Items {
		t.Error(d)
	}
}
